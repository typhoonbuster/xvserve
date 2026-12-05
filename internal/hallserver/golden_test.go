package hallserver

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/store"
	"xvserver/internal/wire"
)

// The golden tests drive fake games through every command of the Hall
// servers and compare what each game receives with testdata/*.golden: one
// line per packet (game, server, command, state, result, argument, body),
// without the server's timestamp. Requests are listed too ("> " lines), and
// "## " lines name the steps. The game must keep receiving exactly these
// bytes: -update rewrites the files and is only for a deliberate change.

var update = flag.Bool("update", false, "rewrite testdata/*.golden from the current code")

// fakeClock is the time of the game rules in the golden tests: it only
// moves when told to.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type worldOptions struct {
	pushInterval time.Duration // RT push (0: off)
}

// world runs the two Hall servers of a golden test and records what the
// fake games receive.
type world struct {
	t       *testing.T
	name    string
	clock   *fakeClock
	key     *proto.Cipher
	reg     *session.Registry
	st      *store.Store
	rtAddr  string
	nrtAddr string
	hall    *Servers        // for the calls of the API and the admin page
	closed  chan string     // local addresses of the games the servers are done with
	gone    map[string]bool // closes received but not waited for yet
	games   []*goldenGame
	quiet   bool // read without recording
	out     strings.Builder
}

// closeWatch tells the test when a server is done with a connection.
type closeWatch struct {
	Handler
	ch chan<- string
}

func (w closeWatch) OnClose(c *Client) {
	w.Handler.OnClose(c)
	w.ch <- c.conn.RemoteAddr().String()
}

func startWorld(t *testing.T, name string, o worldOptions) *world {
	clock := &fakeClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	key, err := proto.NewCipher("00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg := session.NewRegistry()
	closed := make(chan string, 1024)

	rules := hall.New(st, reg)
	rules.Now = clock.Now
	servers := New(rules, Config{Cipher: key, Sessions: reg, MaxConnsPerIP: 256, PushInterval: o.pushInterval})
	for _, s := range []*server{servers.rt, servers.nrt} {
		s.now = clock.Now
		s.handler = closeWatch{s.handler, closed}
	}

	l1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go servers.Serve(l1, l2)
	w := &world{t: t, name: name, clock: clock, key: key, reg: reg, st: st,
		rtAddr: l1.Addr().String(), nrtAddr: l2.Addr().String(),
		hall: servers, closed: closed, gone: map[string]bool{}}
	t.Cleanup(func() {
		l1.Close()
		l2.Close()
		for _, g := range w.games {
			g.conn.Close()
		}
	})
	return w
}

func (w *world) printf(format string, a ...any) {
	if !w.quiet {
		fmt.Fprintf(&w.out, format+"\n", a...)
	}
}

// step starts a step of the scenario, 10 s after the previous one: the
// rate limits of the servers are full again.
func (w *world) step(title string) {
	w.clock.Add(10 * time.Second)
	w.printf("\n## %s", title)
}

// enter records a player in Hall h as enterlobby does and returns its
// Hall token.
func (w *world) enter(account game.Account, id game.CharacterID, h game.HallID, region string) []byte {
	s := w.reg.Login(account, uint64(id), region)
	tok := make([]byte, 16)
	binary.LittleEndian.PutUint64(tok, uint64(id))
	tok[8] = byte(h)
	w.reg.Update(s, func(x *session.Session) {
		x.Character, x.Hall, x.HallToken, x.EnteredAt = id, h, hex.EncodeToString(tok), w.clock.Now()
	})
	return tok
}

// presence records the answers of the presence queries the API uses.
func (w *world) presence(halls []game.HallID, ids []game.CharacterID) {
	var b strings.Builder
	for _, h := range halls {
		fmt.Fprintf(&b, " lobby(%d)=%d", h, w.hall.PlayersIn(h))
	}
	for _, id := range ids {
		fmt.Fprintf(&b, " in_hall(%d)=%v", id, w.hall.InHall(id))
	}
	w.printf("presence%s", b.String())
}

// halls records the state of the Halls shown by the admin page.
func (w *world) halls() {
	hs := w.hall.Halls()
	for id := game.HallID(0); id < 10; id++ {
		if h := hs[id]; h != nil {
			w.printf("admin hall %d players=%v parties=%d rooms=%d", id, h.Players, h.Parties, h.Rooms)
		}
	}
}

// waitClosed waits until the server is done with the connection of g.
func (w *world) waitClosed(g *goldenGame) {
	addr := g.conn.LocalAddr().String()
	for !w.gone[addr] {
		select {
		case a := <-w.closed:
			w.gone[a] = true
		case <-time.After(5 * time.Second):
			w.t.Fatalf("%s: the server did not close the connection", g.name)
		}
	}
	delete(w.gone, addr)
}

// settle waits until every packet caused so far reached the logged-in NRT
// games, and records them: the actors first (so that their commands are
// fully processed), then the others in order of arrival in the test.
func (w *world) settle(actors ...*goldenGame) {
	done := map[*goldenGame]bool{}
	for _, g := range append(actors, w.games...) {
		if !done[g] && g.srv == "nrt" && g.online && !g.closed {
			done[g] = true
			g.sync()
		}
	}
}

// ask sends the join request of a game to the leader of a party (a private
// "PTH" message), without recording it: the leader can then add the game.
func (w *world) ask(member, leader *goldenGame) {
	w.quiet = true
	text := "PTH:name,x,0000000000000000,1"
	w.do(member, 0xb001, u16(3), u64(uint64(leader.id)), u16(uint16(len(text))), []byte(text))
	w.quiet = false
}

// do sends an NRT command of g (its character id, then parts) and settles.
func (w *world) do(g *goldenGame, cmd uint16, parts ...[]byte) {
	g.cmd(cmd, parts...)
	w.settle(g)
}

// drain records what is left to read on every game (it should be nothing).
func (w *world) drain() {
	deadline := time.Now().Add(300 * time.Millisecond)
	for _, g := range w.games {
		if g.closed {
			continue
		}
		g.conn.SetReadDeadline(deadline)
		for {
			p, err := proto.ReadPacket(g.r, w.key, proto.MaxPacket)
			if err != nil {
				break
			}
			w.printf("%s", g.format(p))
		}
	}
}

// check compares the record with testdata/<name>.golden.
func (w *world) check() {
	w.t.Helper()
	path := filepath.Join("testdata", w.name+".golden")
	got := w.out.String()
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatalf("%v (record it once with -update)", err)
	}
	if got == string(want) {
		return
	}
	gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
	for i := 0; i < max(len(gl), len(wl)); i++ {
		var g, x string
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			x = wl[i]
		}
		if g != x {
			w.t.Fatalf("%s:%d differs:\n got: %s\nwant: %s", path, i+1, g, x)
		}
	}
}

