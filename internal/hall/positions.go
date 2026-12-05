package hall

import (
	"cmp"
	"slices"
	"sync"

	"xvserver/internal/game"
)

// Positions: the avatars that walk in each Hall. Each game sends its own
// avatar several times a second and sees the avatars of the other players
// of its Hall who entered it and stand in its area, at most 100, the
// closest ones.
//
// A game keeps the avatars it was given: an answer only has to carry the
// news. What a game does with an answer (0x707e50):
//   - an avatar of the answer is shown, or updated, if it is present, not
//     hidden and in the area of the game's own avatar; else the game
//     removes it at once;
//   - an avatar the answer does not carry stays as it is, and is removed
//     after 20 answers in a row without it;
//   - above 100 avatars in one answer the game keeps the 100 closest;
//   - while its own avatar is hidden, or its party is in a quest room, the
//     game shows nobody and forgets the avatars it had.
//
// So each answer carries the avatars that changed since the game last got
// them (in turn when too many move at once), the avatars that are new to
// it, the ones that just left its area, and a reminder of the others every
// remindAfter answers.

// Avatar is the avatar of a player as its game describes it. The server
// reads its position and its flags, and relays the rest as it is.
type Avatar struct {
	ID      game.CharacterID
	X, Y, Z int32 // the position; the high byte of Y is the area of the Hall
	Pose    uint16
	Gear    uint16   // version of the equipment
	Extra1  [3]uint8 // the game's exParam[0..2]
	Flags   uint8    // exParam[3]: avatarPresent, avatarHidden
	Extra2  [4]uint8 // exParam[4..7]
}

// Flags of an avatar: present, hidden (or loading), busy (in a party).
const (
	avatarPresent = 0x01
	avatarHidden  = 0x04
)

// MaxSeen is the number of avatars a game shows.
const MaxSeen = 100

// A game removes an avatar after forgetAfter answers in a row without it. It
// is told again about an avatar that did not change every remindAfter
// answers: well before.
const (
	forgetAfter = 20
	remindAfter = 12
)

// area returns the area of the Hall the avatar stands in.
func (a Avatar) area() uint8 {
	return uint8(uint32(a.Y) >> 24)
}

// shown returns the avatar as the others see it: a hidden avatar, or one
// without a position yet (x = z = 0), is not shown.
func (a Avatar) shown() (Avatar, bool) {
	if a.Flags&avatarHidden != 0 || (a.X == 0 && a.Z == 0) {
		return a, false
	}
	a.Flags |= avatarPresent
	return a, true
}

// Walker is a player on the positions server (one per connection).
type Walker struct {
	ID   game.CharacterID
	Hall game.HallID
	// Conn is the connection of the player, for the server.
	Conn any

	avatar  Avatar
	entered bool // its game entered the Hall: the others see it

	answers uint32                      // answers given to its game
	sights  map[game.CharacterID]*sight // the avatars its game shows
}

// sight is an avatar the game of a walker shows, as it was last given it.
type sight struct {
	avatar   Avatar
	toldAt   uint32 // the answer that carried it
	remindAt uint32 // the answer that carries it again at the latest
}

// positions are the walkers of each Hall: one per character.
type positions struct {
	mu    sync.Mutex
	halls map[game.HallID]map[*Walker]bool
	byID  map[game.CharacterID]*Walker
}

// Walk adds a player who logged in to the positions server. A character
// walks once: a newer walker replaces the older one, and the server closes
// the connection of replaced. A player thus takes one place in its Hall,
// however many connections it opens.
func (h *Hall) Walk(id game.CharacterID, hall game.HallID, conn any) (w, replaced *Walker) {
	w = &Walker{ID: id, Hall: hall, Conn: conn}
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	if replaced = h.pos.byID[id]; replaced != nil {
		h.pos.remove(replaced)
	}
	if h.pos.halls[hall] == nil {
		h.pos.halls[hall] = map[*Walker]bool{}
	}
	h.pos.halls[hall][w] = true
	h.pos.byID[id] = w
	return w, replaced
}

// remove takes a walker out of its Hall (lock held).
func (ps *positions) remove(w *Walker) {
	if m := ps.halls[w.Hall]; m != nil {
		delete(m, w)
		if len(m) == 0 {
			delete(ps.halls, w.Hall)
		}
	}
	if ps.byID[w.ID] == w {
		delete(ps.byID, w.ID)
	}
}

// StopWalking removes a player whose connection closed.
func (h *Hall) StopWalking(w *Walker) {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	h.pos.remove(w)
}

// Walking counts the players connected to the positions server of Hall id:
// the players of that Hall.
func (h *Hall) Walking(id game.HallID) int {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	return len(h.pos.halls[id])
}

// WalkerOf returns the walker of a character (nil if it is not connected
// to the positions server).
func (h *Hall) WalkerOf(id game.CharacterID) *Walker {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	return h.pos.byID[id]
}

