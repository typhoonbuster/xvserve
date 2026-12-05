package hall

import (
	"cmp"
	"slices"
	"sync"

	"xvserver/internal/game"
)

// Positions: the avatars that walk in each Hall. Each game sends its own
// avatar several times a second and sees the avatars of the other players
// of its Hall who entered it, at most 100, the closest ones.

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

// View returns the avatar of w and, once its game entered the Hall, the
// avatars it sees: the closest ones (by id when they all fit).
func (h *Hall) View(w *Walker) (self Avatar, others []Avatar) {
	h.pos.mu.Lock()
	defer h.pos.mu.Unlock()
	self = w.avatar
	self.ID = w.ID
	if !w.entered {
		return self, nil
	}
	for o := range h.pos.halls[w.Hall] {
		if o == w || !o.entered {
			continue
		}
		if a, ok := o.avatar.shown(); ok {
			a.ID = o.ID
			others = append(others, a)
		}
	}
	if len(others) > MaxSeen {
		dist := func(a Avatar) int64 {
			dx := int64(a.X) - int64(self.X)
			dz := int64(a.Z) - int64(self.Z)
			return dx*dx + dz*dz
		}
		slices.SortFunc(others, func(a, b Avatar) int {
			return cmp.Or(cmp.Compare(dist(a), dist(b)), cmp.Compare(a.ID, b.ID))
		})
		others = others[:MaxSeen]
	} else {
		slices.SortFunc(others, func(a, b Avatar) int { return cmp.Compare(a.ID, b.ID) })
	}
	return self, others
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
