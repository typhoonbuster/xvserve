package hallserver

import (
	"io"
	"net"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/proto"
	"xvserver/internal/session"
)

// Config of the Hall servers.
type Config struct {
	// Cipher, when set, is the one key of every connection (cipher_key of
	// the configuration, to read captures when debugging). By default each
	// player has its own key, given by enterlobby with its Hall token and
	// kept by its session: a player cannot read the packets of another.
	Cipher *proto.Cipher
	// Sessions are the log-ins of the API: a game connects with the Hall
	// token enterlobby gave it.
	Sessions *session.Registry
	// MaxConnsPerIP bounds the connections of one address on each server
	// (default 16): players behind the same NAT share an address.
	MaxConnsPerIP int
	// PushInterval > 0 sends the new position of a player to the others of
	// its Hall as soon as it moves (at most once per PushInterval each)
	// instead of waiting for their own next update. Remote avatars then lag
	// up to one send interval of the game (200 ms) less.
	PushInterval time.Duration
	// MaxMoving is the number of avatars that moved an answer of the
	// positions server carries at most; above it they take turns, the ones
	// whose news are the oldest first (0 = no limit).
	MaxMoving int
	// Debug logs a line for each player entering the Hall; off, the
	// servers keep no record of who plays when.
	Debug bool
	// RTTrace and NRTTrace, when set, receive a hex dump of every packet
	// (protocol debugging only).
	RTTrace, NRTTrace io.Writer
}

// Servers are the two servers of the online Hall: the positions of the
// avatars (RT) and everything else (NRT).
type Servers struct {
	world   *hall.Hall
	rt, nrt *server
	nrtH    *nrtHandler
}

// New creates the Hall servers of world.
func New(world *hall.Hall, cfg Config) *Servers {
	s := &Servers{world: world, rt: newServer("RT", cfg, cfg.RTTrace), nrt: newServer("NRT", cfg, cfg.NRTTrace)}
	positions := newRTHandler(s.rt, world, cfg)
	s.rt.handler = positions
	s.nrtH = newNRTHandler(s.nrt, world, positions)
	s.nrt.handler = s.nrtH
	return s
}

// Serve accepts the connections of both servers until one of the
// listeners is closed.
func (s *Servers) Serve(rt, nrt net.Listener) error {
	errc := make(chan error, 2)
	go func() { errc <- s.rt.Serve(rt) }()
	go func() { errc <- s.nrt.Serve(nrt) }()
	return <-errc
}

// PlayersIn counts the players connected to Hall id: one for each
// character, however many connections it opened.
func (s *Servers) PlayersIn(id game.HallID) int { return s.world.Walking(id) }

// InHall reports whether a character is connected to the Hall.
func (s *Servers) InHall(id game.CharacterID) bool { return s.world.IsWalking(id) }

// NotifyGift tells the connected games of these accounts that a gift
// arrived.
func (s *Servers) NotifyGift(accounts []game.Account) {
	s.nrtH.deliver(s.world.NotifyGift(accounts))
}

// Halls returns the state of the Halls with players, for the admin page.
func (s *Servers) Halls() map[game.HallID]*hall.HallState { return s.world.Halls() }
