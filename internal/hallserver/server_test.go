package hallserver

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/store"
	"xvserver/internal/wire"
)

// The rules the tests expect: the flag of a present avatar, the chat limits.
const (
	avatarPresent = 0x01
	maxChatBody   = 512
	chatBurst     = 8
	msgParty      = 2
)

// Commands as the fake games send them (the servers know them by their
// command tables).
const (
	CmdLogin            = 0x9001
	CmdRTData           = 0x0000
	CmdNRTHeartbeat     = 0x8000
	CmdNRTLogout        = 0x9009
	CmdNRTMessage       = 0xb001
	CmdNRTCharGet       = 0xd001
	CmdNRTCharInfo      = 0xd002
	CmdNRTNames         = 0xd003
	CmdNRTOwnerInfo     = 0xd004
	CmdNRTPlayRecords   = 0xd008
	CmdNRTPlayerHall    = 0xd009
	CmdNRTFavoriteAdd   = 0xd101
	CmdNRTFavoriteDel   = 0xd102
	CmdNRTFavorites     = 0xd103
	CmdNRTSearchPlayers = 0xd501
	CmdNRTSearchParties = 0xd502
	CmdNRTPartyAdd      = 0xe001
	CmdNRTPartyOpen     = 0xe002
	CmdNRTPartyLeave    = 0xe003
	CmdNRTPartyInfo     = 0xe007
	CmdNRTPartySettings = 0xe008
	CmdNRTRoomEnter     = 0xe101
	CmdNRTRoomInfo      = 0xe102
	CmdNRTRoomLeave     = 0xe103
	CmdNRTRoomStart     = 0xe104
	CmdNRTRoomQuit      = 0xe105
	CmdNRTSteamLobby    = 0xe106
	CmdNRTRoomList      = 0xe107
	CmdNRTRoomPlayers   = 0xe108
	CmdNRTRoomSearch    = 0xe10a
	CmdNRTRoomFlag      = 0xe10b
	CmdNRTNotice        = 0xf000
	CmdNRTGiftSend      = 0xf001
	CmdNRTGiftsSent     = 0xf002
	CmdNRTGiftsRecv     = 0xf003
	CmdNRTGiftStatus    = 0xf004
	CmdNRTGiftBox       = 0xf005
	CmdNRTGiftTake      = 0xf006
	CmdNRTGiftTakeSys   = 0xf007
)

// testHall runs both Hall servers on local ports, with an empty data store.
type testHall struct {
	t       *testing.T
	c       *proto.Cipher
	rt, nrt string // addresses
	reg     *session.Registry
	st      *store.Store
	servers *Servers
}

func startAgents(t *testing.T) *testHall {
	c, err := proto.NewCipher("00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir() + "/data.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg := session.NewRegistry()
	world := hall.New(st, reg)
	servers := New(world, Config{Cipher: c, Sessions: reg, PushInterval: 50 * time.Millisecond})
	l1, _ := net.Listen("tcp", "127.0.0.1:0")
	l2, _ := net.Listen("tcp", "127.0.0.1:0")
	go servers.Serve(l1, l2)
	t.Cleanup(func() { l1.Close(); l2.Close() })
	return &testHall{t: t, c: c, rt: l1.Addr().String(), nrt: l2.Addr().String(), reg: reg, st: st, servers: servers}
}

// enter records a player in Hall h as enterlobby does, and returns its
// Hall token.
func (th *testHall) enter(account game.Account, id game.CharacterID, h game.HallID) []byte {
	s := th.reg.Login(account, uint64(id), "eu")
	tok := make([]byte, 16)
	binary.LittleEndian.PutUint64(tok, uint64(id))
	th.reg.Update(s, func(x *session.Session) {
		x.Character, x.Hall, x.HallToken, x.EnteredAt = id, h, hex.EncodeToString(tok), time.Now()
	})
	return tok
}

// dial connects a game to the server at addr and completes the HELLO.
func (th *testHall) dial(addr string, id game.CharacterID) *fakeGame {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		th.t.Fatal(err)
	}
	g := &fakeGame{t: th.t, conn: conn, r: bufio.NewReader(conn), c: th.c, id: id}
	// The game says HELLO in clear; the server answers the same.
	want := proto.EncodeHello(uint64(id))
	conn.Write(want)
	got := make([]byte, len(want))
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(g.r, got); err != nil || !bytes.Equal(got, want) {
		th.t.Fatalf("expected server HELLO, got %x (%v)", got, err)
	}
	return g
}

// encryptedHello is a HELLO encrypted like a command: no game sends it.
func encryptedHello(c *proto.Cipher, id game.CharacterID) []byte {
	outer := c.Encrypt(proto.EncodeHello(uint64(id))[2:])
	return append(binary.LittleEndian.AppendUint16(nil, uint16(len(outer))), outer...)
}

// join enters a player in Hall 1 and logs it in to the server at addr.
func (th *testHall) join(addr string, account game.Account, id game.CharacterID) *fakeGame {
	tok := th.enter(account, id, 1)
	g := th.dial(addr, id)
	g.login(tok)
	return g
}

// fakeGame speaks the client side of the RT/NRT protocol like DBXV.exe.
type fakeGame struct {
	t     *testing.T
	conn  net.Conn
	r     *bufio.Reader
	c     *proto.Cipher
	id    game.CharacterID
	seq   uint64
	state uint16
}

func (g *fakeGame) read() *proto.Packet {
	g.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	p, err := proto.ReadPacket(g.r, g.c, proto.MaxPacket)
	if err != nil {
		g.t.Fatalf("read: %v", err)
	}
	return p
}

func (g *fakeGame) send(cmd uint16, body []byte) {
	b := binary.LittleEndian.AppendUint64(nil, g.seq)
	g.seq++
	b = binary.LittleEndian.AppendUint16(b, g.state)
	b = binary.LittleEndian.AppendUint16(b, cmd)
	g.conn.Write(proto.EncodePacket(g.c, append(b, body...)))
}

// readCmd reads packets until one with the given command arrives.
func (g *fakeGame) readCmd(cmd uint16) (proto.Header, []byte) {
	for i := 0; i < 20; i++ {
		p := g.read()
		h, ok := proto.ParseHeader(p.Data)
		if ok && h.Cmd == cmd {
			return h, p.Data[proto.HeaderSize:]
		}
	}
	g.t.Fatalf("cmd %#x not received", cmd)
	return proto.Header{}, nil
}

