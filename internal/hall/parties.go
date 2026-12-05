package hall

import (
	"time"

	"xvserver/internal/game"
)

// Parties: groups of 2 or 3 players of a Hall who play quests and battles
// together. A leader sets up a party (settings, then "open"); players find
// it with a search and ask the leader to join with a private "PTH" chat
// message, which the leader accepts, or the leader invites a player who has
// no party, who accepts or refuses. The Hall keeps the member list
// and sends it to every member whenever it changes: the games connect to
// each other with the accounts it lists. A list without the leader tells
// the games that the party is over.

// maxPartySize is the largest party (the game's online quests take 3).
const maxPartySize = 3

// PartySettings are the choices of the leader of a party. The purpose is
// its size (2 or 3); the policy and option are the game's other settings.
type PartySettings struct {
	Purpose, Policy, Option uint8
	Hidden                  uint8 // not shown by the searches
}

// Member is a member of a party or of a battle room, with its account (""
// if not connected).
type Member struct {
	ID      game.CharacterID
	Account game.Account
}

// PartyMembers is the member list of a party, the leader first, with its
// settings.
type PartyMembers struct {
	Policy, Option, Hidden uint8
	Members                []Member
}

// PartyJoined tells the game of a new member that it is in the party: until
// then it ignores the member list and the party channel.
type PartyJoined struct{}

type party struct {
	leader                game.CharacterID
	hall                  game.HallID
	purpose, policy, hide uint8
	option                uint8
	members               []game.CharacterID // the leader first
	// invited is the player the leader invited, at invitedAt, and whose
	// answer its game waits for (0: nobody; one at a time, as the game).
	invited   game.CharacterID
	invitedAt time.Time
}

// Invitations: the game of an invited player asks it for 30 seconds
// (invitationTime leaves it a margin), and a leader whose invitation was
// refused waits inviteAgain before it can ask the same player again.
const (
	invitationTime = time.Minute
	inviteAgain    = time.Minute
)

// Invitation asks a player to join the party of Leader: its game shows the
// question and answers by entering the party (EnterParty) or by leaving
// (LeaveParty).
type Invitation struct{ Leader game.CharacterID }

// InvitationAnswer tells a leader what became of its invitation of Member:
// the answer its game has been waiting for since it asked to add it.
type InvitationAnswer struct {
	Member game.CharacterID
	Joined bool
}

// Added is what became of the request of a leader to add a player.
type Added int

const (
	NotAdded      Added = iota // refused
	MemberAdded                // the player is in the party
	MemberInvited              // the player is asked: InvitationAnswer follows
)

// waiting returns the party whose invitation a player has not answered yet
// (lock held).
func (h *Hall) waiting(p *Player) *party {
	if pt := h.parties[p.invitedBy]; pt != nil && pt.invited == p.ID && h.Now().Sub(pt.invitedAt) <= invitationTime {
		return pt
	}
	return nil
}

// endInvitation ends the invitation of a party and tells its leader that
// the player did not join (lock held).
func (h *Hall) endInvitation(pt *party) []Notice {
	id := pt.invited
	pt.invited = 0
	return h.notify([]game.CharacterID{pt.leader}, InvitationAnswer{Member: id})
}

// refuseInvitation ends the invitation p has not answered, if any: p
// refuses it, or leaves the Hall (lock held).
func (h *Hall) refuseInvitation(p *Player) []Notice {
	pt := h.waiting(p)
	leader := p.invitedBy
	p.invitedBy = 0
	if pt == nil {
		return nil
	}
	p.refused, p.refusedAt = leader, h.Now()
	return h.endInvitation(pt)
}

// EndOldInvitations ends the invitations left without an answer for longer
// than invitationTime: their leaders stop waiting.
func (h *Hall) EndOldInvitations() []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ns []Notice
	now := h.Now()
	for _, pt := range h.parties {
		if pt.invited != 0 && now.Sub(pt.invitedAt) > invitationTime {
			ns = append(ns, h.endInvitation(pt)...)
		}
	}
	return ns
}