// goldenGame is a fake game connected to one of the servers.
type goldenGame struct {
	w      *world
	name   string
	srv    string // "rt" or "nrt"
	conn   net.Conn
	r      *bufio.Reader
	id     game.CharacterID
	seq    uint64
	state  uint16 // last state sent by the server (copied in requests)
	online bool   // logged in
	closed bool
}

// connect opens a connection to a server without HELLO.
func (w *world) connect(name, srv string, id game.CharacterID) *goldenGame {
	addr := w.rtAddr
	if srv == "nrt" {
		addr = w.nrtAddr
	}
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		w.t.Fatal(err)
	}
	g := &goldenGame{w: w, name: name, srv: srv, conn: conn, r: bufio.NewReader(conn), id: id}
	w.games = append(w.games, g)
	return g
}

// dial connects a game to a server and exchanges the HELLOs.
func (w *world) dial(name, srv string, id game.CharacterID) *goldenGame {
	g := w.connect(name, srv, id)
	g.hello(id)
	return g
}

// join connects a game, logs it in and records the answers.
func (w *world) join(name, srv string, id game.CharacterID, token []byte) *goldenGame {
	g := w.dial(name, srv, id)
	g.login(token)
	return g
}

// hello sends the HELLO of the game and records the server's answer.
func (g *goldenGame) hello(id game.CharacterID) {
	g.sendRaw(proto.EncodeHello(uint64(id)))
	buf := make([]byte, 15)
	g.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(g.r, buf); err != nil {
		g.w.t.Fatalf("%s: no HELLO: %v", g.name, err)
	}
	g.w.printf("%s %s hello %x", g.name, g.srv, buf)
}

// login sends the 0x9001 log-in and records the answer.
func (g *goldenGame) login(token []byte) {
	g.send(0x9001, cat(u64(uint64(g.id)), token))
	g.expect(1)
	g.online = true
}

func (g *goldenGame) sendRaw(b []byte) {
	if _, err := g.conn.Write(b); err != nil {
		g.w.t.Fatalf("%s: %v", g.name, err)
	}
}

// send sends a command with the client header: u64 seq | u16 state | u16 cmd.
func (g *goldenGame) send(cmd uint16, body []byte) {
	g.w.printf("> %s %s %04x %x", g.name, g.srv, cmd, body)
	b := binary.LittleEndian.AppendUint64(nil, g.seq)
	g.seq++
	b = binary.LittleEndian.AppendUint16(b, g.state)
	b = binary.LittleEndian.AppendUint16(b, cmd)
	g.sendRaw(proto.EncodePacket(g.w.key, append(b, body...)))
}

// cmd sends an NRT command: the character id of the game, then parts.
func (g *goldenGame) cmd(cmd uint16, parts ...[]byte) {
	g.send(cmd, cat(append([][]byte{u64(uint64(g.id))}, parts...)...))
}

// read reads the next packet (nil once the server closed the connection).
func (g *goldenGame) read() *proto.Packet {
	g.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	p, err := proto.ReadPacket(g.r, g.w.key, proto.MaxPacket)
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			g.w.t.Fatalf("%s: nothing received", g.name)
		}
		return nil
	}
	if p.Hello {
		g.w.t.Fatalf("%s: unexpected HELLO from the server", g.name)
	}
	return p
}