// login sends the 0x9001 log-in (the same on both servers).
func (g *fakeGame) login(token []byte) {
	g.send(CmdLogin, append(u64(uint64(g.id)), token...))
	h, _ := g.readCmd(CmdLogin)
	g.state = h.State
}

// ask sends an NRT command (the player's character, then arg) and returns the
// header and the body of the answer; NRT server packets carry a u64 after
// the 14-byte header, which is skipped.
func (g *fakeGame) ask(cmd uint16, arg []byte) (proto.Header, []byte) {
	g.send(cmd, append(u64(uint64(g.id)), arg...))
	h, body := g.readCmd(cmd)
	return h, body[8:]
}

func (g *fakeGame) move(x, y, z int32) []byte {
	g.send(CmdRTData, appendEntry(nil, &hall.Avatar{ID: g.id, X: x, Y: y, Z: z, Pose: 1, Gear: 1}))
	h, body := g.readCmd(CmdRTData)
	g.state = h.State
	return body
}

// expectClosed checks that the server closed the connection.
func (g *fakeGame) expectClosed() {
	g.t.Helper()
	g.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, err := proto.ReadPacket(g.r, g.c, proto.MaxPacket); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				g.t.Fatal("connection still open")
			}
			return
		}
	}
}

// u64 encodes a little-endian u64.
func u64(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }

func others(t *testing.T, body []byte) []hall.Avatar {
	if len(body) < entrySize+2 {
		t.Fatalf("short data packet")
	}
	n := int(binary.LittleEndian.Uint16(body[entrySize:]))
	var out []hall.Avatar
	for i := 0; i < n; i++ {
		e, ok := parseEntry(body[entrySize+2+i*entrySize:])
		if !ok {
			t.Fatalf("bad entry")
		}
		out = append(out, e)
	}
	return out
}

func chat(from, to game.CharacterID, text string) []byte {
	msg := binary.LittleEndian.AppendUint64(nil, uint64(from))
	msg = binary.LittleEndian.AppendUint16(msg, 0)
	msg = binary.LittleEndian.AppendUint64(msg, uint64(to))
	msg = binary.LittleEndian.AppendUint16(msg, uint16(len(text)))
	return append(msg, text...)
}

// askToJoin sends the join request of a game to the leader of a party (a
// private "PTH" message, type 3), who receives it.
func askToJoin(member, leader *fakeGame) {
	msg := chat(member.id, leader.id, "PTH:name,x,0000000000000000,1")
	binary.LittleEndian.PutUint16(msg[8:], 3)
	member.send(CmdNRTMessage, msg)
	leader.readCmd(CmdNRTMessage)
}

// must drops the header of an ask answer.
func must(_ proto.Header, body []byte) []byte { return body }

func TestHallTwoPlayers(t *testing.T) {
	th := startAgents(t)
	le := binary.LittleEndian
	// Both players are in Hall 1 (as enterlobby would record it).
	tokA := th.enter("000000000000000a", 100, 1)
	tokB := th.enter("000000000000000b", 200, 1)

	a := th.dial(th.rt, 100)
	b := th.dial(th.rt, 200)
	a.login(tokA)
	b.login(tokB)
	// Walk both clients through states 1 -> 2 -> 3.
	for i := 0; i < 3; i++ {
		a.move(1000, 0x01000000, 2000)
		b.move(3000, 0x01000000, 4000)
	}
	if a.state != rtStateActive || b.state != rtStateActive {
		t.Fatalf("states %d %d", a.state, b.state)
	}
	// B moves: A must get B's position, with the "present" flag.
	b.move(3500, 0x01000000, 4500)
	got := others(t, a.move(1000, 0x01000000, 2000))
	if len(got) != 1 || got[0].ID != 200 || got[0].X != 3500 || got[0].Flags&avatarPresent == 0 {
		t.Fatalf("A sees %+v", got)
	}

	// Server push: when B moves again, A receives an unsolicited update.
	time.Sleep(60 * time.Millisecond)
	b.move(3600, 0x01000000, 4600)
	_, body := a.readCmd(CmdRTData)
	if o := others(t, body); len(o) != 1 || o[0].X != 3600 {
		t.Fatalf("push: %+v", o)
	}

	// NRT: B publishes its character, A fetches it with d001.
	na, nb := th.dial(th.nrt, 100), th.dial(th.nrt, 200)
	na.login(tokA)
	nb.login(tokB)
	var rec game.Record
	copy(rec.Basic.Name[:], "PlayerB")
	char := rec.Bytes()
	nb.ask(CmdNRTCharInfo, append(le.AppendUint16(nil, 0), char...))

	h, body := na.ask(CmdNRTCharGet, le.AppendUint16(u64(200), 0))
	if h.Extra != 0 || le.Uint64(body) != 200 || !bytes.Equal(body[10:], char) {
		t.Fatalf("d001: extra=%d body=%x", h.Extra, body)
	}

	// Account of B (d004), which the game parses as its Steam ID.
	h, body = na.ask(CmdNRTOwnerInfo, u64(200))
	if h.Extra != 0 || le.Uint64(body) != 200 || string(body[8:]) != "000000000000000b" {
		t.Fatalf("d004: extra=%d body=%x", h.Extra, body)
	}
	// Unknown character: error code, no account.
	if h, body = na.ask(CmdNRTOwnerInfo, u64(999)); h.Extra == 0 || len(body) != 0 {
		t.Fatalf("d004 unknown: extra=%d body=%x", h.Extra, body)
	}

	// Play records (d008, "game data" of B, from the play data its account
	// saved): unknown characters are left out.
	th.st.SaveCharacter("000000000000000b", 0, 200, "PlayerB", nil)
	th.st.SavePlayRecord("000000000000000b", []byte(`{"playRecord":{"tpqClearCount":7}}`), 0)
	req := le.AppendUint64(le.AppendUint16(nil, 2), 200)
	h, body = na.ask(CmdNRTPlayRecords, le.AppendUint64(req, 999))
	if h.Extra != 0 || len(body) != 2+0xd5 || le.Uint16(body) != 1 || le.Uint64(body[2:]) != 200 || body[10] != 7 {
		t.Fatalf("d008: extra=%d body=%x", h.Extra, body)
	}
	// Hall of B (d009).
	if _, body = na.ask(CmdNRTPlayerHall, u64(200)); le.Uint64(body) != 1 {
		t.Fatalf("d009: %x", body)
	}

	// Chat (b001) from A to the Hall reaches B with A as sender.
	na.send(CmdNRTMessage, chat(na.id, 0, "hello"))
	_, body = nb.readCmd(CmdNRTMessage)
	if le.Uint64(body) != 100 || !bytes.HasSuffix(body, []byte("hello")) {
		t.Fatalf("chat: %x", body)
	}
}

