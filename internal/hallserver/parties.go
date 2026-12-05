package hallserver

import (
	"xvserver/internal/game"
	"xvserver/internal/hall"
)

// Parties: groups of 2 or 3 players of a Hall (see hall.AddMember).
//
// A leader who adds a player that asked to join gets its answer at once. A
// leader who invites a player gets it when the player answered: its game
// waits, and can give up the invitation meanwhile.

// partySettingsRequest sets up the party the player leads. The purpose is
// the size of the party (2 or 3).
type partySettingsRequest struct {
	Purpose, Policy, Option, Hidden uint8
}

// partyUpdateRequest changes the settings of the player's party.
type partyUpdateRequest struct {
	Policy, Option, Hidden uint8
}

// memberRequest names a player: the leader accepts its join request or
// invites it, or gives up a member it added or a player it invited.
type memberRequest struct{ Member game.CharacterID }

// memberAdded is the answer to the leader who asked to add a player (a
// failure when it is not in the party): at once, or once an invited player
// answered.
type memberAdded struct{ Member game.CharacterID }

func (memberAdded) command() uint16 { return 0xe001 }

// hideRequest hides the leader's party from the searches.
type hideRequest struct {
	Hidden *uint8 `wire:"optional"`
}

// member is a player of a party or a battle room. The game reads the
// account as its Steam ID (16 hex digits), which it needs to connect to the
// member; text that is not hex makes it take the member as connected at
// once.
type member struct {
	ID      game.CharacterID
	Account game.Account `wire:"16"`
}

func membersOf(ms []hall.Member) []member {
	var out []member
	for _, m := range ms {
		out = append(out, member{m.ID, m.Account})
	}
	return out
}

// partyMembers is the member list of a party, the leader first, sent to
// every member whenever it changes.
type partyMembers struct {
	Policy, Option, Hidden uint8
	Members                []member
}

func (partyMembers) command() uint16 { return 0xe007 }

func partyMembersOf(m hall.PartyMembers) partyMembers {
	return partyMembers{m.Policy, m.Option, m.Hidden, membersOf(m.Members)}
}

// noMembers is the answer of a failed member list: the members only.
type noMembers struct{ Members []member }

// partyJoined is a success of "enter a party" sent to a new member who did
// not ask for it: the leader accepted its join request.
type partyJoined struct{}

func (partyJoined) command() uint16 { return 0xe002 }

func (h *nrtHandler) partySettings(r call, req *partySettingsRequest) {
	h.deliver(h.Hall.SetUpParty(r.p, hall.PartySettings{Purpose: req.Purpose, Policy: req.Policy, Option: req.Option, Hidden: req.Hidden}))
	r.reply(true, nil)
}

func (h *nrtHandler) updateParty(r call, req *partyUpdateRequest) {
	r.reply(h.Hall.UpdateParty(r.p, req.Policy, req.Option, req.Hidden), nil)
}

// enterParty answers a game that enters the party that invited it, or the
// one it leads, before the leader and the members are told.
func (h *nrtHandler) enterParty(r call, _ *noArgs) {
	ok, ns := h.Hall.EnterParty(r.p)
	r.reply(ok, nil)
	h.deliver(ns)
}

// addMember answers with the member, even on failure, before the lists;
// for an invitation the answer comes later (hall.InvitationAnswer).
func (h *nrtHandler) addMember(r call, req *memberRequest) {
	added, ns := h.Hall.AddMember(r.p, req.Member)
	if added != hall.MemberInvited {
		r.reply(added == hall.MemberAdded, memberAdded{req.Member})
	}
	h.deliver(ns)
}

// dropMember sends the new list (the leader included) before the answer.
func (h *nrtHandler) dropMember(r call, req *memberRequest) {
	h.deliver(h.Hall.DropMember(r.p, req.Member))
	r.reply(true, nil)
}

func (h *nrtHandler) leaveParty(r call, _ *noArgs) {
	h.deliver(h.Hall.LeaveParty(r.p))
	r.reply(true, nil)
}

func (h *nrtHandler) hideParty(r call, req *hideRequest) {
	if req.Hidden != nil {
		h.Hall.HideParty(r.p, *req.Hidden)
	}
	r.reply(true, nil)
}

func (h *nrtHandler) memberList(r call, _ *noArgs) {
	m, ok := h.Hall.PartyOf(r.p)
	if !ok {
		r.reply(false, noMembers{})
		return
	}
	r.reply(true, partyMembersOf(m))
}
