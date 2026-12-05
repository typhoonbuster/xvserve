package api

import (
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
)

// TestHallRules: the Hall being filled and the Hall a player gets, with the
// reservations of enterlobby.
func TestHallRules(t *testing.T) {
	now := goldenTime
	reg := session.NewRegistry()
	presence := &fakeHall{counts: map[game.HallID]int{}, in: map[game.CharacterID]bool{}}
	h := &halls{config: []HallConfig{{ID: 1, MaxUser: 2}, {ID: 2, MaxUser: 2}}, servers: presence, sessions: reg,
		now: func() time.Time { return now }}
	a := reg.Login("000000000000000a", 1, "eu")
	b := reg.Login("000000000000000b", 2, "eu")
	c := reg.Login("000000000000000c", 3, "eu")
	hall := func(id game.HallID, ok bool) game.HallID {
		if !ok {
			return 0
		}
		return id
	}

	if hc, ok := h.filling(); hall(hc.ID, ok) != 1 {
		t.Fatalf("empty server: Hall %d", hall(hc.ID, ok))
	}
	if got := hall(h.choose(reg.Get(a), 2)); got != 2 {
		t.Fatalf("Hall asked for, with room: %d", got)
	}
	if got := hall(h.choose(reg.Get(a), 9)); got != 1 {
		t.Fatalf("unknown Hall: %d, want the Hall being filled", got)
	}

	// Reserved places count until the player connects.
	h.reserve(a, 1, "token-a", "", 11)
	h.reserve(b, 1, "token-b", "", 12)
	if n := h.load(1, ""); n != 2 {
		t.Fatalf("two reservations: load %d", n)
	}
	if n := h.load(1, "000000000000000a"); n != 1 {
		t.Fatalf("load without the player's own reservation: %d", n)
	}
	if got := hall(h.choose(reg.Get(c), 1)); got != 2 {
		t.Fatalf("Hall 1 full: %d", got)
	}
	presence.in[11], presence.counts[1] = true, 1
	if n := h.load(1, ""); n != 2 {
		t.Fatalf("a connected player counts once: load %d", n)
	}
	if got := hall(h.choose(reg.Get(a), 1)); got != 1 {
		t.Fatalf("a player already in the full Hall: %d", got)
	}

	// A reservation expires.
	now = now.Add(reservationTTL + time.Second)
	if n := h.load(1, ""); n != 1 {
		t.Fatalf("after the reservations: load %d", n)
	}

	// All Halls full.
	presence.counts[1], presence.counts[2] = 2, 2
	if _, ok := h.choose(reg.Get(c), 1); ok {
		t.Fatal("a Hall given when all are full")
	}
}