// TestHallLoginChecks checks that only players holding the Hall token of
// their character get in.
func TestHallLoginChecks(t *testing.T) {
	th := startAgents(t)
	tok := th.enter("000000000000000a", 100, 1)
	th.enter("000000000000000b", 200, 1)

	// Wrong token.
	g := th.dial(th.rt, 100)
	g.send(CmdLogin, append(u64(100), bytes.Repeat([]byte{1}, 16)...))
	g.expectClosed()
	// Token of another character.
	g = th.dial(th.nrt, 200)
	g.send(CmdLogin, append(u64(200), tok...))
	g.expectClosed()
	// Log-in id different from the HELLO id.
	g = th.dial(th.rt, 200)
	g.send(CmdLogin, append(u64(100), tok...))
	g.expectClosed()
	// Any other command before the log-in.
	g = th.dial(th.rt, 100)
	g.send(CmdRTData, appendEntry(nil, &hall.Avatar{ID: 100, X: 1, Z: 1}))
	g.expectClosed()
	// Garbage, and an encrypted HELLO (the game says its own in clear).
	for _, junk := range [][]byte{{0xff, 0xff, 1, 2, 3}, encryptedHello(th.c, 100)} {
		conn, _ := net.Dial("tcp", th.rt)
		conn.Write(junk)
		(&fakeGame{t: t, conn: conn, r: bufio.NewReader(conn), c: th.c}).expectClosed()
	}
	// The right token still works, once.
	g = th.dial(th.rt, 100)
	g.login(tok)
	g.send(CmdLogin, append(u64(100), tok...))
	g.expectClosed()
}

// TestHallSeparation checks that players only see and hear their own Hall.
func TestHallSeparation(t *testing.T) {
	th := startAgents(t)
	tokA := th.enter("000000000000000a", 100, 1)
	tokB := th.enter("000000000000000b", 200, 2)
	a := th.dial(th.rt, 100)
	b := th.dial(th.rt, 200)
	a.login(tokA)
	b.login(tokB)
	for i := 0; i < 4; i++ {
		b.move(3000, 0x01000000, 4000)
		if o := others(t, a.move(1000, 0x01000000, 2000)); len(o) != 0 {
			t.Fatalf("A (Hall 1) sees %+v", o)
		}
	}
	na, nb := th.dial(th.nrt, 100), th.dial(th.nrt, 200)
	na.login(tokA)
	nb.login(tokB)
	na.send(CmdNRTMessage, chat(100, 0, "hall one"))
	na.send(CmdNRTMessage, chat(100, 200, "direct"))
	_, body := nb.readCmd(CmdNRTMessage)
	if !bytes.HasSuffix(body, []byte("direct")) {
		t.Fatalf("B got %q", body)
	}
	// The account of a player is only given to players of the same Hall.
	if h, body := na.ask(CmdNRTOwnerInfo, u64(200)); h.Extra == 0 || len(body) != 0 {
		t.Fatalf("account across Halls: extra=%d body=%x", h.Extra, body)
	}
}

// TestChatLimits checks that floods and oversized messages are dropped.
func TestChatLimits(t *testing.T) {
	th := startAgents(t)
	na := th.join(th.nrt, "000000000000000a", 100)
	nb := th.join(th.nrt, "000000000000000b", 200)
	na.send(CmdNRTMessage, chat(100, 0, string(bytes.Repeat([]byte{'x'}, maxChatBody+1))))
	for i := 0; i < 20; i++ {
		na.send(CmdNRTMessage, chat(100, 0, "spam"))
	}
	na.ask(CmdNRTHeartbeat, nil) // all messages processed
	n := 0
	for {
		nb.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		p, err := proto.ReadPacket(nb.r, th.c, proto.MaxPacket)
		if err != nil {
			break
		}
		if h, ok := proto.ParseHeader(p.Data); ok && h.Cmd == CmdNRTMessage {
			if len(p.Data) > 200 {
				t.Fatal("oversized message relayed")
			}
			n++
		}
	}
	if n != int(chatBurst) {
		t.Fatalf("%d messages relayed, want %d", n, int(chatBurst))
	}
}