// IsWalking reports whether a character is connected to the positions
// server.
func (h *Hall) IsWalking(id game.CharacterID) bool {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	return h.pos.byID[id] != nil
}

// Move records the avatar of w (nil: unchanged) and whether its game
// entered the Hall. The avatar is w's, whatever id it carries.
func (h *Hall) Move(w *Walker, a *Avatar, entered bool) {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	if a != nil {
		w.avatar = *a
		w.avatar.ID = w.ID
	}
	w.entered = entered
}

// View returns the avatar of w and the news for its game: what the next
// answer carries about the other avatars, by id, at most MaxSeen. Each call
// is one answer to the game. maxMoving limits the avatars that moved to
// that many per answer, the ones whose news are the oldest first, so that
// in a crowd every avatar keeps moving, less often (0 = no limit).
func (h *Hall) View(w *Walker, maxMoving int) (self Avatar, news []Avatar) {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	self = w.avatar
	self.ID = w.ID
	if !w.entered || self.Flags&avatarHidden != 0 {
		w.sights = nil // its game shows nobody
		return self, nil
	}
	if w.sights == nil {
		w.sights = map[game.CharacterID]*sight{}
	}
	w.answers++
	now := w.answers
	inView, left := h.pos.around(w, self)
	tell := func(a Avatar, s *sight) {
		s.avatar, s.toldAt, s.remindAt = a, now, now+remindAfter
		news = append(news, a)
	}
	var moved []Avatar
	for _, a := range inView {
		s := w.sights[a.ID]
		switch {
		case s == nil:
			// New to the game. The avatars it gets together are reminded
			// one after the other: their first reminders are spread.
			s = &sight{}
			w.sights[a.ID] = s
			tell(a, s)
			s.remindAt = now + 1 + uint32(uint64(a.ID)%remindAfter)
		case now >= s.remindAt:
			// A reminder, or a move that waited for its turn that long.
			tell(a, s)
		case s.avatar != a:
			moved = append(moved, a)
		}
	}
	if maxMoving > 0 && len(moved) > maxMoving {
		waited := func(a Avatar) uint32 { return now - w.sights[a.ID].toldAt }
		slices.SortFunc(moved, func(a, b Avatar) int {
			return cmp.Or(cmp.Compare(waited(b), waited(a)), cmp.Compare(a.ID, b.ID))
		})
		moved = moved[:maxMoving]
	}
	for _, a := range moved {
		tell(a, w.sights[a.ID])
	}
	// An avatar that went to another area is given once more, and the game
	// removes it at once; when the answer is full, with the next one.
	for _, a := range left {
		if len(news) == MaxSeen {
			break
		}
		news = append(news, a)
		delete(w.sights, a.ID)
	}
	// The game removes by itself the avatars it is not told about any more:
	// those that are gone, hidden, or too far in a crowd.
	for id, s := range w.sights {
		if now-s.toldAt >= forgetAfter {
			delete(w.sights, id)
		}
	}
	slices.SortFunc(news, func(a, b Avatar) int { return cmp.Compare(a.ID, b.ID) })
	return self, news
}

// around returns the avatars in view of w, whose avatar is self: those of
// its area, the closest ones in a crowd; and left, by id, the avatars its
// game shows that now stand in another area (lock held).
func (ps *positions) around(w *Walker, self Avatar) (inView, left []Avatar) {
	for o := range ps.halls[w.Hall] {
		if o == w || !o.entered {
			continue
		}
		a, ok := o.avatar.shown()
		if !ok {
			continue
		}
		a.ID = o.ID
		switch {
		case a.area() == self.area():
			inView = append(inView, a)
		case w.sights[o.ID] != nil:
			left = append(left, a)
		}
	}
	if len(inView) > MaxSeen {
		dist := func(a Avatar) int64 {
			dx := int64(a.X) - int64(self.X)
			dz := int64(a.Z) - int64(self.Z)
			return dx*dx + dz*dz
		}
		slices.SortFunc(inView, func(a, b Avatar) int {
			return cmp.Or(cmp.Compare(dist(a), dist(b)), cmp.Compare(a.ID, b.ID))
		})
		inView = inView[:MaxSeen]
	}
	slices.SortFunc(left, func(a, b Avatar) int { return cmp.Compare(a.ID, b.ID) })
	return inView, left
}

// LookAway returns the avatar of w when its game is off the floor of the
// Hall (in a quest room): it shows nobody, and forgot the avatars it had.
func (h *Hall) LookAway(w *Walker) Avatar {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	w.sights = nil
	self := w.avatar
	self.ID = w.ID
	return self
}

// Walkers returns the other walkers of the Hall of w whose game entered it.
func (h *Hall) Walkers(w *Walker) []*Walker {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	var ws []*Walker
	for o := range h.pos.halls[w.Hall] {
		if o != w && o.entered {
			ws = append(ws, o)
		}
	}
	return ws
}
