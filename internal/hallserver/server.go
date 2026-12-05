// Package hallserver runs the TCP servers of the online Hall: the
// positions server (RT) and the server of everything else (NRT). It reads
// the requests of the games, calls the rules of package hall and sends the
// answers and the notices back as packets.
//
// A connection must say HELLO, which names its character, then log in
// (0x9001) with the Hall token issued by the HTTP API (enterlobby), within
// loginTimeout; anything else before that closes it. The HELLO travels in
// clear; every other packet is encrypted with the key enterlobby gave the
// player of that character. Connections are limited per address and in
// total, those that have not logged in yet share a small part of the places,
// packets are rate-limited and a malformed stream closes the connection.
package hallserver

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/limit"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/wire"
)

// Fixed limits of a Hall server.
const (
	maxConns     = 1024             // connections in total
	loginTimeout = 10 * time.Second // HELLO + log-in deadline
	idleTimeout  = 2 * time.Minute  // read deadline once logged in
	packetRate   = 40               // sustained packets per second
	packetBurst  = 120              // burst of packets

	// Connections that have not logged in yet: maxWaiting in total, and
	// maxWaitingPerAddress for one address. A game logs in at once, so few
	// wait at any time; when the places are taken, the oldest one gives its
	// place to the newcomer, so that silent connections never keep the
	// players out.
	maxWaiting           = 128
	maxWaitingPerAddress = 16

	// tokenLifetime is how long the Hall token and the key given by
	// enterlobby open new connections: a game connects within seconds.
	tokenLifetime = 5 * time.Minute
)

// sendQueue is the number of packets that may wait for a slow client before
// it is disconnected (a slow client never delays the others).
const sendQueue = 256

// cmdLogin is the log-in of both Hall servers; the answer has no body.
const cmdLogin = 0x9001

// loginRequest is a log-in: the character, and the Hall token enterlobby
// gave its player.
type loginRequest struct {
	Character game.CharacterID
	Token     [16]byte
}

// clientHeader is the header of the commands of a game.
type clientHeader struct {
	Seq   uint64
	State uint16
	Cmd   uint16
}

// clientCommand is a command of a game: its header, then its arguments.
type clientCommand struct {
	Header clientHeader
	Body   []byte `wire:"rest"`
}

// serverPacket builds a server packet: u64 ts | u16 state | u16 cmd | u16
// extra | body.
func serverPacket(state, cmd, extra uint16, body []byte) []byte {
	b := proto.Header{Timestamp: uint64(time.Now().UnixMilli()), State: state, Cmd: cmd, Extra: extra}.Append(nil)
	return append(b, body...)
}

// Handler processes the commands of one kind of server.
type Handler interface {
	OnLogin(c *Client)                               // the client just logged in
	OnPacket(c *Client, h clientHeader, body []byte) // a command of a logged-in client
	OnClose(c *Client)
	Name(cmd uint16) string // the name of a command, for the packet trace
}

// server is a TCP Hall server.
type server struct {
	Name string
	// cipher is the key of every connection (Config.Cipher); nil when each
	// player has the key enterlobby gave it.
	cipher   *proto.Cipher
	sessions *session.Registry
	handler  Handler
	maxPerIP int // connections per address (limit.Address)
	trace    io.Writer
	traceMu  sync.Mutex
	debug    bool // see Config.Debug
	// now is the clock of the game rules (time.Now; tests replace it).
	now func() time.Time
	// refused logs what anyone on the network can cause (refused log-ins,
	// floods...), a few lines a minute.
	refused *limit.Lines

	mu      sync.Mutex
	clients map[*Client]struct{}
	perIP   map[string]int
	waiting []*Client // connections that have not logged in yet, oldest first
}

// newServer creates a Hall server; its handler is set before it serves.
// trace (optional) receives a hex dump of every packet.
func newServer(name string, cfg Config, trace io.Writer) *server {
	maxPerIP := cfg.MaxConnsPerIP
	if maxPerIP <= 0 {
		maxPerIP = 16
	}
	return &server{Name: name, cipher: cfg.Cipher, sessions: cfg.Sessions, maxPerIP: maxPerIP, trace: trace,
		debug: cfg.Debug, now: time.Now, refused: limit.NewLines(20, time.Minute),
		clients: map[*Client]struct{}{}, perIP: map[string]int{}}
}

