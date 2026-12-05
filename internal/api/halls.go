package api

import (
	"net"
	"net/http"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
)

// Halls.
//
// The game picks its Hall itself among the Halls getlobbylist lists: at
// random among those it does not consider full, where numUser is below 90 %
// of maxUser. So the server decides by what it lists: only the first Hall
// (in the configuration's order) that still has room, and Halls fill up one
// after the other instead of alternately. maxUser is advertised a little
// above the real capacity, so that the game still accepts the Hall for its
// last places.
//
// enterlobby then reserves a place and gives the address of the Hall
// servers. The Hall asked for is entered while it has room (for instance to
// join a friend); otherwise the player goes to the Hall being filled.

// HallConfig is one Hall ("area") of the server.
type HallConfig struct {
	ID      game.HallID `json:"aid"`
	MaxUser int         `json:"maxUser"`
}

// reservationTTL is how long a place stays reserved between enterlobby and
// the connection to the Hall servers.
const reservationTTL = 60 * time.Second

// halls decides which Hall a player gets. A Hall's load counts the players
// connected to the Hall servers and the places reserved by enterlobby,
// which the sessions keep.
type halls struct {
	config   []HallConfig // in the order they are filled
	servers  HallServers
	sessions *session.Registry
	now      func() time.Time
}

// load counts the players of Hall id, but for the account except.
func (h *halls) load(id game.HallID, except game.Account) int {
	n := h.servers.PlayersIn(id)
	now := h.now()
	for _, x := range h.sessions.Snapshot() {
		if x.Hall != id || x.Account == except || now.Sub(x.EnteredAt) > reservationTTL {
			continue
		}
		if !h.servers.InHall(x.Character) {
			n++ // reserved, not connected yet
		}
	}
	return n
}

// filling returns the Hall being filled: the first one with room.
func (h *halls) filling() (HallConfig, bool) {
	for _, hc := range h.config {
		if h.load(hc.ID, "") < hc.MaxUser {
			return hc, true
		}
	}
	return HallConfig{}, false
}

// choose returns the Hall a player gets: the one it asks for while it has
// room (or when the player is already in it), else the Hall being filled.
// It reports false when all Halls are full.
func (h *halls) choose(player session.Session, asked game.HallID) (game.HallID, bool) {
	if h.hasRoom(asked, player) {
		return asked, true
	}
	hc, ok := h.filling()
	return hc.ID, ok
}

// hasRoom reports whether Hall id exists and has room for the player.
func (h *halls) hasRoom(id game.HallID, player session.Session) bool {
	for _, hc := range h.config {
		if hc.ID == id {
			if player.Hall == id && h.servers.InHall(player.Character) {
				return true // already counted there
			}
			return h.load(id, player.Account) < hc.MaxUser
		}
	}
	return false
}

// reserve keeps a place in a Hall for the player's character until it
// connects to the Hall servers with the Hall token, its packets encrypted
// with key.
func (h *halls) reserve(player *session.Session, hall game.HallID, token, key string, id game.CharacterID) {
	h.sessions.Update(player, func(x *session.Session) {
		x.HallToken, x.HallKey, x.Hall, x.Character, x.EnteredAt = token, key, hall, id, h.now()
	})
}

// advertisedMax makes the game accept a Hall up to its real capacity despite
// its 90 % tolerance: round(adv × 0.9) must exceed capacity − 1.
func advertisedMax(capacity int) int {
	return capacity + capacity/9 + 1
}

type lobbyList struct {
	Areas []lobbyArea `json:"area"`
}

// lobbyArea is a Hall as getlobbylist lists it.
type lobbyArea struct {
	ID      game.HallID `json:"aid"`
	MaxUser int         `json:"maxUser"` // advertised, see advertisedMax
	NumUser int         `json:"numUser"`
}

// getLobbyList: only the Hall being filled is offered (none when all are
// full).
func (s *Server) getLobbyList(c *ctx) (any, error) {
	areas := []lobbyArea{}
	if hc, ok := s.halls.filling(); ok {
		areas = append(areas, lobbyArea{ID: hc.ID, MaxUser: advertisedMax(hc.MaxUser), NumUser: s.halls.load(hc.ID, "")})
	}
	return lobbyList{areas}, nil
}

// hallEntry is the answer of enterlobby: the Hall token, checked by the
// Hall servers, their address and the key of the player's connections to
// them.
type hallEntry struct {
	Token     string           `json:"token"`
	RTHost    string           `json:"rt_host"`
	RTPort    int              `json:"rt_port"`
	RTKey     string           `json:"rt_key"`
	NRTHost   string           `json:"nrt_host"`
	NRTPort   int              `json:"nrt_port"`
	NRTKey    string           `json:"nrt_key"`
	Character game.CharacterID `json:"cid"`
}

// enterLobby reserves a place in a Hall for the player's character (slot 0
// when none was chosen).
func (s *Server) enterLobby(c *ctx) (any, error) {
	player := s.player(c)
	hall, ok := s.halls.choose(player, c.hall("hall"))
	if !ok {
		return nil, &httpError{http.StatusServiceUnavailable, "all Halls are full"}
	}
	id := player.Character
	if id == 0 {
		id = characterFor(player.UID, 0)
	}
	token, key := session.RandomHex(16), s.cfg.CipherKey
	if key == "" {
		key = session.RandomHex(16) // a key of its own: no other player can read its packets
	}
	s.halls.reserve(c.sess, hall, token, key, id)
	s.debugf("[api] uid=%d enters Hall %d", player.UID, hall)
	host := s.hallHost(c.r)
	return hallEntry{Token: token, RTHost: host, RTPort: s.cfg.RTPort, RTKey: key,
		NRTHost: host, NRTPort: s.cfg.NRTPort, NRTKey: key, Character: id}, nil
}

// hallHost is the address given for the Hall servers: public_host, or by
// default the name the game used for the API (its own server name, which
// xvredirect answers with this server's address for the Hall too).
func (s *Server) hallHost(r *http.Request) string {
	if h := s.cfg.PublicHost; h != "" && h != "auto" {
		return h
	}
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		return h
	}
	return r.Host
}