// TestFavorites checks adding, listing and removing favorite players.
func TestFavorites(t *testing.T) {
	th := startAgents(t)
	for _, u := range []struct {
		account game.Account
		id      game.CharacterID
		name    string
	}{{"000000000000000a", 100, "PlayerA"}, {"000000000000000b", 200, "PlayerB"}} {
		th.st.Update(u.account, func(x *store.User) {
			x.Characters["0"] = &store.Character{ID: u.id, Name: u.name, Race: 3}
		})
	}
	na := th.join(th.nrt, "000000000000000a", 100)
	le := binary.LittleEndian
	// Unknown character and own character are refused.
	for _, target := range []uint64{999, 100} {
		if h, _ := na.ask(CmdNRTFavoriteAdd, u64(target)); h.Extra == 0 {
			t.Fatalf("favorite %d accepted", target)
		}
	}
	// B is not in the Hall: its account is only given once it is a favorite
	// (the game looks favorites up when entering the Hall, and waits).
	if h, _ := na.ask(CmdNRTOwnerInfo, u64(200)); h.Extra == 0 {
		t.Fatal("account of a stranger outside the Hall given")
	}
	// A character known by its id alone cannot become a favorite: that
	// would give the account of any player. B was lent to A as a partner.
	if h, _ := na.ask(CmdNRTFavoriteAdd, u64(200)); h.Extra == 0 {
		t.Fatal("a character never met became a favorite")
	}
	if h, _ := na.ask(CmdNRTOwnerInfo, u64(200)); h.Extra == 0 {
		t.Fatal("account of a stranger given after a refused favorite")
	}
	th.reg.Introduce("000000000000000a", 200)
	if h, body := na.ask(CmdNRTFavoriteAdd, u64(200)); h.Extra != 0 || le.Uint64(body) != 200 {
		t.Fatalf("add: extra=%d body=%x", h.Extra, body)
	}
	if h, body := na.ask(CmdNRTOwnerInfo, u64(200)); h.Extra != 0 || string(body[8:]) != "000000000000000b" {
		t.Fatalf("account of a favorite: extra=%d %x", h.Extra, body)
	}
	// B is offline: its saved record is given (d001), and its Hall is
	// reported as unknown (d009) so that the game does not wait for it.
	th.st.SetCharacterData("000000000000000b", 200, bytes.Repeat([]byte{9}, game.RecordSize))
	if h, body := na.ask(CmdNRTCharGet, le.AppendUint16(u64(200), 3)); h.Extra != 0 || len(body) != 8+2+16 || body[10] != 9 {
		t.Fatalf("d001 offline: extra=%d %x", h.Extra, body)
	}
	if h, _ := na.ask(CmdNRTPlayerHall, u64(200)); h.Extra == 0 {
		t.Fatal("d009: offline player reported in a Hall")
	}
	if h, body := na.ask(CmdNRTPlayerHall, u64(100)); h.Extra != 0 || le.Uint64(body) != 1 {
		t.Fatalf("d009 self: extra=%d %x", h.Extra, body)
	}
	// Names (d003) of known characters, from the data store.
	req := le.AppendUint64(le.AppendUint16(nil, 2), 200)
	if _, body := na.ask(CmdNRTNames, le.AppendUint64(req, 999)); le.Uint16(body) != 1 || le.Uint64(body[2:]) != 200 ||
		string(bytes.TrimRight(body[10:], "\x00")) != "PlayerB" {
		t.Fatalf("names: %x", body)
	}
	_, body := na.ask(CmdNRTFavorites, nil)
	want := le.AppendUint16(nil, 1)
	want = le.AppendUint64(want, 200)
	want = append(want, "PlayerB\x00\x00\x00\x00\x00\x00\x00\x00\x00"...)
	want = append(want, 3, 9) // race, level (byte 96 of the saved record)
	if len(body) != 2+size(game.FavoriteEntry{}) || !bytes.Equal(body, want) {
		t.Fatalf("list: %x, want %x", body, want)
	}
	if u, _ := th.st.Get("000000000000000a"); len(u.Favorites) != 1 || u.Favorites[0] != 200 {
		t.Fatalf("stored: %+v", u.Favorites)
	}
	if h, _ := na.ask(CmdNRTFavoriteDel, u64(200)); h.Extra != 0 {
		t.Fatal("remove failed")
	}
	if _, body := na.ask(CmdNRTFavorites, nil); le.Uint16(body) != 0 {
		t.Fatalf("list after remove: %x", body)
	}
}

// TestGifts checks sending, the "gift arrived" notice, the gift box, the
// pick-up and the histories.
func TestGifts(t *testing.T) {
	th := startAgents(t)
	for _, u := range []struct {
		account game.Account
		id      game.CharacterID
	}{{"000000000000000a", 100}, {"000000000000000b", 200}} {
		th.st.Update(u.account, func(x *store.User) {
			x.Characters["0"] = &store.Character{ID: u.id, Name: "P"}
		})
	}
	le := binary.LittleEndian
	na := th.join(th.nrt, "000000000000000a", 100)
	nb := th.join(th.nrt, "000000000000000b", 200)
	gift := func(to uint64, count byte) []byte {
		b := le.AppendUint64(nil, to)
		b = append(b, 3)
		b = le.AppendUint16(b, 0x1234)
		return append(b, count)
	}
	// Refused: to oneself, to an unknown character, nothing.
	for _, g := range [][]byte{gift(100, 1), gift(999, 1), gift(200, 0)} {
		if h, _ := na.ask(CmdNRTGiftSend, g); h.Extra == 0 {
			t.Fatalf("gift %x accepted", g)
		}
	}
	if h, _ := na.ask(CmdNRTGiftSend, gift(200, 2)); h.Extra != 0 {
		t.Fatal("gift refused")
	}
	// B is told at once.
	if _, body := nb.readCmd(CmdNRTNotice); le.Uint64(body[8:]) != noticeGift {
		t.Fatalf("notice: %x", body)
	}
	if _, body := nb.ask(CmdNRTGiftStatus, nil); !bytes.Equal(body, []byte{1, 0}) {
		t.Fatalf("status: %x", body)
	}
	_, body := nb.ask(CmdNRTGiftBox, nil)
	if len(body) != 2+size(game.GiftEntry{})+2+8 || le.Uint16(body) != 1 {
		t.Fatalf("box: %x", body)
	}
	item := body[2 : 2+size(game.GiftEntry{})]
	id := le.Uint64(item[16:])
	if le.Uint64(item[24:]) != 100 || item[32] != 3 || le.Uint16(item[33:]) != 0x1234 || item[35] != 2 {
		t.Fatalf("item: %x", item)
	}
	if age := time.Now().UnixMilli() - int64(le.Uint64(item[8:])); age < 0 || age > 5000 {
		t.Fatalf("sent time: %d ms ago", age)
	}
	// A cannot take B's gift; B can, once.
	if h, _ := na.ask(CmdNRTGiftTake, u64(id)); h.Extra == 0 {
		t.Fatal("gift taken by the sender")
	}
	if h, body := nb.ask(CmdNRTGiftTake, u64(id)); h.Extra != 0 || !bytes.Equal(body, item) {
		t.Fatalf("take: extra=%d %x", h.Extra, body)
	}
	if h, _ := nb.ask(CmdNRTGiftTake, u64(id)); h.Extra == 0 {
		t.Fatal("gift taken twice")
	}
	if _, body := nb.ask(CmdNRTGiftStatus, nil); body[0] != 0 {
		t.Fatalf("status after pick-up: %x", body)
	}
	// Histories: A sent to 200, B received from 100.
	if _, body := na.ask(CmdNRTGiftsSent, nil); le.Uint16(body) != 1 || le.Uint64(body[2:]) != 200 {
		t.Fatalf("sent history: %x", body)
	}
	if _, body := nb.ask(CmdNRTGiftsRecv, nil); le.Uint16(body) != 1 || le.Uint64(body[2:]) != 100 {
		t.Fatalf("received history: %x", body)
	}

	// A system gift (admin page): B is told, finds it in the second list
	// (sender 0) and takes it with either command.
	sid, to := th.st.SendSystemGift("000000000000000b", game.Item{Type: 4, ID: 0x55}, 1, time.Now())
	th.servers.NotifyGift(to)
	if _, body := nb.readCmd(CmdNRTNotice); le.Uint64(body[8:]) != noticeGift {
		t.Fatalf("system gift notice: %x", body)
	}
	if _, body := nb.ask(CmdNRTGiftStatus, nil); !bytes.Equal(body, []byte{0, 1}) {
		t.Fatalf("status with a system gift: %x", body)
	}
	_, body = nb.ask(CmdNRTGiftBox, nil)
	if len(body) != 2+2+size(game.GiftEntry{})+8 || le.Uint16(body) != 0 || le.Uint16(body[2:]) != 1 ||
		le.Uint64(body[4+16:]) != sid || le.Uint64(body[4+24:]) != 0 {
		t.Fatalf("box with a system gift: %x", body)
	}
	if h, _ := na.ask(CmdNRTGiftTakeSys, u64(sid)); h.Extra == 0 {
		t.Fatal("system gift taken by another account")
	}
	if h, body := nb.ask(CmdNRTGiftTakeSys, u64(sid)); h.Extra != 0 || le.Uint16(body[33:]) != 0x55 {
		t.Fatalf("take system gift: extra=%d %x", h.Extra, body)
	}

	// Hall state for the admin page.
	hs := th.servers.Halls()[1]
	if hs == nil || len(hs.Players) != 2 || hs.Parties != 0 || hs.Rooms != 0 {
		t.Fatalf("hall state: %+v", hs)
	}

	// The notice reaches the account whichever character it plays: a gift
	// to B's other character (201) is announced to B, connected as 200.
	th.st.Update("000000000000000b", func(x *store.User) {
		x.Characters["1"] = &store.Character{ID: 201, Name: "Q"}
	})
	if h, _ := na.ask(CmdNRTGiftSend, gift(201, 1)); h.Extra != 0 {
		t.Fatal("gift to another character refused")
	}
	if _, body := nb.readCmd(CmdNRTNotice); le.Uint64(body[8:]) != noticeGift {
		t.Fatalf("notice for another character: %x", body)
	}
}