// capacity is the size the leader chose: the purpose of the party (2 or 3).
// The leader's game ignores join requests once that many members are
// listed.
func (pt *party) capacity() int {
	if n := int(pt.purpose); n >= 2 && n <= maxPartySize {
		return n
	}
	return maxPartySize
}

// members describes characters with their accounts (lock held).
func (h *Hall) members(ids []game.CharacterID) []Member {
	var out []Member
	for _, id := range ids {
		var account game.Account
		if p := h.byID[id]; p != nil {
			account = p.Account
		}
		out = append(out, Member{id, account})
	}
	return out
}

// partyOf returns the party of a character (lock held).
func (h *Hall) partyOf(id game.CharacterID) *party {
	for _, pt := range h.parties {
		for _, m := range pt.members {
			if m == id {
				return pt
			}
		}
	}
	return nil
}

// memberList is the member list of a party for the given members (lock
// held).
func (h *Hall) memberList(pt *party, members []game.CharacterID) PartyMembers {
	return PartyMembers{pt.policy, pt.option, pt.hide, h.members(members)}
}

// removeMember takes a character out of its party and sends the new list to
// the others; a leaving leader ends the party (lock held). Whoever is then
// without that party is back from its quest room, if it was in one.
func (h *Hall) removeMember(id game.CharacterID) []Notice {
	pt := h.partyOf(id)
	if pt == nil {
		return nil
	}
	rest := make([]game.CharacterID, 0, len(pt.members))
	for _, m := range pt.members {
		if m != id {
			rest = append(rest, m)
		}
	}
	gone := []game.CharacterID{id}
	if pt.leader == id {
		delete(h.parties, id)
		gone = pt.members
	} else {
		pt.members = rest
	}
	ns := h.notify(rest, h.memberList(pt, rest))
	for _, m := range gone {
		if r := h.inRoom[m]; r != nil && r.kind == questRoom {
			ns = append(ns, h.removeFromRoom(m, false)...)
		}
	}
	return ns
}

// leadParty returns the party led by p, creating it if needed; a member of
// another party leaves it first (lock held).
func (h *Hall) leadParty(p *Player) (*party, []Notice) {
	if pt := h.parties[p.ID]; pt != nil {
		return pt, nil
	}
	ns := append(h.refuseInvitation(p), h.removeMember(p.ID)...)
	pt := &party{leader: p.ID, hall: p.Hall, purpose: maxPartySize, members: []game.CharacterID{p.ID}}
	h.parties[p.ID] = pt
	return pt, ns
}

// SetUpParty sets up the party p leads, creating it if needed.
func (h *Hall) SetUpParty(p *Player, s PartySettings) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt, ns := h.leadParty(p)
	pt.purpose, pt.policy, pt.option, pt.hide = s.Purpose, s.Policy, s.Option, s.Hidden
	return ns
}

// UpdateParty changes the settings of the party p leads (but its purpose).
func (h *Hall) UpdateParty(p *Player, policy, option, hidden uint8) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.parties[p.ID]
	if pt == nil {
		return false
	}
	pt.policy, pt.option, pt.hide = policy, option, hidden
	return true
}

// EnterParty answers the game of p that enters a party: the one that
// invited it, which it accepts to join (its leader and every member are
// told), or else the one it leads, opened if needed (the game then reports
// status 2 to the "PST" requests). It fails when the invitation is over:
// cancelled by the leader, too old, or for a party now full.
func (h *Hall) EnterParty(p *Player) (bool, []Notice) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p.invitedBy == 0 {
		_, ns := h.leadParty(p)
		return true, ns
	}
	pt := h.waiting(p)
	p.invitedBy = 0
	if pt == nil {
		return false, nil
	}
	pt.invited = 0
	if pt.hall != p.Hall || len(pt.members) >= maxPartySize || h.partyOf(p.ID) != nil {
		return false, h.notify([]game.CharacterID{pt.leader}, InvitationAnswer{Member: p.ID})
	}
	pt.members = append(pt.members, p.ID)
	ns := h.notify([]game.CharacterID{pt.leader}, InvitationAnswer{Member: p.ID, Joined: true})
	return true, append(ns, h.notify(pt.members, h.memberList(pt, pt.members))...)
}

