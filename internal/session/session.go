// Package session keeps the in-memory login sessions shared by the HTTP API
// and the Hall servers. Nothing here is written to disk.
package session

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/limit"
)

// Session is one logged-in game client.
type Session struct {
	Account    game.Account
	UID        uint64
	Character  game.CharacterID // the character played in the Hall
	Region     string
	OAuthToken string
	OAuthSec   string
	HallToken  string      // 32 hex digits, returned by enterlobby and checked by the Hall servers
	HallKey    string      // AES-128 key of the player's Hall connections (32 hex digits), given with the Hall token
	Hall       game.HallID // the Hall given by enterlobby
	EnteredAt  time.Time   // last enterlobby: the Hall token and the place in the Hall date from it
	LastSeen   time.Time

	// introduced are the characters the server presented to the player
	// (see Introduce).
	introduced map[game.CharacterID]struct{}
	// requests limits the requests of the session (see Allow).
	requests limit.Bucket
}

// Limits of a session.
const (
	// maxIntroduced bounds the characters a session remembers it was
	// presented.
	maxIntroduced = 4096
	// requestRate and requestBurst bound the API requests of a session: a
	// game sends a few requests at a time, far below these.
	requestRate  = 20
	requestBurst = 200
)

// Registry indexes sessions.
type Registry struct {
	mu        sync.Mutex
	byOAuth   map[string]*Session
	byAccount map[game.Account]*Session
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{byOAuth: map[string]*Session{}, byAccount: map[game.Account]*Session{}}
}

// RandomHex returns n random bytes as hex.
func RandomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Login creates (or replaces) the session of an account.
func (r *Registry) Login(acc game.Account, uid uint64, region string) *Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &Session{
		Account: acc, UID: uid, Region: region,
		OAuthToken: RandomHex(16), OAuthSec: RandomHex(16), LastSeen: time.Now(),
		requests: limit.Bucket{PerSecond: requestRate, Burst: requestBurst},
	}
	if old, ok := r.byAccount[acc]; ok {
		delete(r.byOAuth, old.OAuthToken)
		s.introduced = old.introduced // the same player: it met the same characters
	}
	r.byOAuth[s.OAuthToken] = s
	r.byAccount[acc] = s
	return s
}

// ByOAuth finds a session from the oauth_token of a request.
func (r *Registry) ByOAuth(tok string) (*Session, bool) {
	if tok == "" {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.byOAuth[tok]
	if ok {
		s.LastSeen = time.Now()
	}
	return s, ok
}

// Allow counts a request of a session and reports whether it is within the
// rate a session may send.
func (r *Registry) Allow(s *Session, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return s.requests.Take(now)
}

// CheckHallToken returns the session playing character id if token is the
// Hall token handed out by enterlobby (constant-time comparison), at since
// or later: a Hall token only opens connections for a short time.
func (r *Registry) CheckHallToken(id game.CharacterID, token string, since time.Time) (*Session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.byAccount {
		if s.Character == id && s.HallToken != "" && !s.EnteredAt.Before(since) &&
			subtle.ConstantTimeCompare([]byte(s.HallToken), []byte(token)) == 1 {
			s.LastSeen = time.Now()
			return s, true
		}
	}
	return nil, false
}

// HallKey returns the key enterlobby gave, at since or later, to the player
// of character id: the key of the Hall connections that character opens.
func (r *Registry) HallKey(id game.CharacterID, since time.Time) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.byAccount {
		if s.Character == id && s.HallToken != "" && s.HallKey != "" && !s.EnteredAt.Before(since) {
			return s.HallKey, true
		}
	}
	return "", false
}

// Introduce records that the server presented characters to the player of
// an account: the players of its Hall, the partners it was given. Only
// those can become its favorites, so that a player cannot ask for the
// account of someone it never met. They are forgotten with the session.
func (r *Registry) Introduce(acc game.Account, ids ...game.CharacterID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byAccount[acc]
	if s == nil {
		return
	}
	if s.introduced == nil {
		s.introduced = map[game.CharacterID]struct{}{}
	}
	for _, id := range ids {
		if _, known := s.introduced[id]; !known && len(s.introduced) >= maxIntroduced {
			for old := range s.introduced { // make room: forget any one
				delete(s.introduced, old)
				break
			}
		}
		s.introduced[id] = struct{}{}
	}
}

// Introduced reports whether the server presented character id to the
// player of an account during its session.
func (r *Registry) Introduced(acc game.Account, id game.CharacterID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byAccount[acc]
	if s == nil {
		return false
	}
	_, ok := s.introduced[id]
	return ok
}

// Update runs fn on a session under the registry lock.
func (r *Registry) Update(s *Session, fn func(*Session)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(s)
}

// Get returns a copy of a session, read under the registry lock.
func (r *Registry) Get(s *Session) Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return *s
}

// Snapshot returns copies of all sessions.
func (r *Registry) Snapshot() []Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Session, 0, len(r.byAccount))
	for _, s := range r.byAccount {
		out = append(out, *s)
	}
	return out
}

// Prune drops the sessions unused for longer than maxAge, except those for
// which keep (called without the registry lock) returns true.
func (r *Registry) Prune(maxAge time.Duration, keep func(Session) bool) int {
	var old []Session
	r.mu.Lock()
	for _, s := range r.byAccount {
		if time.Since(s.LastSeen) > maxAge {
			old = append(old, *s)
		}
	}
	r.mu.Unlock()
	drop := map[game.Account]bool{}
	for _, s := range old {
		if keep == nil || !keep(s) {
			drop[s.Account] = true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for acc, s := range r.byAccount {
		if drop[acc] && time.Since(s.LastSeen) > maxAge {
			delete(r.byOAuth, s.OAuthToken)
			delete(r.byAccount, acc)
			n++
		}
	}
	return n
}