// TestPatrolFromHall checks that the published character and the "remain
// for training" choice reach the store.
func TestPatrolFromHall(t *testing.T) {
	th := startAgents(t)
	th.st.Update("000000000000000a", func(x *store.User) {
		x.Characters["0"] = &store.Character{ID: 100}
	})
	g := th.join(th.nrt, "000000000000000a", 100)
	record := bytes.Repeat([]byte{5}, game.RecordSize)
	g.ask(CmdNRTCharInfo, append(binary.LittleEndian.AppendUint16(nil, 0), record...))
	if _, ch, _ := th.st.Lookup(100); !bytes.Equal(ch.Data, record) || ch.NoPatrol {
		t.Fatalf("stored: %+v", ch)
	}
	g.ask(CmdNRTLogout, []byte{0})
	if _, ch, _ := th.st.Lookup(100); !ch.NoPatrol {
		t.Fatal("patrol choice not stored")
	}
}

// TestParty checks creating, joining, describing and leaving a party, and
// that unknown commands get a failure instead of no answer.
func TestParty(t *testing.T) {
	th := startAgents(t)
	le := binary.LittleEndian
	login := func(account game.Account, id game.CharacterID, name string) *fakeGame {
		g := th.join(th.nrt, account, id)
		var rec game.Record
		copy(rec.Basic.Name[:], name)
		rec.Basic.Race, rec.Spec.Rank, rec.Spec.Level = 2, 4, 83
		g.ask(CmdNRTCharInfo, append(le.AppendUint16(nil, 0), rec.Bytes()...))
		return g
	}
	a, b := login("000000000000000a", 100, "Leader"), login("000000000000000b", 200, "Member")
	o := login("000000000000000c", 300, "Other")
	// info checks a 0xe007 body: policy 1, option 0, hide 0, then the members.
	info := func(body []byte, members ...uint64) {
		t.Helper()
		if len(body) != 3+2+24*len(members) || body[0] != 1 || body[1] != 0 || body[2] != 0 ||
			int(le.Uint16(body[3:])) != len(members) {
			t.Fatalf("info: %x", body)
		}
		accounts := map[uint64]string{100: "000000000000000a", 200: "000000000000000b"}
		for i, m := range members {
			if e := body[5+24*i:]; le.Uint64(e) != m || string(e[8:24]) != accounts[m] {
				t.Fatalf("info member %d: %x", i, body)
			}
		}
	}
	if h, _ := a.ask(CmdNRTPartySettings, []byte{2, 1, 0, 0}); h.Extra != 0 {
		t.Fatal("party settings refused")
	}
	if h, _ := a.ask(CmdNRTPartyOpen, nil); h.Extra != 0 {
		t.Fatal("party open refused")
	}
	// B finds A's party (any purpose, any policy), A does not see its own.
	if _, body := b.ask(CmdNRTSearchParties, []byte{0xff, 0xff, 0xff}); le.Uint16(body) != 1 ||
		len(body) != 2+size(partyEntry{}) || le.Uint64(body[2:]) != 100 || !bytes.HasPrefix(body[10:], []byte("Leader")) ||
		string(body[26:28]) != "eu" || string(body[30:46]) != "000000000000000a" || body[49] != 2 || body[50] != 1 {
		t.Fatalf("search: %x", body)
	}
	if _, body := b.ask(CmdNRTSearchParties, []byte{3, 0xff, 0xff}); le.Uint16(body) != 0 {
		t.Fatalf("search with another purpose: %x", body)
	}
	if _, body := a.ask(CmdNRTSearchParties, []byte{0xff, 0xff, 0xff}); le.Uint16(body) != 0 {
		t.Fatalf("own party listed: %x", body)
	}
	// Players of the Hall, without the one searching.
	_, body := o.ask(CmdNRTSearchPlayers, []byte{0xff, 0xff, 0xff, 0xff})
	if le.Uint16(body) != 2 || len(body) != 2+2*size(playerEntry{}) {
		t.Fatalf("player search: %x", body)
	}
	for i := 0; i < 2; i++ {
		e := body[2+size(playerEntry{})*i:]
		if id := le.Uint64(e); (id != 100 && id != 200) || string(e[24:26]) != "eu" ||
			e[28] != 0 || e[29] != 2 || e[30] != 4 || le.Uint32(e[31:]) != 83 || len(e) < size(playerEntry{}) {
			t.Fatalf("player entry: %x", e)
		}
	}
	// A cannot add B, who did not ask: nobody joins a party unwillingly.
	if h, body := a.ask(CmdNRTPartyAdd, u64(200)); h.Extra == 0 || le.Uint64(body) != 200 {
		t.Fatalf("a player who did not ask added: extra=%d %x", h.Extra, body)
	}
	if h, _ := b.ask(CmdNRTPartyInfo, nil); h.Extra == 0 {
		t.Fatal("B is in a party without having asked")
	}
	// B asks A to join ("PTH", private); A accepts with 0xe001 B: both get
	// the member list.
	askToJoin(b, a)
	if h, body := a.ask(CmdNRTPartyAdd, u64(200)); h.Extra != 0 || le.Uint64(body) != 200 {
		t.Fatalf("add: extra=%d %x", h.Extra, body)
	}
	_, body = a.readCmd(CmdNRTPartyInfo)
	info(body[8:], 100, 200)
	// B's game is put in the party first (0xe002 success).
	if h, body := b.readCmd(CmdNRTPartyOpen); h.Extra != 0 || len(body) != 8 || le.Uint64(body) != 200 {
		t.Fatalf("join state: extra=%d %x", h.Extra, body)
	}
	_, body = b.readCmd(CmdNRTPartyInfo)
	info(body[8:], 100, 200)
	// Full (purpose 2): no longer listed.
	if _, body := o.ask(CmdNRTSearchParties, []byte{0xff, 0xff, 0xff}); le.Uint16(body) != 0 {
		t.Fatalf("full party listed: %x", body)
	}
	if h, body := a.ask(CmdNRTPartyAdd, u64(999)); h.Extra == 0 || le.Uint64(body) != 999 {
		t.Fatalf("added a player who is not there: extra=%d %x", h.Extra, body)
	}
	if h, _ := b.ask(CmdNRTPartyAdd, u64(300)); h.Extra == 0 {
		t.Fatal("a member added a player")
	}
	_, body = b.ask(CmdNRTPartyInfo, nil)
	info(body, 100, 200)
	// The party channel (type 2, to 0) reaches the members only.
	msg := chat(a.id, 0, "PTJ:0,x,x,0")
	le.PutUint16(msg[8:], msgParty)
	a.send(CmdNRTMessage, msg)
	if _, body := b.readCmd(CmdNRTMessage); !bytes.HasSuffix(body, []byte("PTJ:0,x,x,0")) {
		t.Fatalf("party message: %x", body)
	}
	// o is not in the party: the next message it gets is the Hall one.
	b.send(CmdNRTMessage, chat(b.id, 0, "hall"))
	if _, body := o.readCmd(CmdNRTMessage); !bytes.HasSuffix(body, []byte("hall")) {
		t.Fatalf("party message outside the party: %x", body)
	}
	// B leaves: A gets the new list.
	b.ask(CmdNRTPartyLeave, nil)
	_, body = a.readCmd(CmdNRTPartyInfo)
	info(body[8:], 100)
	// B joins again, then A leaves: B gets a list without the leader.
	askToJoin(b, a)
	a.ask(CmdNRTPartyAdd, u64(200))
	b.readCmd(CmdNRTPartyInfo)
	a.send(CmdNRTPartyLeave, u64(uint64(a.id)))
	_, body = b.readCmd(CmdNRTPartyInfo)
	info(body[8:], 200)
	if h, _ := b.ask(CmdNRTPartyInfo, nil); h.Extra == 0 {
		t.Fatal("party still there after the leader left")
	}
	// Starting a quest of the party: a success without body.
	if h, body := a.ask(0xe109, nil); h.Extra != 0 || len(body) != 0 {
		t.Fatalf("quest start: extra=%d %x", h.Extra, body)
	}
	// Unknown commands: a failure, with a count for the battle rooms.
	if h, body := a.ask(0xe1f0, nil); h.Extra == 0 || len(body) != 2 {
		t.Fatalf("room: extra=%d %x", h.Extra, body)
	}
	if h, body := a.ask(0xc123, nil); h.Extra == 0 || len(body) != 0 {
		t.Fatalf("unknown: extra=%d %x", h.Extra, body)
	}
}