// Serve accepts connections until the listener is closed. An error of
// Accept that is not the end of the listener (no file descriptor left, for
// instance) is passing: the server waits a little and goes on.
func (s *server) Serve(ln net.Listener) error {
	log.Printf("[%s] listening on %s", s.Name, ln.Addr())
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return err
		}
		if err != nil {
			s.refused.Printf("[%s] cannot accept a connection: %v", s.Name, err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		c := s.admit(conn)
		if c == nil {
			conn.Close()
			continue
		}
		go s.handle(c)
	}
}

// admit takes a new connection in and starts sending its packets, or
// refuses it (nil) when its address or the server has too many.
func (s *server) admit(conn net.Conn) *Client {
	c := &Client{srv: s, conn: conn, addr: limit.AddressOf(conn.RemoteAddr().String()),
		out: make(chan []byte, sendQueue), done: make(chan struct{})}
	s.mu.Lock()
	waitingHere := 0
	for _, w := range s.waiting {
		if w.addr == c.addr {
			waitingHere++
		}
	}
	if len(s.clients) >= maxConns || s.perIP[c.addr] >= s.maxPerIP || waitingHere >= maxWaitingPerAddress {
		s.mu.Unlock()
		return nil
	}
	var oldest *Client
	if len(s.waiting) >= maxWaiting {
		oldest, s.waiting = s.waiting[0], s.waiting[1:]
	}
	s.clients[c] = struct{}{}
	s.perIP[c.addr]++
	s.waiting = append(s.waiting, c)
	s.mu.Unlock()
	if oldest != nil {
		oldest.Close()
	}
	go c.writeLoop()
	return c
}

// stopWaiting takes a connection out of those that have not logged in.
func (s *server) stopWaiting(c *Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.Index(s.waiting, c); i >= 0 {
		s.waiting = slices.Delete(s.waiting, i, i+1)
	}
}

func (s *server) debugf(format string, a ...any) {
	if s.debug {
		log.Printf(format, a...)
	}
}

// tracef writes a line to the packet trace (trace_packets). Packets are
// passed as byte slices with %x, so that nothing is formatted without trace.
func (s *server) tracef(format string, a ...any) {
	if s.trace == nil {
		return
	}
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	fmt.Fprintf(s.trace, "%s [%s] ", time.Now().Format("15:04:05.000"), s.Name)
	fmt.Fprintf(s.trace, format, a...)
	fmt.Fprintln(s.trace)
}

// handle serves one connection: the handshake (HELLO, then the log-in
// with the Hall token), then the commands of the logged-in game.
func (s *server) handle(c *Client) {
	defer s.disconnect(c)
	in := &packetReader{c: c, r: bufio.NewReader(c.conn), limit: limit.Bucket{PerSecond: packetRate, Burst: packetBurst}}
	c.conn.SetReadDeadline(time.Now().Add(loginTimeout))
	if !s.handshake(c, in) {
		return
	}
	s.stopWaiting(c)
	s.handler.OnLogin(c)
	for {
		p, ok := in.next()
		if !ok {
			return
		}
		c.conn.SetReadDeadline(time.Now().Add(idleTimeout))
		if p.Hello {
			return
		}
		cmd, ok := s.command(c, p)
		if !ok {
			return
		}
		if cmd.Header.Cmd == cmdLogin {
			s.logIn(c, cmd.Body) // a second log-in: refused
			return
		}
		s.handler.OnPacket(c, cmd.Header, cmd.Body)
	}
}

// disconnect closes a connection and forgets it. A panic while serving it
// only closes it.
func (s *server) disconnect(c *Client) {
	if r := recover(); r != nil {
		log.Printf("[%s] internal error (connection closed): %v\n%s", s.Name, r, debug.Stack())
	}
	c.Close()
	s.stopWaiting(c)
	s.mu.Lock()
	delete(s.clients, c)
	if s.perIP[c.addr]--; s.perIP[c.addr] <= 0 {
		delete(s.perIP, c.addr)
	}
	s.mu.Unlock()
	s.handler.OnClose(c)
}