func (g *goldenGame) format(p *proto.Packet) string {
	h, ok := proto.ParseHeader(p.Data)
	if !ok {
		return fmt.Sprintf("%s %s short %x", g.name, g.srv, p.Data)
	}
	body := p.Data[proto.HeaderSize:]
	if g.srv == "rt" {
		return fmt.Sprintf("%s rt %04x st=%d ex=%d body=%x", g.name, h.Cmd, h.State, h.Extra, body)
	}
	if len(body) < 8 {
		return fmt.Sprintf("%s nrt %04x st=%d ex=%d short=%x", g.name, h.Cmd, h.State, h.Extra, body)
	}
	return fmt.Sprintf("%s nrt %04x st=%d ex=%d arg=%d body=%x", g.name, h.Cmd, h.State, h.Extra,
		binary.LittleEndian.Uint64(body), body[8:])
}

// expect reads and records n packets.
func (g *goldenGame) expect(n int) {
	for i := 0; i < n; i++ {
		p := g.read()
		if p == nil {
			g.w.t.Fatalf("%s: connection closed", g.name)
		}
		if h, ok := proto.ParseHeader(p.Data); ok {
			g.state = h.State
		}
		g.w.printf("%s", g.format(p))
	}
}

// expectClosed checks that the server closed the connection.
func (g *goldenGame) expectClosed() {
	if p := g.read(); p != nil {
		g.w.t.Fatalf("%s: connection still open: %s", g.name, g.format(p))
	}
	g.closed = true
	g.w.waitClosed(g)
	g.w.printf("%s %s closed", g.name, g.srv)
}

// close disconnects the game and waits until the server is done with it.
func (g *goldenGame) close() {
	g.conn.Close()
	g.closed = true
	g.w.waitClosed(g)
	g.w.printf("%s %s disconnects", g.name, g.srv)
}

// sync records the packets of an NRT game up to the answer to a heartbeat.
func (g *goldenGame) sync() {
	b := binary.LittleEndian.AppendUint64(nil, g.seq)
	g.seq++
	b = binary.LittleEndian.AppendUint16(b, g.state)
	b = binary.LittleEndian.AppendUint16(b, 0x8000)
	g.sendRaw(proto.EncodePacket(g.w.key, append(b, u64(uint64(g.id))...)))
	for {
		p := g.read()
		if p == nil {
			g.closed = true
			g.w.waitClosed(g)
			g.w.printf("%s %s closed", g.name, g.srv)
			return
		}
		if h, ok := proto.ParseHeader(p.Data); ok && h.Cmd == 0x8000 {
			return
		}
		g.w.printf("%s", g.format(p))
	}
}

// move sends an RT position (cmd 0) and records the answer.
func (g *goldenGame) move(x, y, z uint32, flags byte) {
	g.send(0x0000, entry(g.id, x, y, z, flags))
	g.expect(1)
}

// entry encodes an RT avatar: u64 character | u32 x, y, z | u16 pose | u16
// equipment version | u8 exParam[8] (byte 3: flags).
func entry(id game.CharacterID, x, y, z uint32, flags byte) []byte {
	le := binary.LittleEndian
	b := le.AppendUint64(nil, uint64(id))
	b = le.AppendUint32(b, x)
	b = le.AppendUint32(b, y)
	b = le.AppendUint32(b, z)
	b = le.AppendUint16(b, 7)
	b = le.AppendUint16(b, 2)
	return append(b, 0x10, 0x20, 0x30, flags, 0x50, 0x60, 0x70, 0x80)
}