// AddMember answers the leader p who asks to add a player of its Hall to
// its party. A player who asked p to join (see joinRequest) is added: it
// gets PartyJoined, then every member the new list (the leader's game waits
// until the member is listed, then sends "PTJ" messages on the party channel
// so that the games connect). A player whose game just told p that it has
// no party (see noParty) is invited: it gets an Invitation, and p the
// InvitationAnswer once it answered. Anybody else is refused: nobody is put
// in a party without its word, taken out of the party it is in, or asked
// again and again. A member added again makes the list sent again.
func (h *Hall) AddMember(p *Player, id game.CharacterID) (Added, []Notice) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.byID[id]
	pt := h.parties[p.ID]
	switch {
	case pt == nil || m == nil || m.Hall != pt.hall || id == p.ID:
		return NotAdded, nil
	case h.partyOf(id) == pt:
		return MemberAdded, h.notify(pt.members, h.memberList(pt, pt.members))
	case len(pt.members) >= maxPartySize:
		return NotAdded, nil
	}
	now := h.Now()
	if m.asked == p.ID && now.Sub(m.askedAt) <= joinRequestTTL {
		m.asked, m.free = 0, 0
		ns := append(h.refuseInvitation(m), h.removeMember(id)...)
		pt.members = append(pt.members, id)
		ns = append(ns, h.notify([]game.CharacterID{id}, PartyJoined{})...)
		return MemberAdded, append(ns, h.notify(pt.members, h.memberList(pt, pt.members))...)
	}
	var ns []Notice
	if pt.invited != 0 && now.Sub(pt.invitedAt) > invitationTime {
		ns = h.endInvitation(pt)
	}
	switch {
	case m.free != p.ID || now.Sub(m.freeAt) > joinRequestTTL: // its game did not say that it has no party
		return NotAdded, ns
	case h.partyOf(id) != nil, pt.invited != 0, h.waiting(m) != nil:
		return NotAdded, ns
	case m.refused == p.ID && now.Sub(m.refusedAt) < inviteAgain:
		return NotAdded, ns
	}
	m.free = 0
	pt.invited, pt.invitedAt, m.invitedBy = id, now, p.ID
	return MemberInvited, append(ns, h.notify([]game.CharacterID{id}, Invitation{Leader: p.ID})...)
}

// DropMember takes a member out of the party of p: the leader gives up a
// member it added, and the new list goes to the members, p included; or it
// gives up the player it invited, whose late answer will then fail.
func (h *Hall) DropMember(p *Player, id game.CharacterID) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.parties[p.ID]
	switch {
	case pt == nil || id == p.ID:
	case pt.invited == id:
		pt.invited = 0
	case h.partyOf(id) == pt:
		return h.removeMember(id)
	}
	return nil
}

// LeaveParty takes p out of its party (its game resets its party state at
// once); a player who was invited refuses the invitation this way.
func (h *Hall) LeaveParty(p *Player) []Notice {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append(h.refuseInvitation(p), h.removeMember(p.ID)...)
}

// HideParty hides the party p leads from the searches, or shows it: the
// leader hides it once its party starts a quest or a battle.
func (h *Hall) HideParty(p *Player, hidden uint8) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if pt := h.parties[p.ID]; pt != nil {
		pt.hide = hidden
	}
}

// PartyOf returns the member list of the party of p, or of the party that
// invited it and waits for its answer: its game shows it with the question.
func (h *Hall) PartyOf(p *Player) (PartyMembers, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.partyOf(p.ID)
	if pt == nil {
		pt = h.waiting(p)
	}
	if pt != nil {
		return h.memberList(pt, pt.members), true
	}
	return PartyMembers{}, false
}
