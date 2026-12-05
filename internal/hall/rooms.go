package hall

import (
	"slices"

	"xvserver/internal/game"
)

// Rooms: where the players of a battle or of a quest gather before it runs
// between their games. The leader of a party (or a player alone) picks a
// parallel quest or one of the three online battle modes at the counter of
// the Hall, checks that its members are ready ("RDY" on the party channel),
// starts and tells its members ("BGN"); every game then asks for its room.
// The first player of the first team hosts: its game creates a Steam lobby,
// and the others join it.
//
// Battle: the Hall puts the team in a room of the same mode against a team
// of the same size. While the room has no Steam lobby the host creates one
// and gives its id to the Hall, and the others ask for the room again every
// 10 s; once the Steam lobby is known every game joins it.
//
// Quest: the party gets a room of its own and leaves the floor of the Hall
// (see OnQuest), which is what tells its games to ask for the room. The
// leader hosts and gives its Steam lobby to its members itself, on the party
// channel ("RID"): the Hall never knows it.

// Kinds of rooms: the quest room of a party, and the battle modes.
const (
	questRoom   = 0
	minRoomKind = 1
	maxRoomKind = 3
)

// FloorChanged tells that a player left the floor of its Hall for a quest
// room, or is back on it: the positions server tells its game at once. A
// game off the floor only talks to that server every two seconds, and one
// that gave up its quest repeats that it leaves until it is told that it is
// back.
type FloorChanged struct{}

// Room is a room as its players see it: the Steam lobby of its host (0
// until it gives it; always 0 for a quest) and the two teams, the host
// first (a quest has one team). It is also the notice that the room
// changed, for the players who asked for it.
type Room struct {
	SteamLobby game.SteamLobby
	Teams      [2][]Member
}

type room struct {
	hall       game.HallID
	kind       uint8
	teams      [2][]game.CharacterID // team 0 first; its first player is the host
	steamLobby game.SteamLobby       // Steam lobby of the host (0: not created yet)
	started    bool
	seen       map[game.CharacterID]bool // players who asked for the room: they get its changes
}

func (r *room) host() game.CharacterID {
	for _, t := range r.teams {
		if len(t) > 0 {
			return t[0]
		}
	}
	return 0
}

func (r *room) members() []game.CharacterID {
	return append(slices.Clone(r.teams[0]), r.teams[1]...)
}

// open reports whether a team of n players can join the room.
func (r *room) open(hall game.HallID, kind uint8, n int) bool {
	return r.hall == hall && r.kind == kind && !r.started && len(r.teams[1]) == 0 && len(r.teams[0]) == n
}

// view describes a room (lock held).
func (h *Hall) view(r *room) Room {
	return Room{r.steamLobby, [2][]Member{h.members(r.teams[0]), h.members(r.teams[1])}}
}

// roomChanged sends the room to its players who asked for it, but skip
// (lock held).
func (h *Hall) roomChanged(r *room, skip game.CharacterID) []Notice {
	var to []game.CharacterID
	for _, m := range r.members() {
		if m != skip && r.seen[m] {
			to = append(to, m)
		}
	}
	return h.notify(to, h.view(r))
}

// removeFromRoom takes a character out of its room, with its whole team
// when team is set and it leads it, and tells the others (lock held). A
// host who leaves takes its Steam lobby away. Whoever leaves a quest room
// is back on the floor of the Hall.
func (h *Hall) removeFromRoom(id game.CharacterID, team bool) []Notice {
	r := h.inRoom[id]
	if r == nil {
		return nil
	}
	host := r.host()
	var ns []Notice
	for i, t := range r.teams {
		if !slices.Contains(t, id) {
			continue
		}
		gone := []game.CharacterID{id}
		if team && t[0] == id {
			gone = t
		}
		for _, m := range gone {
			delete(h.inRoom, m)
			delete(r.seen, m)
		}
		if r.kind == questRoom {
			ns = h.notify(gone, FloorChanged{})
		}
		r.teams[i] = slices.DeleteFunc(slices.Clone(t), func(m game.CharacterID) bool { return slices.Contains(gone, m) })
	}
	if len(r.teams[0]) == 0 {
		r.teams[0], r.teams[1] = r.teams[1], nil
	}
	if len(r.teams[0]) == 0 {
		h.rooms = slices.DeleteFunc(h.rooms, func(x *room) bool { return x == r })
		return ns
	}
	if r.host() != host {
		r.steamLobby = 0
	}
	r.started = false
	return append(ns, h.roomChanged(r, 0)...)
}

