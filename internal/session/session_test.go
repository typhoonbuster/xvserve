package session

import (
	"testing"
	"time"

	"xvserver/internal/game"
)

func TestHallToken(t *testing.T) {
	r := NewRegistry()
	a := r.Login("0000000000000001", 1, "eu")
	entered := time.Now()
	since := entered.Add(-time.Minute)
	r.Update(a, func(x *Session) {
		x.Character, x.HallToken, x.HallKey, x.EnteredAt = 10, "00112233445566778899aabbccddeeff", "ffeeddccbbaa99887766554433221100", entered
	})
	if _, ok := r.CheckHallToken(10, "00112233445566778899aabbccddeeff", since); !ok {
		t.Fatal("valid token refused")
	}
	// A Hall token and its key only open connections for a while.
	if _, ok := r.CheckHallToken(10, "00112233445566778899aabbccddeeff", entered.Add(time.Second)); ok {
		t.Fatal("old token accepted")
	}
	if k, ok := r.HallKey(10, since); !ok || k != "ffeeddccbbaa99887766554433221100" {
		t.Fatalf("Hall key: %q %v", k, ok)
	}
	if k, ok := r.HallKey(10, entered.Add(time.Second)); ok {
		t.Fatalf("old Hall key: %q", k)
	}
	if k, ok := r.HallKey(11, since); ok {
		t.Fatalf("Hall key of a character that did not enter: %q", k)
	}
	for _, c := range []struct {
		id  game.CharacterID
		tok string
	}{{10, "00112233445566778899aabbccddeefe"}, {11, "00112233445566778899aabbccddeeff"}, {10, ""}} {
		if _, ok := r.CheckHallToken(c.id, c.tok, since); ok {
			t.Fatalf("accepted %+v", c)
		}
	}
	// A new log-in replaces the old session and its OAuth token.
	b := r.Login("0000000000000001", 1, "eu")
	if _, ok := r.ByOAuth(a.OAuthToken); ok {
		t.Fatal("old OAuth token still valid")
	}
	if _, ok := r.ByOAuth(b.OAuthToken); !ok {
		t.Fatal("new OAuth token refused")
	}
}

func TestPrune(t *testing.T) {
	r := NewRegistry()
	a := r.Login("0000000000000001", 1, "eu")
	b := r.Login("0000000000000002", 2, "eu")
	old := time.Now().Add(-48 * time.Hour)
	r.Update(a, func(x *Session) { x.LastSeen, x.Character = old, 1 })
	r.Update(b, func(x *Session) { x.LastSeen, x.Character = old, 2 })
	n := r.Prune(24*time.Hour, func(x Session) bool { return x.Character == 2 }) // b is in the Hall
	if n != 1 {
		t.Fatalf("pruned %d", n)
	}
	if _, ok := r.ByOAuth(a.OAuthToken); ok {
		t.Fatal("a kept")
	}
	if _, ok := r.ByOAuth(b.OAuthToken); !ok {
		t.Fatal("b pruned")
	}
}

// TestIntroductions checks what a session remembers of the characters the
// server presented to its player.
func TestIntroductions(t *testing.T) {
	r := NewRegistry()
	r.Introduce("0000000000000009", 5) // no session: nothing kept
	r.Login("0000000000000001", 1, "eu")
	r.Introduce("0000000000000001", 10, 11)
	if !r.Introduced("0000000000000001", 10) || !r.Introduced("0000000000000001", 11) ||
		r.Introduced("0000000000000001", 12) || r.Introduced("0000000000000009", 5) {
		t.Fatal("introductions")
	}
	// A new log-in of the same player keeps them.
	r.Login("0000000000000001", 1, "eu")
	if !r.Introduced("0000000000000001", 10) {
		t.Fatal("introductions lost by a new log-in")
	}
	// The memory is bounded.
	for i := 0; i < maxIntroduced+50; i++ {
		r.Introduce("0000000000000001", game.CharacterID(1000+i))
	}
	if n := len(r.byAccount["0000000000000001"].introduced); n != maxIntroduced {
		t.Fatalf("%d characters remembered", n)
	}
	if !r.Introduced("0000000000000001", game.CharacterID(1000+maxIntroduced+49)) {
		t.Fatal("the last character introduced is forgotten")
	}
}

// TestRequestRate checks the rate of the requests of a session.
func TestRequestRate(t *testing.T) {
	r := NewRegistry()
	a, b := r.Login("0000000000000001", 1, "eu"), r.Login("0000000000000002", 2, "eu")
	now := time.Now()
	for i := 0; i < requestBurst; i++ {
		if !r.Allow(a, now) {
			t.Fatalf("request %d of a burst refused", i)
		}
	}
	if r.Allow(a, now) {
		t.Fatal("request over the burst allowed")
	}
	if !r.Allow(b, now) {
		t.Fatal("another session limited")
	}
	if !r.Allow(a, now.Add(time.Second)) {
		t.Fatal("no request allowed a second later")
	}
}
