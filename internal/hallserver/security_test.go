package hallserver

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// These tests check that one client cannot take the Hall away from the
// others, and that a player cannot pass for another or read its packets.

// TestOnePlacePerCharacter checks that a character takes one place in its
// Hall however many connections it opens: the newest one replaces the others.
func TestOnePlacePerCharacter(t *testing.T) {
	th := startAgents(t)
	tok := th.enter("000000000000000a", 100, 1)
	var games []*fakeGame
	for i := 0; i < 12; i++ {
		g := th.dial(th.rt, 100)
		g.login(tok)
		games = append(games, g)
	}
	last := games[len(games)-1]
	for _, g := range games[:len(games)-1] {
		g.expectClosed()
	}
	last.move(0, 0, 0)
	last.move(100, 0, 100)
	if n := th.servers.PlayersIn(1); n != 1 {
		t.Fatalf("one character counts as %d players", n)
	}
	b := th.join(th.rt, "000000000000000b", 200)
	b.move(0, 0, 0)
	seen := 0
	for _, a := range others(t, b.move(5, 0, 5)) {
		if a.ID == 100 {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("another player sees %d avatars of the character", seen)
	}
	if !th.servers.InHall(100) || th.servers.PlayersIn(1) != 2 {
		t.Fatalf("presence: %v %d", th.servers.InHall(100), th.servers.PlayersIn(1))
	}
}

// dialFrom opens a connection from a local address (the addresses of
// 127.0.0.0/8 stand for as many machines).
func dialFrom(t *testing.T, ip net.IP, addr string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: ip}}).Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// dropped reports whether the server closed a connection.
func dropped(conn net.Conn) bool {
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err := conn.Read(make([]byte, 1))
	var ne net.Error
	return !(errors.As(err, &ne) && ne.Timeout())
}

// TestSilentConnections checks that connections that never log in cannot
// keep the players out: they share a small part of the places, the oldest
// one gives its place when it is full, and one address only gets a few.
func TestSilentConnections(t *testing.T) {
	th := startAgents(t)
	// One address: a few waiting connections, no more.
	one := net.IPv4(127, 0, 2, 1)
	var mine []net.Conn
	for i := 0; i < maxWaitingPerAddress; i++ {
		mine = append(mine, dialFrom(t, one, th.rt))
	}
	time.Sleep(100 * time.Millisecond)
	if !dropped(dialFrom(t, one, th.rt)) {
		t.Fatal("one address holds more waiting connections than allowed")
	}
	if dropped(mine[0]) {
		t.Fatal("a waiting connection closed before the places were taken")
	}
	// Many addresses take every waiting place: the oldest connections give
	// theirs to the newcomers.
	for ip := 2; len(mine) < maxWaiting+8; ip++ {
		for i := 0; i < maxWaitingPerAddress && len(mine) < maxWaiting+8; i++ {
			mine = append(mine, dialFrom(t, net.IPv4(127, 0, 2, byte(ip)), th.rt))
		}
	}
	time.Sleep(100 * time.Millisecond)
	if !dropped(mine[0]) || !dropped(mine[7]) {
		t.Fatal("the oldest waiting connections kept their places")
	}
	if dropped(mine[len(mine)-1]) {
		t.Fatal("the newest waiting connection was closed")
	}
	// A player still gets in, on both servers, and is not counted as
	// waiting any more: later silent connections do not close it.
	tok := th.enter("000000000000000a", 100, 1)
	rt := th.dial(th.rt, 100)
	rt.login(tok)
	nrt := th.dial(th.nrt, 100)
	nrt.login(tok)
	for ip := 100; ip < 100+maxWaiting/maxWaitingPerAddress+1; ip++ {
		for i := 0; i < maxWaitingPerAddress; i++ {
			dialFrom(t, net.IPv4(127, 0, 3, byte(ip)), th.rt)
		}
	}
	time.Sleep(100 * time.Millisecond)
	rt.move(0, 0, 0)
	if h, _ := nrt.ask(CmdNRTHeartbeat, nil); h.Extra != 0 {
		t.Fatal("heartbeat refused")
	}
	th.servers.rt.mu.Lock()
	waiting, total := len(th.servers.rt.waiting), len(th.servers.rt.clients)
	th.servers.rt.mu.Unlock()
	if waiting > maxWaiting || total > maxWaiting+1 {
		t.Fatalf("%d waiting connections, %d in total", waiting, total)
	}
}

// TestHallTokenLifetime checks that a Hall token only opens connections for
// a while after enterlobby gave it.
func TestHallTokenLifetime(t *testing.T) {
	th := startAgents(t)
	tok := th.enter("000000000000000a", 100, 1)
	s, _ := th.reg.CheckHallToken(100, hex.EncodeToString(tok), time.Time{})
	th.reg.Update(s, func(x *session.Session) { x.EnteredAt = time.Now().Add(-tokenLifetime - time.Minute) })
	g := th.dial(th.nrt, 100)
	g.send(CmdLogin, append(u64(100), tok...))
	g.expectClosed()
	th.reg.Update(s, func(x *session.Session) { x.EnteredAt = time.Now().Add(-tokenLifetime + time.Minute) })
	th.dial(th.nrt, 100).login(tok)
}