// present lists the members of a party who are in its Hall, the leader
// first (lock held).
func (h *Hall) present(pt *party) []game.CharacterID {
	var team []game.CharacterID
	for _, id := range pt.members {
		if m := h.byID[id]; m != nil && m.Hall == pt.hall {
			team = append(team, id)
		}
	}
	return team
}

// EnterRoom puts the team of p in a room of a battle mode: the party it
// leads (its members in the Hall), or p alone. The team takes the oldest
// room of that mode waiting for a team of its size, or opens a room.
func (h *Hall) EnterRoom(p *Player, kind uint8) (bool, []Notice) {
	if kind < minRoomKind || kind > maxRoomKind {
		return false, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	team := []game.CharacterID{p.ID}
	if pt := h.parties[p.ID]; pt != nil {
		team = h.present(pt)
	}
	var ns []Notice
	for _, id := range team {
		ns = append(ns, h.removeFromRoom(id, false)...)
	}
	var r *room
	for _, cand := range h.rooms {
		if cand.open(p.Hall, kind, len(team)) {
			r = cand
			break
		}
	}
	if r == nil {
		r = &room{hall: p.Hall, kind: kind, seen: map[game.CharacterID]bool{}}
		h.rooms = append(h.rooms, r)
		r.teams[0] = team
	} else {
		r.teams[1] = team
	}
	for _, id := range team {
		h.inRoom[id] = r
	}
	return true, append(ns, h.roomChanged(r, 0)...)
}

// StartQuest takes the party p leads on a parallel quest: its members in
// the Hall get a room of their own, which no other team joins, and leave
// the floor of the Hall (see OnQuest). The leader comes first: it hosts. A
// member, whose leader started the quest before telling it, and a player
// without a party change nothing.
func (h *Hall) StartQuest(p *Player) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.parties[p.ID]
	if pt == nil {
		return nil
	}
	team := h.present(pt)
	var ns []Notice
	for _, id := range team {
		ns = append(ns, h.removeFromRoom(id, false)...)
	}
	r := &room{hall: pt.hall, kind: questRoom, seen: map[game.CharacterID]bool{}}
	r.teams[0] = team
	h.rooms = append(h.rooms, r)
	for _, id := range team {
		h.inRoom[id] = r
	}
	return append(ns, h.notify(team, FloorChanged{})...)
}

// OnQuest reports whether a character is in the quest room of its party:
// it has left the floor of the Hall. The positions server tells its game
// so, and the game then asks for its room.
func (h *Hall) OnQuest(id game.CharacterID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.inRoom[id]
	return r != nil && r.kind == questRoom
}

// RoomOf returns the room of p; from then on p gets its changes.
func (h *Hall) RoomOf(p *Player) (Room, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.inRoom[p.ID]
	if r == nil {
		return Room{}, false
	}
	r.seen[p.ID] = true
	return h.view(r), true
}

// SetSteamLobby records the Steam lobby the host of the room of p created;
// the other players of the room get it. Only the host can give it.
func (h *Hall) SetSteamLobby(p *Player, lobby game.SteamLobby) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.inRoom[p.ID]
	if r == nil || lobby == 0 || r.host() != p.ID {
		return nil
	}
	r.steamLobby = lobby
	return h.roomChanged(r, p.ID)
}

// StartBattle marks the room of p as playing: no team joins it any more.
func (h *Hall) StartBattle(p *Player) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r := h.inRoom[p.ID]; r != nil {
		r.started = true
	}
}

// LeaveRoom takes p out of its room, with its team if it leads it.
func (h *Hall) LeaveRoom(p *Player) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.removeFromRoom(p.ID, true)
}
