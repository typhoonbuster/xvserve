package hallserver

import (
	"encoding/binary"
	"sync"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/wire"
)

// The RT server ("agent" in the game) relays the positions of the avatars
// of a Hall. Each game sends its own avatar (cmd 0, an entry) about five
// times a second and gets back its entry and news of the avatars of the
// other players of its Hall: u16 n | entry[n], at most 100. The game keeps
// the avatars it was given, so an answer only carries those that changed,
// and now and then the others (hall.View).
//
// The "state" of the answers drives the game: 1 after the log-in; the game
// then sends an empty entry, and the server answers 2; the game sends its
// real position, gets 3 and enters the online Hall. 6 takes it off the
// floor of the Hall while its party is in its quest room: the game hides
// its avatar, sends its entry ten times less often and, the first time,
// asks the other server for its room, which is how a leader learns that it
// hosts the quest. 3 again brings it back.
const (
	cmdPosition = 0x0000

	rtStateLogged = 1
	rtStateActive = 3
	rtStateAway   = 6
)

// An entry is an avatar (32 bytes), laid out as hall.Avatar: u64 character
// | i32 x | i32 y | i32 z | u16 pose | u16 equipment version | u8
// exParam[8].
//
// The answers are encoded explicitly rather than with the wire codec: each
// player gets up to 100 entries several times a second, and the codec is
// 25 times slower here (BenchmarkPositionsCodec; TestPositionsCodec checks
// that both give the same bytes). The entry a game sends is decoded with
// the codec.
const entrySize = 32

func appendEntry(b []byte, a *hall.Avatar) []byte {
	le := binary.LittleEndian
	b = le.AppendUint64(b, uint64(a.ID))
	b = le.AppendUint32(b, uint32(a.X))
	b = le.AppendUint32(b, uint32(a.Y))
	b = le.AppendUint32(b, uint32(a.Z))
	b = le.AppendUint16(b, a.Pose)
	b = le.AppendUint16(b, a.Gear)
	b = append(b, a.Extra1[:]...)
	b = append(b, a.Flags)
	return append(b, a.Extra2[:]...)
}

// parseEntry reads the avatar a game sends.
func parseEntry(b []byte) (hall.Avatar, bool) {
	var a hall.Avatar
	return a, wire.Unmarshal(b, &a) == nil
}

// appendPositions encodes the answer of the positions server: the
// receiver's avatar, then u16 n | entry[n], the news of the other avatars.
func appendPositions(b []byte, self hall.Avatar, others []hall.Avatar) []byte {
	b = appendEntry(b, &self)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(others)))
	for i := range others {
		b = appendEntry(b, &others[i])
	}
	return b
}

// rtPeer is a connection of the positions server.
type rtPeer struct {
	w        *hall.Walker
	state    uint16
	lastSent time.Time // the last answer or push
}

// rtHandler implements the positions server.
type rtHandler struct {
	srv          *server
	Hall         *hall.Hall
	pushInterval time.Duration // see Config.PushInterval
	maxMoving    int           // see Config.MaxMoving
	mu           sync.Mutex
	peers        map[*Client]*rtPeer
}

func newRTHandler(s *server, world *hall.Hall, cfg Config) *rtHandler {
	return &rtHandler{srv: s, Hall: world, pushInterval: cfg.PushInterval, maxMoving: cfg.MaxMoving,
		peers: map[*Client]*rtPeer{}}
}

// Name names a command in the packet trace.
func (h *rtHandler) Name(cmd uint16) string {
	if cmd == cmdPosition {
		return "position"
	}
	return ""
}

// OnLogin puts a player who just logged in into its Hall; an older
// connection of the same character is closed.
func (h *rtHandler) OnLogin(c *Client) {
	l := c.Login()
	w, replaced := h.Hall.Walk(l.Character, l.Hall, c)
	if replaced != nil {
		replaced.Conn.(*Client).Close()
	}
	p := &rtPeer{w: w, state: rtStateLogged}
	h.mu.Lock()
	h.peers[c] = p
	h.mu.Unlock()
	h.srv.debugf("[RT] cid=%d entered Hall %d", l.Character, l.Hall)
	c.Send(serverPacket(rtStateLogged, cmdLogin, 0, nil))
}

func (h *rtHandler) OnClose(c *Client) {
	h.mu.Lock()
	p := h.peers[c]
	delete(h.peers, c)
	h.mu.Unlock()
	if p != nil {
		h.Hall.StopWalking(p.w)
	}
}

// OnPacket handles the commands of a logged-in client: its position, which
// also drives the state of its game up to "in the Hall".
func (h *rtHandler) OnPacket(c *Client, hd clientHeader, body []byte) {
	if hd.Cmd != cmdPosition {
		h.srv.tracef("unknown cmd %#04x from %d", hd.Cmd, c.Login().Character)
		return
	}
	h.mu.Lock()
	p := h.peers[c]
	if p == nil {
		h.mu.Unlock()
		return
	}
	if p.state < rtStateActive {
		p.state++
	}
	active := p.state >= rtStateActive
	h.mu.Unlock()
	var moved *hall.Avatar
	if a, ok := parseEntry(body); ok {
		moved = &a
	}
	h.Hall.Move(p.w, moved, active)
	c.Send(h.positions(p))
	if active && h.pushInterval > 0 {
		h.pushOthers(p)
	}
}

// positions builds the answer for p: its avatar and the news of the others.
// A game off the floor of the Hall shows nobody: it gets its avatar alone.
func (h *rtHandler) positions(p *rtPeer) []byte {
	h.mu.Lock()
	p.lastSent = h.srv.now()
	state := p.state
	h.mu.Unlock()
	if state == rtStateActive && h.Hall.OnQuest(p.w.ID) {
		return serverPacket(rtStateAway, cmdPosition, 0, appendPositions(nil, h.Hall.LookAway(p.w), nil))
	}
	self, news := h.Hall.View(p.w, h.maxMoving)
	return serverPacket(state, cmdPosition, 0, appendPositions(nil, self, news))
}

// refresh sends its positions to the game of a character now, with the
// state it is in: it left the floor of the Hall or came back to it.
func (h *rtHandler) refresh(id game.CharacterID) {
	w := h.Hall.WalkerOf(id)
	if w == nil {
		return
	}
	c := w.Conn.(*Client)
	h.mu.Lock()
	p := h.peers[c]
	h.mu.Unlock()
	if p != nil {
		c.Send(h.positions(p))
	}
}

// pushOthers sends their news to the other players of the Hall of p now,
// at most once per pushInterval each.
func (h *rtHandler) pushOthers(p *rtPeer) {
	now := h.srv.now()
	walkers := h.Hall.Walkers(p.w)
	var targets []*rtPeer
	h.mu.Lock()
	for _, w := range walkers {
		if o := h.peers[w.Conn.(*Client)]; o != nil && now.Sub(o.lastSent) >= h.pushInterval {
			targets = append(targets, o)
		}
	}
	h.mu.Unlock()
	for _, o := range targets {
		o.w.Conn.(*Client).Send(h.positions(o))
	}
}