// playerKeys runs the Hall servers as by default: without a key of their
// own, each player using the key enterlobby gave it.
func playerKeys(t *testing.T, trace *lockedBuffer) *testHall {
	st, err := store.Open(t.TempDir() + "/data.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg := session.NewRegistry()
	cfg := Config{Sessions: reg}
	if trace != nil {
		cfg.NRTTrace = trace
	}
	servers := New(hall.New(st, reg), cfg)
	l1, _ := net.Listen("tcp", "127.0.0.1:0")
	l2, _ := net.Listen("tcp", "127.0.0.1:0")
	go servers.Serve(l1, l2)
	t.Cleanup(func() { l1.Close(); l2.Close() })
	return &testHall{t: t, rt: l1.Addr().String(), nrt: l2.Addr().String(), reg: reg, st: st, servers: servers}
}

// enterWithKey records a player in Hall 1 as enterlobby does, with a key of
// its own, and returns its Hall token and its cipher.
func (th *testHall) enterWithKey(account game.Account, id game.CharacterID, key string) ([]byte, *proto.Cipher) {
	tok := th.enter(account, id, 1)
	s, _ := th.reg.CheckHallToken(id, hex.EncodeToString(tok), time.Time{})
	th.reg.Update(s, func(x *session.Session) { x.HallKey = key })
	c, err := proto.NewCipher(key)
	if err != nil {
		th.t.Fatal(err)
	}
	return tok, c
}

// game connects a game that says HELLO as character id and encrypts what
// follows with c.
func (th *testHall) game(addr string, c *proto.Cipher, id game.CharacterID) *fakeGame {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		th.t.Fatal(err)
	}
	th.t.Cleanup(func() { conn.Close() })
	conn.Write(proto.EncodeHello(uint64(id)))
	return &fakeGame{t: th.t, conn: conn, r: bufio.NewReader(conn), c: c, id: id}
}

// helloAnswered reports whether the server answered the HELLO of a game.
func helloAnswered(g *fakeGame) bool {
	want := proto.EncodeHello(uint64(g.id))
	got := make([]byte, len(want))
	g.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := io.ReadFull(g.r, got)
	return err == nil && bytes.Equal(got, want)
}

// shut reports whether the server closed the connection of a game without
// sending it anything more.
func shut(g *fakeGame) bool {
	g.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := g.r.Read(make([]byte, 1))
	var ne net.Error
	return n == 0 && err != nil && !(errors.As(err, &ne) && ne.Timeout())
}

// TestPlayerKeys checks that each player talks to the Hall servers with the
// key enterlobby gave it, and with no other.
func TestPlayerKeys(t *testing.T) {
	th := playerKeys(t, nil)
	const keyA, keyB = "000102030405060708090a0b0c0d0e0f", "f0e0d0c0b0a090807060504030201000"
	tokA, a := th.enterWithKey("000000000000000a", 100, keyA)
	tokB, b := th.enterWithKey("000000000000000b", 200, keyB)

	// Each player on both servers, with its own key: they see each other.
	ga, gb := th.game(th.rt, a, 100), th.game(th.rt, b, 200)
	if !helloAnswered(ga) || !helloAnswered(gb) {
		t.Fatal("HELLO not answered")
	}
	ga.login(tokA)
	gb.login(tokB)
	ga.move(0, 0, 0)
	gb.move(0, 0, 0)
	ga.move(10, 0, 10)
	if seen := others(t, gb.move(20, 0, 20)); len(seen) != 1 || seen[0].ID != 100 {
		t.Fatalf("players with different keys do not see each other: %+v", seen)
	}
	na := th.game(th.nrt, a, 100)
	if !helloAnswered(na) {
		t.Fatal("NRT HELLO not answered")
	}
	na.login(tokA)
	if h, _ := na.ask(CmdNRTHeartbeat, nil); h.Extra != 0 {
		t.Fatal("heartbeat refused")
	}

	// Anyone gets an answer to a HELLO, which tells nothing. But a log-in
	// only opens with the key of the character the HELLO named: not with
	// the key of another player, a key nobody was given, the key of a
	// player who entered too long ago, or for a character that did not
	// enter.
	other, _ := proto.NewCipher("ffffffffffffffffffffffffffffffff")
	s, _ := th.reg.CheckHallToken(200, hex.EncodeToString(tokB), time.Time{})
	th.reg.Update(s, func(x *session.Session) { x.EnteredAt = time.Now().Add(-tokenLifetime - time.Minute) })
	for _, c := range []struct {
		name string
		key  *proto.Cipher
		id   game.CharacterID
		tok  []byte
	}{
		{"key of another player", b, 100, tokA},
		{"unknown key", other, 100, tokA},
		{"old key", b, 200, tokB},
		{"character that did not enter", a, 300, tokA},
	} {
		g := th.game(th.nrt, c.key, c.id)
		if !helloAnswered(g) {
			t.Fatalf("%s: HELLO not answered", c.name)
		}
		g.send(CmdLogin, append(u64(uint64(c.id)), c.tok...))
		if !shut(g) {
			t.Fatalf("%s: the connection stays open after its log-in", c.name)
		}
	}
	// The first player is still there.
	if h, _ := na.ask(CmdNRTHeartbeat, nil); h.Extra != 0 {
		t.Fatal("heartbeat refused")
	}
}

