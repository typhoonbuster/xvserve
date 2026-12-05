package hall

import (
	"math/rand/v2"
	"testing"

	"xvserver/internal/game"
)

// shownByGame is what a game shows of the other avatars: it does what the
// game does with the answers of the positions server (0x707e50).
type shownByGame map[game.CharacterID]*remembered

// remembered is an avatar the game shows, and the answers in a row that
// did not carry it.
type remembered struct {
	avatar Avatar
	missed int
}

// answer takes an answer in: the avatar of the game itself, and the news.
func (g shownByGame) answer(self Avatar, news []Avatar) {
	if self.Flags&avatarHidden != 0 {
		clear(g)
		return
	}
	told := map[game.CharacterID]bool{}
	for _, a := range news {
		if a.Flags&avatarHidden == 0 && a.Flags&avatarPresent != 0 && a.area() == self.area() {
			g[a.ID] = &remembered{avatar: a}
			told[a.ID] = true
		} else if r := g[a.ID]; r != nil {
			r.missed = forgetAfter
		}
	}
	for id, r := range g {
		if told[id] {
			continue
		}
		if r.missed++; r.missed >= forgetAfter {
			delete(g, id)
		}
	}
}

// TestPositionsKeepTheGameInformed plays a busy Hall for a long time and
// checks, answer after answer, what the game of one player shows: every
// avatar in view, where it stands once it stopped, and nobody who is not
// there.
func TestPositionsKeepTheGameInformed(t *testing.T) {
	const (
		players   = 60
		maxMoving = 25
		// An avatar that stopped is where it stands within that many
		// answers: the turns of a crowd in which everybody moves.
		settled = players/maxMoving + 2
	)
	rng := rand.New(rand.NewPCG(2015, 2))
	h := newHall(t)
	area := func() int32 { return int32(1+rng.IntN(2)) << 24 }
	somewhere := func() Avatar {
		return Avatar{X: 1 + rng.Int32N(5000), Y: area(), Z: 1 + rng.Int32N(5000), Pose: uint16(rng.IntN(4))}
	}

	me, _ := h.Walk(1, 1, nil)
	self := somewhere()
	shown := shownByGame{}

	walkers := map[game.CharacterID]*Walker{}
	avatars := map[game.CharacterID]Avatar{} // as their games last sent them
	still := map[game.CharacterID]int{}      // answers since the avatar last changed
	away := map[game.CharacterID]int{}       // answers in a row out of view
	set := func(id game.CharacterID, a Avatar) {
		avatars[id], still[id] = a, 0
		h.Move(walkers[id], &a, true)
	}

	for n := 0; n < 5000; n++ {
		// Between two answers: players arrive, move, hide, change area, leave.
		for range rng.IntN(45) {
			id := game.CharacterID(100 + rng.IntN(players))
			a, walking := avatars[id]
			switch r := rng.IntN(100); {
			case !walking:
				walkers[id], _ = h.Walk(id, 1, nil)
				set(id, somewhere())
			case r < 2:
				h.StopWalking(walkers[id])
				delete(walkers, id)
				delete(avatars, id)
			case r < 6:
				a.Flags ^= avatarHidden
				set(id, a)
			case r < 9:
				a.Y = area()
				set(id, a)
			case r < 12:
				// Out of sight, then elsewhere, at once.
				a.Flags ^= avatarHidden
				a.Y = area()
				set(id, a)
			default:
				a.X, a.Z = 1+rng.Int32N(5000), 1+rng.Int32N(5000)
				set(id, a)
			}
		}
		// The player itself walks, hides, changes area, joins a quest.
		switch r := rng.IntN(300); {
		case r < 3:
			self.Flags ^= avatarHidden
		case r < 6:
			self.Y = area()
		case r < 8:
			h.LookAway(me)
			clear(shown)
		default:
			self.X, self.Z = 1+rng.Int32N(5000), 1+rng.Int32N(5000)
		}
		h.Move(me, &self, true)

		got, news := h.View(me, maxMoving)
		if len(news) > MaxSeen {
			t.Fatalf("answer %d carries %d avatars", n, len(news))
		}
		for i := 1; i < len(news); i++ {
			if news[i-1].ID >= news[i].ID {
				t.Fatalf("answer %d: avatars out of order or twice: %d, %d", n, news[i-1].ID, news[i].ID)
			}
		}
		shown.answer(got, news)

		hidden := self.Flags&avatarHidden != 0
		if hidden && len(shown) != 0 {
			t.Fatalf("answer %d: a hidden player shows %d avatars", n, len(shown))
		}
		for id, a := range avatars {
			want, visible := a.shown()
			want.ID = id
			inView := !hidden && visible && a.area() == self.area()
			r := shown[id]
			switch {
			case inView && r == nil:
				t.Fatalf("answer %d: avatar %d is in view and not shown", n, id)
			case inView && still[id] >= settled && r.avatar != want:
				t.Fatalf("answer %d: avatar %d stopped %d answers ago at %+v, shown at %+v", n, id, still[id], want, r.avatar)
			case !hidden && visible && !inView && r != nil:
				t.Fatalf("answer %d: avatar %d is in another area and still shown", n, id)
			}
			still[id]++
			if inView {
				away[id] = 0
			} else if away[id]++; away[id] > forgetAfter && r != nil {
				t.Fatalf("answer %d: avatar %d has been out of view for %d answers and is still shown", n, id, away[id])
			}
		}
		for id := range shown {
			if _, walking := avatars[id]; !walking {
				if away[id]++; away[id] > forgetAfter {
					t.Fatalf("answer %d: avatar %d left %d answers ago and is still shown", n, id, away[id])
				}
			}
		}
	}
}