// TestRooms checks the online battle rooms: two parties of the same size and
// kind share a room, the host's Steam lobby reaches the other team, leaving
// and disconnecting update the room.
// TestPartyQuest plays the way to a parallel quest of a party as the games
// do in the recorded sessions: the leader invites a player, both get ready,
// the leader starts, and the positions server takes them off the floor of
// the Hall, which makes each game ask for the room of the quest.
func TestPartyQuest(t *testing.T) {
	th := startAgents(t)
	le := binary.LittleEndian
	// Each game on both servers, walking in the Hall.
	both := func(account game.Account, id game.CharacterID) (nrt, rt *fakeGame) {
		tok := th.enter(account, id, 1)
		nrt, rt = th.dial(th.nrt, id), th.dial(th.rt, id)
		nrt.login(tok)
		rt.login(tok)
		rt.move(0, 0, 0)
		rt.move(int32(id), 0, 0)
		if rt.state != 3 {
			t.Fatalf("state of %d in the Hall: %d", id, rt.state)
		}
		return nrt, rt
	}
	a, ra := both("000000000000000a", 100)
	b, rb := both("000000000000000b", 200)
	// state is what the positions server now says to a game: what it sent
	// earlier (answers not read yet, pushes) is dropped first.
	state := func(g *fakeGame) uint16 {
		g.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		for {
			if _, err := proto.ReadPacket(g.r, g.c, proto.MaxPacket); err != nil {
				break
			}
		}
		g.move(1, 0, 1)
		return g.state
	}
	private := func(from, to *fakeGame, text string) {
		msg := chat(from.id, to.id, text)
		le.PutUint16(msg[8:], 3)
		from.send(CmdNRTMessage, msg)
		to.readCmd(CmdNRTMessage)
	}
	party := func(from, to *fakeGame, text string) {
		msg := chat(from.id, 0, text)
		le.PutUint16(msg[8:], msgParty)
		from.send(CmdNRTMessage, msg)
		to.readCmd(CmdNRTMessage)
	}
	a.ask(CmdNRTPartySettings, []byte{2, 1, 0, 0})
	// The invitation: A's game asks B's for its status, B's answers that it
	// has no party, and A's asks to add it. A gets no answer yet: B is
	// asked, by a notice that names the leader.
	private(a, b, "PST")
	private(b, a, "PSR:0,0")
	a.send(CmdNRTPartyAdd, append(u64(100), u64(200)...))
	if h, body := b.readCmd(CmdNRTNotice); h.Extra != 0 || len(body) != 16 || le.Uint64(body) != 100 || le.Uint64(body[8:]) != 0xe00f {
		t.Fatalf("invitation notice: extra=%d %x", h.Extra, body)
	}
	// B's game shows the party with its question...
	if h, body := b.ask(CmdNRTPartyInfo, nil); h.Extra != 0 || le.Uint16(body[3:]) != 1 || le.Uint64(body[5:]) != 100 {
		t.Fatalf("the party an invited player sees: extra=%d %x", h.Extra, body)
	}
	// ...and B accepts: its game looks for the Hall of the leader, then
	// enters the party. Only now does A get its answer, then both the list.
	if _, body := b.ask(CmdNRTPlayerHall, u64(100)); le.Uint64(body) != 1 {
		t.Fatalf("Hall of the leader: %x", body)
	}
	if h, body := b.ask(CmdNRTPartyOpen, nil); h.Extra != 0 || len(body) != 0 {
		t.Fatalf("accepting the invitation: extra=%d %x", h.Extra, body)
	}
	if h, body := a.readCmd(CmdNRTPartyAdd); h.Extra != 0 || le.Uint64(body) != 100 || le.Uint64(body[8:]) != 200 {
		t.Fatalf("answer to the leader: extra=%d %x", h.Extra, body)
	}
	a.readCmd(CmdNRTPartyInfo)
	if _, body := b.readCmd(CmdNRTPartyInfo); le.Uint16(body[8+3:]) != 2 {
		t.Fatalf("member list after joining: %x", body)
	}
	// The ready checks, then the start: every game sends 0xe109.
	party(a, b, "RDY:0,1")
	party(b, a, "RDY")
	if h, body := a.ask(0xe109, nil); h.Extra != 0 || len(body) != 0 {
		t.Fatalf("quest start: extra=%d %x", h.Extra, body)
	}
	party(a, b, "BGN")
	if h, body := b.ask(0xe109, nil); h.Extra != 0 || len(body) != 0 {
		t.Fatalf("quest start of the member: extra=%d %x", h.Extra, body)
	}
	// The positions server now says 6 to both, and each game asks for its
	// room: the party, the leader first (it hosts), no Steam lobby.
	for _, g := range []*fakeGame{ra, rb} {
		if s := state(g); s != 6 {
			t.Fatalf("state of %d on a quest: %d", g.id, s)
		}
	}
	room := func(body []byte, members ...uint64) {
		t.Helper()
		if len(body) != 1+8+2+24*len(members)+2 || body[0] != 0 || le.Uint64(body[1:]) != 0 ||
			int(le.Uint16(body[9:])) != len(members) || le.Uint16(body[len(body)-2:]) != 0 {
			t.Fatalf("quest room: %x", body)
		}
		for i, m := range members {
			if le.Uint64(body[11+24*i:]) != m {
				t.Fatalf("quest room member %d: %x", i, body)
			}
		}
	}
	for _, g := range []*fakeGame{a, b} {
		h, body := g.ask(CmdNRTRoomInfo, nil)
		if h.Extra != 0 {
			t.Fatalf("quest room of %d refused", g.id)
		}
		room(body, 100, 200)
	}
	// The leader gives its Steam lobby on the party channel; the Hall only
	// relays it.
	party(a, b, "RID:0123456789abcdef")
	// The member gives up: it is back on the floor, the leader is told and
	// stays in the room.
	if h, _ := b.ask(CmdNRTRoomLeave, nil); h.Extra != 0 {
		t.Fatal("leaving the quest room refused")
	}
	_, body := a.readCmd(CmdNRTRoomInfo)
	room(body[8:], 100)
	// Its game is told at once, without asking: until then it repeats that
	// it leaves.
	rb.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for told := false; !told; {
		p, err := proto.ReadPacket(rb.r, rb.c, proto.MaxPacket)
		if err != nil {
			t.Fatalf("the member is not told that it is back in the Hall: %v", err)
		}
		h, _ := proto.ParseHeader(p.Data)
		told = h.Cmd == CmdRTData && h.State == 3
	}
	if s := state(rb); s != 3 {
		t.Fatalf("state of the member back in the Hall: %d", s)
	}
	if s := state(ra); s != 6 {
		t.Fatalf("state of the leader still on the quest: %d", s)
	}
	a.ask(CmdNRTRoomLeave, nil)
	if s := state(ra); s != 3 {
		t.Fatalf("state of the leader back in the Hall: %d", s)
	}
	if h, _ := a.ask(CmdNRTRoomInfo, nil); h.Extra == 0 {
		t.Fatal("a room after the quest was given up")
	}
}