// TestGameHello pins the first packet of a connection as DBXV.exe sends it:
// the HELLO in clear, whatever the key of the player (docs/PROTOCOL.md,
// "Hall TCP sessions"). The server must accept exactly these bytes, and no
// HELLO that is encrypted like a command.
func TestGameHello(t *testing.T) {
	th := playerKeys(t, nil)
	tok, c := th.enterWithKey("000000000000000a", 0x10000001200, "000102030405060708090a0b0c0d0e0f")
	hello := []byte{0x0d, 0x00, 'H', 'E', 'L', 'L', 'O', 0x00, 0x12, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00}
	for _, addr := range []string{th.rt, th.nrt} {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conn.Write(hello)
		g := &fakeGame{t: t, conn: conn, r: bufio.NewReader(conn), c: c, id: 0x10000001200}
		got := make([]byte, len(hello))
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(g.r, got); err != nil || !bytes.Equal(got, hello) {
			t.Fatalf("answer to the HELLO of a game: %x (%v)", got, err)
		}
		g.login(tok)
	}
	// The same HELLO, encrypted: closed without an answer.
	conn, err := net.Dial("tcp", th.rt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.Write(encryptedHello(c, 0x10000001200))
	if !shut(&fakeGame{t: t, conn: conn, r: bufio.NewReader(conn)}) {
		t.Fatal("encrypted HELLO answered")
	}
}

// lockedBuffer is a packet trace the test can read.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// TestTraceHidesToken checks that the packet trace (trace_packets) shows a
// log-in without its Hall token.
func TestTraceHidesToken(t *testing.T) {
	var trace lockedBuffer
	th := playerKeys(t, &trace)
	tok, c := th.enterWithKey("000000000000000a", 100, "000102030405060708090a0b0c0d0e0f")
	g := th.game(th.nrt, c, 100)
	if !helloAnswered(g) {
		t.Fatal("HELLO not answered")
	}
	g.login(tok)
	g.ask(CmdNRTHeartbeat, nil)
	text := trace.String()
	if !strings.Contains(text, "cmd=0x9001") || !strings.Contains(text, "cmd=0x8000") {
		t.Fatalf("trace: %s", text)
	}
	if strings.Contains(text, hex.EncodeToString(tok)) || strings.Contains(text, hex.EncodeToString(tok[:8])+hex.EncodeToString(tok[8:])) {
		t.Fatalf("the Hall token is in the trace: %s", text)
	}
}

// flakyListener fails its first Accept calls, as a listener out of file
// descriptors does.
type flakyListener struct {
	net.Listener
	mu       sync.Mutex
	failures int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	fail := l.failures > 0
	if fail {
		l.failures--
	}
	l.mu.Unlock()
	if fail {
		return nil, errors.New("accept: too many open files")
	}
	return l.Listener.Accept()
}

// TestServeSurvivesAcceptErrors checks that a passing error of Accept does
// not stop a Hall server for good.
func TestServeSurvivesAcceptErrors(t *testing.T) {
	c, _ := proto.NewCipher("00112233445566778899aabbccddeeff")
	st, err := store.Open(t.TempDir() + "/data.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg := session.NewRegistry()
	servers := New(hall.New(st, reg), Config{Cipher: c, Sessions: reg})
	l1, _ := net.Listen("tcp", "127.0.0.1:0")
	l2, _ := net.Listen("tcp", "127.0.0.1:0")
	stopped := make(chan error, 1)
	go func() { stopped <- servers.Serve(&flakyListener{Listener: l1, failures: 3}, l2) }()
	th := &testHall{t: t, c: c, rt: l1.Addr().String(), nrt: l2.Addr().String(), reg: reg, st: st, servers: servers}
	g := th.dial(th.rt, 100) // waits for the server HELLO
	g.login(th.enter("000000000000000a", 100, 1))
	select {
	case err := <-stopped:
		t.Fatalf("the servers stopped: %v", err)
	default:
	}
	// Closing the listeners ends them.
	l1.Close()
	l2.Close()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the servers did not stop with their listeners")
	}
}