func u16(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// record builds a character record with a race, a name, a rank and a
// level, its other bytes counting from fill.
func record(name string, race, rank, level, fill byte) []byte {
	pattern := make([]byte, game.RecordSize)
	for i := range pattern {
		pattern[i] = fill + byte(i)
	}
	var r game.Record
	wire.Unmarshal(pattern, &r)
	r.Basic.Race, r.Spec.Rank, r.Spec.Level = race, rank, level
	r.Basic.Name = [16]byte{}
	copy(r.Basic.Name[:], name)
	return r.Bytes()
}

// alicePlayData is the play data of alice's account.
const alicePlayData = `{"storageId":1,"playRecord":{"tpqClearCount":100,"teachers":[1,2],"currentTeacher":1}}`

// playData saves the play data of an account, as update_playrecord does.
func (w *world) playData(acc game.Account, data string) {
	w.st.SavePlayRecord(acc, []byte(data), 0)
}

// account adds an account and its characters (id and name) to the store.
func (w *world) account(acc game.Account, race int, chars ...any) {
	w.st.Update(acc, func(u *store.User) {
		for i := 0; i+1 < len(chars); i += 2 {
			u.Characters[fmt.Sprint(i/2)] = &store.Character{Slot: i / 2, ID: chars[i].(game.CharacterID), Name: chars[i+1].(string), Race: race}
		}
	})
}

// TestGoldenRT covers the log-in, the HELLO and the positions server.
func TestGoldenRT(t *testing.T) {
	w := startWorld(t, "rt", worldOptions{pushInterval: 100 * time.Millisecond})
	tokA := w.enter("000000000000000a", 100, 1, "eu")
	tokB := w.enter("000000000000000b", 200, 1, "eu")
	tokC := w.enter("000000000000000c", 300, 2, "eu")
	tokD := w.enter("000000000000000d", 400, 3, "eu")

	w.step("log-in")
	a := w.join("alice", "rt", 100, tokA)
	b := w.join("bob", "rt", 200, tokB)
	c := w.join("carol", "rt", 300, tokC)
	w.presence([]game.HallID{1, 2, 3}, []game.CharacterID{100, 200, 300, 999})

	w.step("log-in refused")
	x := w.dial("intruder1", "rt", 100)
	x.send(0x9001, cat(u64(100), bytes.Repeat([]byte{1}, 16))) // wrong token
	x.expectClosed()
	x = w.dial("intruder2", "rt", 300)
	x.send(0x9001, cat(u64(300), tokA)) // token of another character
	x.expectClosed()
	x = w.dial("intruder3", "rt", 200)
	x.send(0x9001, cat(u64(100), tokA)) // log-in id other than the HELLO id
	x.expectClosed()
	x = w.dial("intruder4", "rt", 100)
	x.send(0x0000, entry(100, 1, 1, 1, 0)) // a command before the log-in
	x.expectClosed()
	x = w.dial("intruder5", "rt", 100)
	x.send(0x9001, u64(100)) // log-in without token
	x.expectClosed()
	x = w.connect("intruder6", "rt", 0)
	x.sendRaw([]byte{0xff, 0xff, 1, 2, 3}) // garbage
	x.expectClosed()
	x = w.connect("intruder7", "rt", 0)
	x.sendRaw(encryptedHello(w.key, 100)) // an encrypted HELLO
	x.expectClosed()
	x = w.connect("intruder8", "rt", 0)
	x.sendRaw(proto.EncodeHello(0)) // HELLO without id
	x.expectClosed()
	x = w.dial("intruder9", "rt", 100)
	x.hello(101) // a second HELLO before the log-in is answered
	x.close()
	x = w.join("dave1", "rt", 400, tokD)
	x.send(0x9001, cat(u64(400), tokD)) // a second log-in
	x.expectClosed()
	x = w.join("dave2", "rt", 400, tokD)
	x.sendRaw(proto.EncodeHello(400)) // HELLO after the log-in
	x.expectClosed()
	w.presence([]game.HallID{1, 2, 3}, []game.CharacterID{100, 400})

	w.step("positions: the state machine (1 -> 2 -> 3)")
	a.move(1000, 0x01000000, 2000, 0)
	b.move(3000, 0x01000000, 4000, 0)
	a.move(1000, 0x01000000, 2000, 0)
	b.move(3000, 0x01000000, 4000, 0)
	a.move(1000, 0x01000000, 2000, 0)
	c.move(5000, 0x02000000, 6000, 0)
	c.move(5000, 0x02000000, 6000, 0)
	c.move(5000, 0x02000000, 6000, 0)

	w.step("positions: others, pushes and visibility")
	b.move(3500, 0x01000000, 4500, 0)
	a.expect(1) // push
	a.move(1100, 0x01000000, 2100, 0)
	b.move(3600, 0x01000000, 4600, 0x04) // hidden
	a.move(1100, 0x01000000, 2100, 0)
	b.move(0, 0x01000000, 0, 0) // no position yet
	a.move(1100, 0x01000000, 2100, 0)
	b.move(3700, 0x01000000, 4700, 0x01)
	a.move(1100, 0x01000000, 2100, 0)

	w.step("positions: pushes at most every interval")
	b.move(3800, 0x01000000, 4800, 0)
	a.expect(1) // push
	b.move(3810, 0x01000000, 4810, 0)
	w.clock.Add(50 * time.Millisecond)
	b.move(3820, 0x01000000, 4820, 0)
	w.clock.Add(60 * time.Millisecond)
	b.move(3830, 0x01000000, 4830, 0)
	a.expect(1)                       // push
	c.move(5100, 0x02000000, 6100, 0) // alone in Hall 2: nobody to push to

	w.step("positions: short entry and unknown command")
	a.send(0x0000, []byte{1, 2, 3}) // too short for an entry: the old one stays
	a.expect(1)
	b.expect(1)                     // push
	a.send(0x0005, []byte{1, 2, 3}) // unknown: no answer
	a.move(1200, 0x01000000, 2200, 0)

	w.step("positions: a player leaves")
	b.close()
	a.move(1200, 0x01000000, 2200, 0)
	w.presence([]game.HallID{1, 2}, []game.CharacterID{100, 200, 300})

	w.step("a newer connection replaces the old one")
	a2 := w.join("alice2", "rt", 100, tokA) // a character takes one place, whatever it opens
	a.expectClosed()
	w.presence([]game.HallID{1, 2}, []game.CharacterID{100})
	a2.move(1300, 0x01000000, 2300, 0)
	a2.move(1300, 0x01000000, 2300, 0)

	w.drain()
	w.check()
}

// TestGoldenCrowd covers the choice of the 100 closest avatars.
func TestGoldenCrowd(t *testing.T) {
	w := startWorld(t, "rt_crowd", worldOptions{})
	w.step("a crowd of 105 around the observer: the 100 closest are sent")
	o := w.join("observer", "rt", 1000, w.enter("00000000000003e8", 1000, 1, "eu"))
	w.quiet = true
	const cx, cz = 50000, 70000
	place := func(i int, x, z uint32, flags byte) {
		id := game.CharacterID(2000 + i)
		g := w.join(fmt.Sprintf("p%d", i), "rt", id, w.enter(game.Account(fmt.Sprintf("%016x", id)), id, 1, "eu"))
		for k := 0; k < 3; k++ {
			g.move(x, 0x01000000, z, flags)
		}
	}
	place(0, cx+5, cz, 0) // the closest
	for k := 0; k < 51; k++ {
		d := uint32(10 * (k + 1)) // pairs at the same distance: by id
		place(1+2*k, cx+d, cz, 0)
		place(2+2*k, cx, cz-d, 0)
	}
	place(103, cx+1, cz+1, 0x04) // hidden
	place(104, 0, 0, 0)          // no position
	w.quiet = false
	w.printf("(players placed)")
	o.send(0x0000, entry(1000, cx, 0x01000000, cz, 0))
	w.quiet = true
	o.expect(1)
	w.quiet = false
	o.move(cx, 0x01000000, cz, 0)
	w.step("the next answer only reminds some of them")
	o.move(cx, 0x01000000, cz, 0)
	w.drain()
	w.check()
}

// TestGoldenNRT covers every command of the NRT server.
func TestGoldenNRT(t *testing.T) {
	w := startWorld(t, "nrt", worldOptions{})
	w.account("000000000000000a", 0, game.CharacterID(100), "Alice")
	w.account("000000000000000b", 1, game.CharacterID(200), "Bob", game.CharacterID(201), "Bobby")
	w.account("000000000000000c", 2, game.CharacterID(300), "Carol")
	w.playData("000000000000000a", alicePlayData)
	w.playData("000000000000000b", `{"storageId":2,"playRecord":{"tpqClearCount":200,"oneVsOneWinCount":5}}`)
	w.account("000000000000000d", 3, game.CharacterID(400), "Dave")
	w.account("000000000000000e", 4, game.CharacterID(500), "Erin")
	w.account("000000000000000f", 5, game.CharacterID(600), "Frank")
	w.st.SetCharacterData("000000000000000f", 600, record("Frank", 5, 6, 60, 0x60))
	tokA := w.enter("000000000000000a", 100, 1, "eu")
	tokB := w.enter("000000000000000b", 200, 1, "us")
	tokC := w.enter("000000000000000c", 300, 1, "jp")
	tokD := w.enter("000000000000000d", 400, 1, "sa")
	tokE := w.enter("000000000000000e", 500, 2, "eu")

	w.step("log-in")
	a := w.join("alice", "nrt", 100, tokA)
	b := w.join("bob", "nrt", 200, tokB)
	c := w.join("carol", "nrt", 300, tokC)
	d := w.join("dave", "nrt", 400, tokD)
	e := w.join("erin", "nrt", 500, tokE)
	w.settle()
	w.halls()

	w.step("log-in refused")
	x := w.dial("intruder1", "nrt", 100)
	x.send(0x9001, cat(u64(100), bytes.Repeat([]byte{1}, 16)))
	x.expectClosed()
	x = w.dial("intruder2", "nrt", 100)
	x.send(0xd001, cat(u64(100), u64(200), u16(0)))
	x.expectClosed()
	a.cmd(0x9001, tokA) // a second log-in
	a.expectClosed()
	a = w.join("alice", "nrt", 100, tokA)
	w.settle(a)

	w.step("heartbeat")
	a.cmd(0x8000)
	a.expect(1)
	w.settle(a)

	w.step("characters: publishing (0xd002)")
	w.do(a, 0xd002, u16(0), record("Alice", 0, 1, 10, 0x10))
	for part, size := range []int{0, 30, 37, 16, 14, 1} {
		if part > 0 {
			w.do(b, 0xd002, u16(uint16(part)), record("Bob", 1, 2, 20, 0x20)[[]int{0, 0, 30, 67, 83, 97}[part]:][:size])
		}
	}
	w.do(c, 0xd002, u16(0), record("Carol", 2, 3, 30, 0x30))
	w.do(d, 0xd002, u16(1), record("Dave", 3, 4, 40, 0x40)[:30])
	w.do(e, 0xd002, u16(0), record("Erin", 4, 5, 50, 0x50))
	w.do(a, 0xd002, u16(6), []byte{1, 2, 3}) // no part 6
	w.do(a, 0xd002, u16(2), []byte{1, 2, 3}) // part 2 too short
	w.do(a, 0xd002, []byte{1})               // too short
	for _, id := range []game.CharacterID{100, 200, 300, 400, 600} {
		_, ch, _ := w.st.Lookup(id)
		w.printf("store %d data=%x", id, ch.Data)
	}

	w.step("characters: reading (0xd001)")
	for part := uint16(0); part <= 6; part++ {
		w.do(a, 0xd001, u64(200), u16(part))
	}
	w.do(a, 0xd001, u64(400), u16(0))    // only the basic part published
	w.do(a, 0xd001, u64(600), u16(4))    // offline: the saved record
	w.do(a, 0xd001, u64(600), u16(9))    // no part 9
	w.do(a, 0xd001, u64(999), u16(0))    // unknown
	w.do(a, 0xd001, u64(500), u16(1))    // in another Hall
	w.do(a, 0xd001, u64(200), []byte{0}) // too short: no answer

	w.step("names (0xd003)")
	w.do(a, 0xd003, u16(4), u64(200), u64(600), u64(999), u64(300))
	w.do(a, 0xd003, u16(20), bytes.Repeat(u64(300), 20)) // at most 16
	w.do(a, 0xd003, u16(5), u64(200), u64(400))          // fewer ids than announced
	w.do(a, 0xd003, []byte{1})                           // too short

	w.step("play records (0xd008)")
	w.do(a, 0xd008, u16(3), u64(200), u64(999), u64(100))
	w.do(a, 0xd008, u16(20), bytes.Repeat(u64(200), 20))
	w.do(a, 0xd008)

	w.step("Hall of a player (0xd009)")
	w.do(a, 0xd009, u64(100))
	w.do(a, 0xd009, u64(200))
	w.do(a, 0xd009, u64(500))
	w.do(a, 0xd009, u64(600))
	w.do(a, 0xd009)

	w.step("owner of a character (0xd004)")
	w.do(a, 0xd004, u64(200)) // same Hall
	w.do(a, 0xd004, u64(500)) // another Hall, unknown to alice
	w.do(a, 0xd004, u64(600)) // offline, unknown to alice
	w.do(a, 0xd004, u64(999))
	w.do(a, 0xd004, []byte{1, 2}) // too short: no answer

	w.step("favourites (0xd101, 0xd102, 0xd103)")
	w.reg.Introduce("000000000000000a", 500, 600) // partners lent to alice: she may keep them as favourites
	w.do(a, 0xd103)
	w.do(a, 0xd101, u64(999))
	w.do(a, 0xd101, u64(100))
	w.do(a, 0xd101, u64(600))
	w.do(a, 0xd101, u64(500))
	w.do(a, 0xd101, u64(200))
	w.do(a, 0xd101, u64(200)) // twice
	w.do(a, 0xd103)
	w.do(a, 0xd004, u64(600)) // a favorite: its account is given
	w.do(a, 0xd004, u64(500))
	w.do(a, 0xd102, u64(500))
	w.do(a, 0xd102, u64(500)) // not a favorite any more
	w.do(a, 0xd102, []byte{1})
	w.do(a, 0xd103)

	w.step("gifts (0xf001..0xf007)")
	gift := func(to uint64, count byte) []byte { return cat(u64(to), []byte{3}, u16(0x1234), []byte{count}) }
	w.do(a, 0xf001, gift(200, 2))
	w.do(a, 0xf001, gift(100, 1)) // to oneself
	w.do(a, 0xf001, gift(999, 1))
	w.do(a, 0xf001, gift(200, 0)) // nothing
	w.do(a, 0xf001, []byte{1, 2}) // too short: no answer
	w.do(b, 0xf004)
	w.do(b, 0xf005)
	w.do(a, 0xf006, u64(1)) // not alice's
	w.do(b, 0xf006, u64(1))
	w.do(b, 0xf006, u64(1)) // taken
	w.do(b, 0xf006, []byte{1})
	w.do(a, 0xf002)
	w.do(a, 0xf003)
	w.do(b, 0xf003)
	w.do(a, 0xf001, gift(201, 1)) // to bob's other character: bob is told
	sid, to := w.st.SendSystemGift("000000000000000b", game.Item{Type: 4, ID: 0x55}, 1, w.clock.Now())
	w.printf("admin system gift %d to %v", sid, to)
	w.hall.NotifyGift(to)
	w.hall.NotifyGift([]game.Account{"000000000000000f", "000000000000000a"})
	w.settle()
	w.do(b, 0xf004)
	w.do(b, 0xf005)
	w.do(b, 0xf006, u64(sid)) // a system gift, with either command
	w.do(b, 0xf007, u64(2))   // a gift of a player, with either command
	w.do(b, 0xf004)

	w.step("chat (0xb001)")
	msg := func(typ uint16, to uint64, n uint16, text string) []byte {
		return cat(u16(typ), u64(to), u16(n), []byte(text))
	}
	w.do(a, 0xb001, msg(0, 0, 5, "hello"))  // the Hall
	w.do(a, 0xb001, msg(3, 500, 3, "hey"))  // a player of another Hall
	w.do(a, 0xb001, msg(3, 100, 4, "self")) // oneself: nobody
	w.do(a, 0xb001, msg(3, 999, 4, "gone")) // nobody
	w.do(a, 0xb001, msg(2, 0, 3, "PTJ"))    // party channel, no party: nobody
	w.do(a, 0xb001, msg(0, 0, 50, "short")) // length cut to the text
	w.do(a, 0xb001, msg(0, 0, 513, strings.Repeat("x", 513)))
	w.do(a, 0xb001, []byte{1, 2, 3})
	w.step("chat: flood")
	for i := 0; i < 10; i++ {
		a.cmd(0xb001, msg(0, 0, 1, fmt.Sprint(i)))
	}
	w.settle(a)
	w.clock.Add(time.Second)
	w.do(a, 0xb001, msg(0, 0, 4, "more"))

	w.step("parties: settings and searches")
	w.do(a, 0xe008, []byte{2, 1, 0, 0})
	w.do(a, 0xe008, []byte{2})       // too short
	w.do(b, 0xe009, []byte{1, 0, 0}) // no party
	w.do(a, 0xe009, []byte{1, 3, 0})
	w.do(a, 0xe009, []byte{1, 0})
	w.do(a, 0xe002)
	w.do(b, 0xd502, []byte{0xff, 0xff, 0xff})
	w.do(b, 0xd502, []byte{3, 0xff, 0xff})
	w.do(b, 0xd502, []byte{2, 1, 3})
	w.do(b, 0xd502, []byte{2, 1, 0})
	w.do(b, 0xd502)
	w.do(a, 0xd502, []byte{0xff, 0xff, 0xff}) // its own party
	w.do(e, 0xd502, []byte{0xff, 0xff, 0xff}) // another Hall
	w.do(c, 0xd501, []byte{0xff, 0xff, 0xff, 0xff})
	w.do(e, 0xd501, []byte{0xff, 0xff, 0xff, 0xff})

	w.step("parties: joining")
	w.ask(b, a)
	w.ask(c, a)
	w.ask(d, a)
	w.do(a, 0xe001, u64(200))
	w.do(a, 0xe001, u64(999))
	w.do(a, 0xe001, u64(500)) // another Hall
	w.do(a, 0xe001, u64(100)) // oneself
	w.do(a, 0xe001, []byte{1})
	w.do(c, 0xe001, u64(400)) // carol leads no party
	w.do(b, 0xe001, u64(300)) // bob is a member, not a leader
	w.do(a, 0xe001, u64(200)) // already a member
	w.do(a, 0xe001, u64(300))
	w.do(a, 0xe001, u64(400)) // full
	w.do(d, 0xd502, []byte{0xff, 0xff, 0xff})
	w.do(b, 0xe007)
	w.do(d, 0xe007) // no party
	w.do(a, 0xb001, msg(2, 0, 3, "PTJ"))
	w.do(d, 0xb001, msg(2, 0, 3, "RDY"))

	w.step("parties: hiding, cancelling, leaving")
	w.do(a, 0xe00b, []byte{1})
	w.do(c, 0xe00b, []byte{1}) // not a leader
	w.do(d, 0xd502, []byte{0xff, 0xff, 0xff})
	w.do(a, 0xe00a, u64(300))
	w.do(a, 0xe00a, u64(400)) // not a member
	w.do(a, 0xe00a, u64(100)) // the leader
	w.do(a, 0xe00a, []byte{1})
	w.do(a, 0xe004, []byte{1})
	w.do(a, 0xe005)
	w.do(a, 0xe006)
	w.do(b, 0xe008, []byte{3, 1, 0, 0}) // bob leaves alice's party for his own
	w.do(b, 0xe003)
	w.do(a, 0xe003)
	w.do(c, 0xe008, []byte{3, 2, 1, 0})
	w.ask(d, c)
	w.ask(a, c)
	w.do(c, 0xe001, u64(400))
	w.do(c, 0xe001, u64(100))
	w.do(c, 0xe003) // the leader leaves: the party is over
	w.do(d, 0xe007)
	w.do(a, 0xe003) // in no party
	w.halls()

	w.step("battle rooms")
	w.do(a, 0xe101, []byte{0})
	w.do(a, 0xe101, []byte{4})
	w.do(a, 0xe101)
	w.do(a, 0xe101, []byte{1})
	w.do(a, 0xe102)
	w.do(b, 0xe101, []byte{1})
	w.do(b, 0xe102)
	w.do(a, 0xe106, u64(0xabc))
	w.do(b, 0xe106, u64(0xdef)) // a guest cannot change it
	w.do(a, 0xe106, u64(0))
	w.do(c, 0xe106, u64(0x123)) // in no room
	w.do(a, 0xe106, []byte{1})
	w.do(a, 0xe104)
	w.do(c, 0xe101, []byte{1}) // the room is playing: another one
	w.do(c, 0xe102)
	w.do(c, 0xe107, []byte{1, 0})
	w.do(c, 0xe10a, []byte{0, 1, 1})
	w.do(c, 0xe108, []byte{0, 1, 0}, u64(300))
	w.do(c, 0xe10b, []byte{0})
	w.do(b, 0xe105)            // leaves: alice's room is open again
	w.do(d, 0xe101, []byte{1}) // the oldest open room
	w.do(d, 0xe102)
	w.do(e, 0xe102) // in no room
	w.halls()

	w.step("battle rooms: parties and leaving")
	w.do(c, 0xe008, []byte{2, 1, 0, 0})
	w.ask(b, c)
	w.do(c, 0xe001, u64(200))
	w.do(c, 0xe101, []byte{2})
	w.do(b, 0xe102)
	w.do(c, 0xe102)
	w.do(e, 0xe101, []byte{2})
	w.do(a, 0xe101, []byte{2}) // alice leaves her room (dave is told)
	w.do(a, 0xe102)
	w.do(b, 0xe103) // a member leaves alone
	w.do(c, 0xe102)
	w.do(c, 0xe101, []byte{3})
	w.do(b, 0xe101, []byte{3})
	w.do(c, 0xe103) // the leader takes the rest of the team
	w.halls()

	w.step("generic answers and unknown commands")
	for _, cmd := range []uint16{0xd006, 0xd503, 0xd703, 0xd005, 0xd007, 0xd702, 0xf000, 0xe109, 0xe1f0, 0xe0ff, 0xc123} {
		w.do(a, cmd, []byte{1})
	}

	w.step("log-out and auto patrol (0x9009)")
	w.do(d, 0x9009, []byte{1})
	_, ch, _ := w.st.Lookup(400)
	w.printf("store 400 no_patrol=%v", ch.NoPatrol)
	w.do(d, 0x9009, []byte{0})
	_, ch, _ = w.st.Lookup(400)
	w.printf("store 400 no_patrol=%v", ch.NoPatrol)
	w.do(d, 0x9009)

	w.step("a newer connection replaces the old one")
	b2 := w.dial("bob2", "nrt", 200)
	b2.login(tokB)
	b.expectClosed()
	w.settle(b2)
	w.do(b2, 0xe007)
	w.do(a, 0xb001, msg(0, 0, 2, "hi"))

	w.step("disconnections")
	w.do(c, 0xe008, []byte{2, 1, 0, 0})
	w.ask(d, c)
	w.do(c, 0xe001, u64(400))
	w.do(c, 0xe101, []byte{1})
	w.do(a, 0xe101, []byte{1})
	w.do(a, 0xe102)
	w.do(c, 0xe102)
	w.do(d, 0xe102)
	d.close()
	w.settle()
	c.close()
	w.settle()
	w.halls()
	w.do(a, 0xd501, []byte{0xff, 0xff, 0xff, 0xff})

	w.step("parties: invitations")
	w.clock.Add(time.Minute)
	w.do(a, 0xe008, []byte{2, 1, 0, 0})
	w.do(a, 0xe001, u64(200))                   // bob's game said nothing: refused
	w.do(a, 0xb001, msg(3, 200, 3, "PST"))      // alice's game asks for his status...
	w.do(b2, 0xb001, msg(3, 100, 7, "PSR:0,0")) // ...and his game answers that he has no party
	w.do(a, 0xe001, u64(200))                   // the invitation: bob is asked, alice waits
	w.do(b2, 0xe007)                            // his game shows the party with its question
	w.do(b2, 0xe003)                            // he refuses: alice gets her answer
	w.do(a, 0xb001, msg(3, 200, 3, "PST"))
	w.do(b2, 0xb001, msg(3, 100, 7, "PSR:0,0"))
	w.do(a, 0xe001, u64(200)) // not again so soon
	w.clock.Add(time.Minute)
	w.do(a, 0xb001, msg(3, 200, 3, "PST"))
	w.do(b2, 0xb001, msg(3, 100, 7, "PSR:0,0"))
	w.do(a, 0xe001, u64(200))
	w.do(a, 0xe00a, u64(200)) // alice gives up
	w.do(b2, 0xe002)          // his late answer fails
	w.do(a, 0xb001, msg(3, 200, 3, "PST"))
	w.do(b2, 0xb001, msg(3, 100, 7, "PSR:0,0"))
	w.do(a, 0xe001, u64(200))
	w.do(b2, 0xd009, u64(100)) // he accepts: his game looks for the Hall of the leader...
	w.do(b2, 0xe002)           // ...and enters the party: alice gets her answer, both the list

	w.step("parties: a quest")
	w.do(a, 0xb001, msg(2, 0, 7, "RDY:0,1")) // the ready checks
	w.do(b2, 0xb001, msg(2, 0, 3, "RDY"))
	w.do(a, 0xe109) // the start: the party is in its quest room
	w.do(a, 0xb001, msg(2, 0, 3, "BGN"))
	w.do(b2, 0xe109)
	w.do(b2, 0xe102) // the party, its leader first, and no Steam lobby
	w.do(a, 0xe102)
	w.do(a, 0xb001, msg(2, 0, 20, "RID:0123456789abcdef")) // the leader gives it on the party channel
	w.halls()
	w.do(b2, 0xe103) // the member gives up: alice is told
	w.do(a, 0xe003)  // the party is over, and its quest room with it
	w.do(a, 0xe102)
	w.halls()

	w.drain()
	w.check()
}
