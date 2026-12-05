package api

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"xvserver/internal/game"
	"xvserver/internal/limit"
	"xvserver/internal/session"
	"xvserver/internal/steamticket"
)

// Log-in.
//
// The game logs in with its Steam account: authorize sends the account (the
// "username", its Steam id in hex) and a Steam ownership ticket. The answer
// gives the session (the oauth_token the game sends back in every request)
// and the account number (uid). The game then gets the character id of the
// save slot it plays: from get_cid in the solo city, from enterlobby in the
// Hall.

// SteamAppID is the Steam application id of the game.
const SteamAppID = 323470

// accountRe is the form of an account: a Steam id, 16 hex digits.
var accountRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// authorizeRequest is the body of authorize (the game also sends "os" and
// "api_version").
type authorizeRequest struct {
	Region  string       `json:"region"`
	Account game.Account `json:"username"` // the Steam id, hex
	Ticket  string       `json:"ticketBytes"`
}

// checkAccount checks that a log-in may use its account: a Steam id, and,
// when tickets are required, a valid Steam ticket proving that the player
// owns that account and the game (checked offline, with Steam's key).
func (s *Server) checkAccount(req authorizeRequest) error {
	if !accountRe.MatchString(string(req.Account)) {
		return errors.New("invalid username")
	}
	if !s.cfg.RequireSteamTicket {
		return nil
	}
	t, err := steamticket.Verify(req.Ticket, SteamAppID, s.steamKey, s.now())
	if err != nil {
		return fmt.Errorf("Steam ticket rejected: %w", err)
	}
	if game.Account(steamticket.UsernameOf(t.SteamID)) != req.Account {
		return errors.New("Steam ticket does not match the account")
	}
	return nil
}

// regionOf keeps the 4 letters of a region the game uses. The region only
// lives in the session (party and search entries).
func regionOf(region string) string {
	return region[:min(len(region), 4)]
}

// characterFor derives a stable character id from the account number and
// the save slot: the slot in the low byte, bit 40 set.
func characterFor(uid uint64, slot int) game.CharacterID {
	return game.CharacterID(uid<<8 | uint64(uint8(slot)) | 1<<40)
}

// authorizeAnswer comes with the headers oauth_token and oauth_token_secret.
type authorizeAnswer struct {
	UID       uint64 `json:"uid"`
	StorageID uint64 `json:"storageID"` // the game's save number, from update_playrecord
}

// authorize checks the account and opens its session.
func (s *Server) authorize(c *ctx) (any, error) {
	if !s.limiter.Allow(limit.Address(c.ip)) {
		return nil, &httpError{http.StatusTooManyRequests, "too many log-in attempts"}
	}
	var req authorizeRequest
	if err := c.decode(&req); err != nil {
		return nil, fmt.Errorf("bad authorize body")
	}
	if err := s.checkAccount(req); err != nil {
		return nil, &httpError{http.StatusUnauthorized, err.Error()}
	}
	uid, storageID := s.store.LogIn(req.Account)
	sess := s.sessions.Login(req.Account, uid, regionOf(req.Region))
	// The game matches header names case-sensitively: bypass Go's
	// canonicalisation by writing the map directly.
	c.w.Header()["oauth_token"] = []string{sess.OAuthToken}
	c.w.Header()["oauth_token_secret"] = []string{sess.OAuthSec}
	c.sess = sess
	s.debugf("[api] log-in uid=%d", uid)
	return authorizeAnswer{UID: uid, StorageID: storageID}, nil
}

type cidAnswer struct {
	Character game.CharacterID `json:"cid"`
}

// getCID: get_cid/<slot>, the character id of a save slot, which becomes
// the session's character.
func (s *Server) getCID(c *ctx) (any, error) {
	id := characterFor(s.player(c).UID, c.number("slot"))
	s.sessions.Update(c.sess, func(x *session.Session) { x.Character = id })
	return cidAnswer{id}, nil
}
