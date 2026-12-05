// Package hall holds the rules of the online Hall of Dragon Ball Xenoverse:
// the players of each Hall and their characters, the chat, the favorites,
// the gifts, the parties, the rooms of battles and quests and the searches
// (what the NRT server serves), and the avatars that walk in each Hall (the
// RT server).
//
// It knows nothing of the network: a method that changes what other players
// see returns the notices to deliver, and the servers (package hallserver)
// turn requests into calls and notices into packets.
package hall

import (
	"slices"
	"sync"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/store"
)

// Hall is the online Hall: every Hall of the server and their players.
type Hall struct {
	// Now is the clock of the rules (time.Now; tests replace it).
	Now func() time.Time

	store *store.Store
	known Introductions
	chars characters
	pos   positions

	mu      sync.Mutex // what follows
	players map[*Player]bool
	byID    map[game.CharacterID]*Player // the newest player of each character
	halls   map[game.HallID]map[*Player]bool
	parties map[game.CharacterID]*party // by leader
	rooms   []*room                     // oldest first
	inRoom  map[game.CharacterID]*room  // the room of each player in one
}

// Introductions remembers the characters the server presented to the player
// of an account: only those can become its favorites, so that a player
// cannot ask for the account of someone it never met. The sessions keep
// them, in memory (session.Registry).
type Introductions interface {
	Introduce(acc game.Account, ids ...game.CharacterID)
	Introduced(acc game.Account, id game.CharacterID) bool
}

// New creates the Hall; the store keeps the saved characters, the
// favorites, the gifts and the auto patrol, and known who met whom.
func New(st *store.Store, known Introductions) *Hall {
	return &Hall{Now: time.Now, store: st, known: known,
		chars: characters{records: map[game.CharacterID]*record{}},
		pos: positions{halls: map[game.HallID]map[*Walker]bool{},
			byID: map[game.CharacterID]*Walker{}},
		players: map[*Player]bool{}, byID: map[game.CharacterID]*Player{},
		halls: map[game.HallID]map[*Player]bool{}, parties: map[game.CharacterID]*party{},
		inRoom: map[game.CharacterID]*room{}}
}

// Player is a game logged in to the Hall (one per connection of the NRT
// server).
type Player struct {
	ID      game.CharacterID
	Account game.Account
	Hall    game.HallID
	Region  string // given at log-in ("eu", "us", "jp", "sa")
	// Conn is the connection of the player, for the server that delivers
	// its notices.
	Conn any

	chatTokens float64 // chat rate limit
	chatLast   time.Time

	// asked is the leader of the party the player last asked to join, at
	// askedAt; free is the leader its game last told that it has no party,
	// at freeAt (see AddMember).
	asked, free     game.CharacterID
	askedAt, freeAt time.Time
	// invitedBy is the leader whose invitation the player has not answered
	// yet; refused is the leader whose invitation it last refused, at
	// refusedAt (see AddMember).
	invitedBy, refused game.CharacterID
	refusedAt          time.Time
}

// Notice is a message for a player that the server delivers: one of
// ChatMessage, GiftArrived, PartyMembers, PartyJoined, Invitation,
// InvitationAnswer, Room or FloorChanged.
type Notice struct {
	To  *Player
	Msg any
}

// notify addresses a message to the players of ids who are connected.
func (h *Hall) notify(ids []game.CharacterID, msg any) []Notice {
	var ns []Notice
	for _, id := range ids {
		if p := h.byID[id]; p != nil {
			ns = append(ns, Notice{p, msg})
		}
	}
	return ns
}

// Join adds a player who logged in. A newer player of a character replaces
// the older one: the server closes the connection of replaced. A game that
// logs in is on the floor of the Hall: if its character was in a quest
// room, it is back from it, with its party if it leads it. The players of
// a Hall see each other: they are introduced.
func (h *Hall) Join(p *Player) (replaced *Player, ns []Notice) {
	p.chatTokens, p.chatLast = chatBurst, h.Now()
	h.mu.Lock()
	if old := h.byID[p.ID]; old != nil && old != p {
		replaced = old
	}
	if r := h.inRoom[p.ID]; r != nil && r.kind == questRoom {
		ns = h.removeFromRoom(p.ID, true)
	}
	h.players[p] = true
	h.byID[p.ID] = p
	if h.halls[p.Hall] == nil {
		h.halls[p.Hall] = map[*Player]bool{}
	}
	h.halls[p.Hall][p] = true
	var others []*Player
	for o := range h.halls[p.Hall] {
		if o.Account != p.Account {
			others = append(others, o)
		}
	}
	h.mu.Unlock()
	ids := make([]game.CharacterID, 0, len(others))
	for _, o := range others {
		ids = append(ids, o.ID)
		h.known.Introduce(o.Account, p.ID)
	}
	h.known.Introduce(p.Account, ids...)
	return replaced, ns
}

// Leave removes a player whose connection closed; unless it was replaced,
// it leaves its party and battle room.
func (h *Hall) Leave(p *Player) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.players[p] {
		return nil
	}
	delete(h.players, p)
	var ns []Notice
	if h.byID[p.ID] == p {
		delete(h.byID, p.ID)
		ns = append(h.refuseInvitation(p), h.removeMember(p.ID)...)
		ns = append(ns, h.removeFromRoom(p.ID, false)...)
	}
	if m := h.halls[p.Hall]; m != nil {
		delete(m, p)
		if len(m) == 0 {
			delete(h.halls, p.Hall)
		}
	}
	return ns
}

// HallOf returns the Hall of a connected character. Before showing a player
// the game asks it for its status ("PST" chat message) and waits for the
// answer: a player who is not connected must be reported as such.
func (h *Hall) HallOf(id game.CharacterID) (game.HallID, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.byID[id]; p != nil {
		return p.Hall, true
	}
	return 0, false
}

// AccountOf returns the account of a character, for a player of the same
// Hall, a favorite or a player p exchanged gifts with. Every per-player
// feature of the game needs it (player information, favorites, parties,
// gifts); without it the game takes the player as unknown, and a favorite
// left unknown blocks the entry into the Hall.
func (h *Hall) AccountOf(p *Player, id game.CharacterID) (game.Account, bool) {
	h.mu.Lock()
	t := h.byID[id]
	h.mu.Unlock()
	var acc game.Account
	if t != nil && t.Hall == p.Hall {
		acc = t.Account
	} else {
		acc, _ = h.store.Contact(p.Account, id)
	}
	return acc, acc.Valid()
}

// HallState is the state of a Hall for the admin page.
type HallState struct {
	Players []game.CharacterID
	Parties int
	Rooms   int // battle and quest rooms
}

// Halls returns the state of the Halls with players, by Hall id.
func (h *Hall) Halls() map[game.HallID]*HallState {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[game.HallID]*HallState{}
	get := func(id game.HallID) *HallState {
		if out[id] == nil {
			out[id] = &HallState{}
		}
		return out[id]
	}
	for id, m := range h.halls {
		for p := range m {
			if h.byID[p.ID] == p {
				get(id).Players = append(get(id).Players, p.ID)
			}
		}
	}
	for _, pt := range h.parties {
		get(pt.hall).Parties++
	}
	for _, r := range h.rooms {
		get(r.hall).Rooms++
	}
	for _, hs := range out {
		slices.Sort(hs.Players)
	}
	return out
}
