package hallserver

import (
	"xvserver/internal/game"
	"xvserver/internal/hall"
)

// Rooms: two teams of the same size meet for an online battle (see
// hall.EnterRoom), or a party gathers for a parallel quest (see
// hall.StartQuest).

// enterRoomRequest puts the player's team in a room of a battle mode.
type enterRoomRequest struct{ Kind uint8 }

// steamLobbyRequest gives the Steam lobby the host created.
type steamLobbyRequest struct {
	SteamLobby *game.SteamLobby `wire:"optional"`
}

// battleRoom is a room, as asked for and as sent to its players whenever it
// changes: Ready once the host gave its Steam lobby (never for a quest: its
// host gives it to its party itself).
type battleRoom struct {
	Ready      bool
	SteamLobby game.SteamLobby
	Teams      [2][]member
}

func (battleRoom) command() uint16 { return 0xe102 }

func battleRoomOf(r hall.Room) battleRoom {
	return battleRoom{r.SteamLobby != 0, r.SteamLobby, [2][]member{membersOf(r.Teams[0]), membersOf(r.Teams[1])}}
}

// noRoom is the answer of a player in no room: two empty teams.
type noRoom struct{ Teams [2][]member }

// roomAnswer reports whether cmd is a command of the rooms: their answers
// read a count even on failure.
func roomAnswer(cmd uint16) bool { return cmd&0xff00 == 0xe100 }

func (h *nrtHandler) enterRoom(r call, req *enterRoomRequest) {
	ok, ns := h.Hall.EnterRoom(r.p, req.Kind)
	r.reply(ok, nil)
	h.deliver(ns)
}

func (h *nrtHandler) battleRoom(r call, _ *noArgs) {
	room, ok := h.Hall.RoomOf(r.p)
	if !ok {
		r.reply(false, noRoom{})
		return
	}
	r.reply(true, battleRoomOf(room))
}

func (h *nrtHandler) steamLobby(r call, req *steamLobbyRequest) {
	var ns []hall.Notice
	if req.SteamLobby != nil {
		ns = h.Hall.SetSteamLobby(r.p, *req.SteamLobby)
	}
	r.reply(true, nil)
	h.deliver(ns)
}

func (h *nrtHandler) startBattle(r call, _ *noArgs) {
	h.Hall.StartBattle(r.p)
	r.reply(true, nil)
}

// startQuest starts the parallel quest of the party the player leads; the
// answer has no body, for its members too.
func (h *nrtHandler) startQuest(r call, _ *noArgs) {
	ns := h.Hall.StartQuest(r.p)
	r.reply(true, nil)
	h.deliver(ns)
}

func (h *nrtHandler) leaveRoom(r call, _ *noArgs) {
	ns := h.Hall.LeaveRoom(r.p)
	r.reply(true, nil)
	h.deliver(ns)
}