// TestInvitationAnswers checks the other answers to an invitation: the
// player refuses, or the leader gives up before it answers.
func TestInvitationAnswers(t *testing.T) {
	th := startAgents(t)
	le := binary.LittleEndian
	a := th.join(th.nrt, "000000000000000a", 100)
	b := th.join(th.nrt, "000000000000000b", 200)
	c := th.join(th.nrt, "000000000000000c", 300)
	a.ask(CmdNRTPartySettings, []byte{3, 1, 0, 0})
	invite := func(g *fakeGame) {
		t.Helper()
		for _, m := range []struct {
			from, to *fakeGame
			text     string
		}{{a, g, "PST"}, {g, a, "PSR:0,0"}} {
			msg := chat(m.from.id, m.to.id, m.text)
			le.PutUint16(msg[8:], 3)
			m.from.send(CmdNRTMessage, msg)
			m.to.readCmd(CmdNRTMessage)
		}
		a.send(CmdNRTPartyAdd, append(u64(100), u64(uint64(g.id))...))
		if _, body := g.readCmd(CmdNRTNotice); le.Uint64(body) != 100 || le.Uint64(body[8:]) != 0xe00f {
			t.Fatalf("invitation notice: %x", body)
		}
	}
	// B refuses: its game leaves. A's wait ends with a failure.
	invite(b)
	if h, _ := b.ask(CmdNRTPartyLeave, nil); h.Extra != 0 {
		t.Fatal("refusing an invitation")
	}
	if h, body := a.readCmd(CmdNRTPartyAdd); h.Extra == 0 || le.Uint64(body[8:]) != 200 {
		t.Fatalf("answer to the leader after a refusal: extra=%d %x", h.Extra, body)
	}
	if h, _ := b.ask(CmdNRTPartyInfo, nil); h.Extra == 0 {
		t.Fatal("a party after refusing")
	}
	// A gives up its invitation of C: C's late answer fails, and A's party
	// is unchanged.
	invite(c)
	if h, _ := a.ask(0xe00a, u64(300)); h.Extra != 0 {
		t.Fatal("giving up an invitation")
	}
	if h, _ := c.ask(CmdNRTPartyOpen, nil); h.Extra == 0 {
		t.Fatal("joined after the leader gave up")
	}
	if _, body := a.ask(CmdNRTPartyInfo, nil); le.Uint16(body[3:]) != 1 {
		t.Fatalf("the party after two invitations: %x", body)
	}
}