// handshake runs the HELLO and the log-in of a new connection: anything
// else closes it. The game says HELLO in clear, with its character: the
// server answers the same, and from then on reads the connection with the
// key of that character.
func (s *server) handshake(c *Client, in *packetReader) bool {
	for {
		p, ok := in.next()
		if !ok {
			return false
		}
		if p.Hello {
			if p.HelloID == 0 {
				return false
			}
			c.helloID = game.CharacterID(p.HelloID)
			c.cipher = s.keyOf(c.helloID)
			s.tracef("<- HELLO id=%d", p.HelloID)
			if c.sendRaw(proto.EncodeHello(p.HelloID)) != nil {
				return false
			}
			continue
		}
		cmd, ok := s.command(c, p)
		if !ok || cmd.Header.Cmd != cmdLogin {
			return false
		}
		return s.logIn(c, cmd.Body)
	}
}

// keyOf returns the key of the connections of a character: the key of the
// server, or the one enterlobby gave its player not longer than
// tokenLifetime ago. Without one (nil), nothing the connection sends after
// its HELLO can be read. The HELLO is answered either way, so that it does
// not tell who is entering a Hall.
func (s *server) keyOf(id game.CharacterID) *proto.Cipher {
	if s.cipher != nil {
		return s.cipher
	}
	key, ok := s.sessions.HallKey(id, s.now().Add(-tokenLifetime))
	if !ok {
		return nil
	}
	k, err := proto.NewCipher(key)
	if err != nil {
		return nil
	}
	return k
}

// command reads a command of a game, dumped to the packet trace (before
// the log-in, only the log-in is, without its Hall token).
func (s *server) command(c *Client, p *proto.Packet) (clientCommand, bool) {
	var cmd clientCommand
	if wire.Unmarshal(p.Data, &cmd) != nil {
		return cmd, false
	}
	if h := cmd.Header; c.LoggedIn() || h.Cmd == cmdLogin {
		shown := cmd.Body
		if h.Cmd == cmdLogin {
			shown = shown[:min(len(shown), 8)] // the character only
		}
		s.tracef("<- id=%d seq=%d state=%d cmd=%#04x %s len=%d %x", c.Login().Character, h.Seq, h.State, h.Cmd, s.handler.Name(h.Cmd), len(cmd.Body), shown)
	}
	return cmd, true
}

// logIn checks a log-in (the character of the HELLO and the Hall token
// enterlobby gave it, not longer than tokenLifetime ago) and binds the
// client to its session. A second log-in is refused.
func (s *server) logIn(c *Client, body []byte) bool {
	var req loginRequest
	if wire.Unmarshal(body, &req) != nil {
		return false
	}
	if req.Character == 0 || req.Character != c.helloID || c.LoggedIn() {
		s.refused.Printf("[%s] log-in refused", s.Name)
		return false
	}
	sess, ok := s.sessions.CheckHallToken(req.Character, hex.EncodeToString(req.Token[:]), s.now().Add(-tokenLifetime))
	if !ok {
		s.refused.Printf("[%s] log-in refused", s.Name)
		return false
	}
	info := s.sessions.Get(sess)
	c.login.Store(&Login{Character: req.Character, Hall: info.Hall, Account: info.Account, Region: info.Region})
	c.conn.SetReadDeadline(time.Now().Add(idleTimeout))
	return true
}

// packetReader reads the packets of a connection, at most packetRate a
// second on average (in bursts of up to packetBurst).
type packetReader struct {
	c     *Client
	r     *bufio.Reader
	limit limit.Bucket
}

// next reads a packet; it fails at the end of the stream, on a timeout, a
// malformed stream, a flood, or a packet the key of the connection does
// not open.
func (in *packetReader) next() (*proto.Packet, bool) {
	s := in.c.srv
	sealed, err := proto.ReadSealed(in.r, proto.MaxClientPacket)
	if err != nil {
		return nil, false
	}
	if !in.limit.Take(s.now()) {
		s.refused.Printf("[%s] packet flood, connection closed", s.Name)
		return nil, false
	}
	p, err := proto.Open(sealed, in.c.cipher)
	if err != nil {
		if !in.c.LoggedIn() {
			s.refused.Printf("[%s] connection closed before its log-in: %v", s.Name, err)
		}
		return nil, false
	}
	return p, true
}