func TestRooms(t *testing.T) {
	th := startAgents(t)
	le := binary.LittleEndian
	a, b := th.join(th.nrt, "000000000000000a", 100), th.join(th.nrt, "000000000000000b", 200)
	cc, d := th.join(th.nrt, "000000000000000c", 300), th.join(th.nrt, "000000000000000d", 400)
	// parse decodes a 0xe102 body: ready, Steam lobby and the two teams.
	parse := func(body []byte) (byte, uint64, [2][]uint64) {
		t.Helper()
		var teams [2][]uint64
		if len(body) < 9 {
			t.Fatalf("room: %x", body)
		}
		ready, steamLobby, rest := body[0], le.Uint64(body[1:]), body[9:]
		for i := range teams {
			if len(rest) < 2 {
				t.Fatalf("room: %x", body)
			}
			n := int(le.Uint16(rest))
			rest = rest[2:]
			if len(rest) < 24*n {
				t.Fatalf("room: %x", body)
			}
			for j := 0; j < n; j++ {
				teams[i] = append(teams[i], le.Uint64(rest[24*j:]))
			}
			rest = rest[24*n:]
		}
		return ready, steamLobby, teams
	}
	same := func(got, want []uint64) bool { return slices.Equal(got, want) }

	if h, _ := a.ask(CmdNRTRoomEnter, []byte{0}); h.Extra == 0 {
		t.Fatal("kind 0 accepted")
	}
	if h, _ := a.ask(CmdNRTRoomEnter, []byte{1}); h.Extra != 0 {
		t.Fatal("enter refused")
	}
	if ready, steamLobby, teams := parse(must(a.ask(CmdNRTRoomInfo, nil))); ready != 0 || steamLobby != 0 ||
		!same(teams[0], []uint64{100}) || len(teams[1]) != 0 {
		t.Fatalf("room of a: %d %x %v", ready, steamLobby, teams)
	}
	// b enters the same kind: same room, other team; a is told.
	if h, _ := b.ask(CmdNRTRoomEnter, []byte{1}); h.Extra != 0 {
		t.Fatal("enter refused")
	}
	_, body := a.readCmd(CmdNRTRoomInfo)
	if _, _, teams := parse(body[8:]); !same(teams[0], []uint64{100}) || !same(teams[1], []uint64{200}) {
		t.Fatalf("push to a: %v", teams)
	}
	if _, _, teams := parse(must(b.ask(CmdNRTRoomInfo, nil))); !same(teams[0], []uint64{100}) || !same(teams[1], []uint64{200}) {
		t.Fatalf("room of b: %v", teams)
	}
	// Only the host (a) gives the Steam lobby of the room: b cannot give
	// one first, nor change it afterwards.
	b.ask(CmdNRTSteamLobby, u64(0xdef))
	if ready, steamLobby, _ := parse(must(a.ask(CmdNRTRoomInfo, nil))); ready != 0 || steamLobby != 0 {
		t.Fatalf("Steam lobby given by a guest: %d %x", ready, steamLobby)
	}
	a.ask(CmdNRTSteamLobby, u64(0xabc))
	_, body = b.readCmd(CmdNRTRoomInfo)
	if ready, steamLobby, _ := parse(body[8:]); ready != 1 || steamLobby != 0xabc {
		t.Fatalf("Steam lobby push: %d %x", ready, steamLobby)
	}
	b.ask(CmdNRTSteamLobby, u64(0xdef))
	if _, steamLobby, _ := parse(must(a.ask(CmdNRTRoomInfo, nil))); steamLobby != 0xabc {
		t.Fatalf("Steam lobby changed by a guest: %x", steamLobby)
	}
	// A party of two (cc leads, d joins) does not meet the solo players.
	cc.ask(CmdNRTPartySettings, []byte{3, 1, 0, 0})
	askToJoin(d, cc)
	cc.ask(CmdNRTPartyAdd, u64(400))
	if h, _ := cc.ask(CmdNRTRoomEnter, []byte{1}); h.Extra != 0 {
		t.Fatal("party enter refused")
	}
	if _, _, teams := parse(must(d.ask(CmdNRTRoomInfo, nil))); !same(teams[0], []uint64{300, 400}) || len(teams[1]) != 0 {
		t.Fatalf("room of the party: %v", teams)
	}
	cc.ask(CmdNRTRoomInfo, nil)
	// Searches answer empty lists; the other commands are acknowledged.
	if _, body := a.ask(CmdNRTRoomList, []byte{1, 0}); len(body) != 2 || le.Uint16(body) != 0 {
		t.Fatalf("e107: %x", body)
	}
	if _, body := a.ask(CmdNRTRoomSearch, []byte{0, 1, 1}); len(body) != 4 {
		t.Fatalf("e10a: %x", body)
	}
	for _, cmd := range []uint16{CmdNRTRoomStart, CmdNRTRoomPlayers, CmdNRTRoomFlag} {
		if h, _ := a.ask(cmd, []byte{0, 0, 0}); h.Extra != 0 {
			t.Fatalf("%#x refused", cmd)
		}
	}
	// b leaves: a stays host with its Steam lobby.
	b.ask(CmdNRTRoomQuit, nil)
	_, body = a.readCmd(CmdNRTRoomInfo)
	if _, steamLobby, teams := parse(body[8:]); steamLobby != 0xabc || !same(teams[0], []uint64{100}) || len(teams[1]) != 0 {
		t.Fatalf("after b left: %x %v", steamLobby, teams)
	}
	// a leaves: no room any more.
	a.ask(CmdNRTRoomLeave, nil)
	if h, body := a.ask(CmdNRTRoomInfo, nil); h.Extra == 0 || len(body) != 4 {
		t.Fatalf("room after leaving: extra=%d %x", h.Extra, body)
	}
	// d disconnects: cc is told.
	d.conn.Close()
	_, body = cc.readCmd(CmdNRTRoomInfo)
	if _, _, teams := parse(body[8:]); !same(teams[0], []uint64{300}) {
		t.Fatalf("after d left: %v", teams)
	}
}

// size is the size of a record as the codec encodes it.
func size(v any) int { return len(wire.Marshal(v)) }
