package hall

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// testHall is a Hall with a store and a clock that only moves when told.
type testHall struct {
	*Hall
	t   *testing.T
	st  *store.Store
	reg *session.Registry
	now time.Time
}

func newHall(t *testing.T) *testHall {
	st, err := store.Open(filepath.Join(t.TempDir(), "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg := session.NewRegistry()
	th := &testHall{Hall: New(st, reg), t: t, st: st, reg: reg, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	th.Now = func() time.Time { return th.now }
	return th
}

// account adds an account and its character to the store.
func (th *testHall) account(id game.CharacterID, name string) game.Account {
	acc := game.Account(fmt.Sprintf("%016x", id))
	th.st.Update(acc, func(u *store.User) {
		u.Characters[fmt.Sprint(len(u.Characters))] = &store.Character{ID: id, Name: name, Race: 1}
	})
	return acc
}

// join logs a player in, with an account in the store and a session.
func (th *testHall) join(id game.CharacterID, hall game.HallID) *Player {
	p := &Player{ID: id, Account: th.account(id, fmt.Sprint("P", id)), Hall: hall, Region: "eu", Conn: id}
	th.reg.Login(p.Account, uint64(id), "eu")
	if old, _ := th.Join(p); old != nil {
		th.t.Fatalf("%d replaced %d", id, old.ID)
	}
	return p
}

// add asks the Hall to add a player to the party of leader, and reports
// whether it is in it.
func (th *testHall) add(leader *Player, id game.CharacterID) (bool, []Notice) {
	added, ns := th.AddMember(leader, id)
	return added == MemberAdded, ns
}

// ask sends the join request of a game to the leader of a party.
func (th *testHall) ask(p, leader *Player) {
	th.t.Helper()
	if ns := th.Chat(p, ChatMessage{Type: 3, To: leader.ID, Text: "PTH:name,x,0000000000000000,1"}); len(ns) != 1 {
		th.t.Fatalf("join request of %d not delivered", p.ID)
	}
}

// to lists who gets the notices, and what.
func to(ns []Notice) []string {
	var out []string
	for _, n := range ns {
		out = append(out, fmt.Sprintf("%d:%T", n.To.ID, n.Msg))
	}
	return out
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %v\nwant %v", what, got, want)
	}
}

func TestPlayers(t *testing.T) {
	h := newHall(t)
	a, b := h.join(100, 1), h.join(200, 1)
	h.join(500, 2)
	if id, ok := h.HallOf(500); !ok || id != 2 {
		t.Fatalf("HallOf: %d %v", id, ok)
	}
	if _, ok := h.HallOf(999); ok {
		t.Fatal("HallOf an absent player")
	}
	same(t, "halls", *h.Halls()[1], HallState{Players: []game.CharacterID{100, 200}})

	// A newer player of a character replaces the older one, which keeps
	// the party when it leaves.
	h.SetUpParty(a, PartySettings{Purpose: 2})
	h.ask(b, a)
	h.add(a, 200)
	b2 := &Player{ID: 200, Account: b.Account, Hall: 1, Conn: "b2"}
	if old, _ := h.Join(b2); old != b {
		t.Fatalf("replaced: %v", old)
	}
	same(t, "a replaced player leaves silently", to(h.Leave(b)), []string(nil))
	if m, _ := h.PartyOf(a); len(m.Members) != 2 {
		t.Fatalf("party after the replaced player left: %+v", m)
	}
	same(t, "the newest one leaves its party", to(h.Leave(b2)), []string{"100:hall.PartyMembers"})
	same(t, "halls after", *h.Halls()[1], HallState{Players: []game.CharacterID{100}, Parties: 1})
	if h.Leave(b2) != nil {
		t.Fatal("left twice")
	}
}

func TestAccounts(t *testing.T) {
	h := newHall(t)
	a, b, e := h.join(100, 1), h.join(200, 1), h.join(500, 2)
	if acc, ok := h.AccountOf(a, 200); !ok || acc != b.Account {
		t.Fatalf("same Hall: %q %v", acc, ok)
	}
	if _, ok := h.AccountOf(a, 500); ok {
		t.Fatal("account across Halls given")
	}
	// A favorite made of a player the server presented (here a partner
	// lent to alice), never of a stranger.
	if h.AddFavorite(a, 500) {
		t.Fatal("a player of another Hall became a favorite")
	}
	h.reg.Introduce(a.Account, 500)
	if !h.AddFavorite(a, 500) {
		t.Fatal("a partner refused as a favorite")
	}
	if acc, ok := h.AccountOf(a, 500); !ok || acc != e.Account {
		t.Fatalf("favorite: %q %v", acc, ok)
	}
}

func TestChat(t *testing.T) {
	h := newHall(t)
	a, b, c := h.join(100, 1), h.join(200, 1), h.join(300, 1)
	h.join(500, 2)
	say := func(p *Player, typ ChatType, to game.CharacterID, text string) []Notice {
		return h.Chat(p, ChatMessage{From: 999, Type: typ, To: to, Text: text})
	}
	ns := say(a, 3, 500, "hey")
	same(t, "to a player of another Hall", to(ns), []string{"500:hall.ChatMessage"})
	same(t, "the sender is the player", ns[0].Msg, ChatMessage{From: 100, Type: 3, To: 500, Text: "hey"})
	same(t, "to oneself", to(say(a, 3, 100, "me")), []string(nil))
	same(t, "to nobody", to(say(a, 3, 999, "?")), []string(nil))
	same(t, "the party channel outside a party", to(say(a, PartyChannel, 0, "PTJ")), []string(nil))
	h.SetUpParty(a, PartySettings{Purpose: 3})
	h.ask(c, a)
	h.add(a, 300)
	same(t, "the party channel", to(say(c, PartyChannel, 0, "PTJ")), []string{"100:hall.ChatMessage"})
	got := to(say(a, 0, 0, "hello"))
	if len(got) != 2 || !(got[0] == "200:hall.ChatMessage" || got[1] == "200:hall.ChatMessage") {
		t.Fatalf("the Hall: %v", got)
	}
	if say(a, 0, 0, string(make([]byte, maxChatText+1))) != nil {
		t.Fatal("a message too long relayed")
	}

	// Flood: a burst, then one per second.
	h.now = h.now.Add(time.Minute)
	sent := 0
	for i := 0; i < 20; i++ {
		if say(b, 3, 100, "x") != nil {
			sent++
		}
	}
	if sent != chatBurst {
		t.Fatalf("%d messages in a burst", sent)
	}
	h.now = h.now.Add(time.Second)
	if say(b, 3, 100, "x") == nil || say(b, 3, 100, "x") != nil {
		t.Fatal("one message a second")
	}
}

func TestParties(t *testing.T) {
	h := newHall(t)
	a, b, c, d := h.join(100, 1), h.join(200, 1), h.join(300, 1), h.join(400, 1)
	e := h.join(500, 2)
	if found := h.SearchPlayers(a); len(found) != 0 {
		t.Fatalf("players without a character: %+v", found)
	}
	for _, p := range []*Player{a, b, c, d, e} {
		h.Publish(p, 1, make([]byte, 30))
	}
	if found := h.SearchPlayers(a); len(found) != 3 || found[0].ID != 200 || found[2].ID != 400 || found[0].Account != b.Account {
		t.Fatalf("players of the Hall: %+v", found)
	}
	if ok, ns := h.EnterParty(e); !ok || ns != nil {
		t.Fatalf("opening a party: %v %v", ok, to(ns))
	}
	if m, ok := h.PartyOf(e); !ok || len(m.Members) != 1 || m.Members[0].ID != 500 {
		t.Fatalf("opened party: %+v", m)
	}
	h.SetUpParty(a, PartySettings{Purpose: 2, Policy: 1, Option: 3})
	if !h.UpdateParty(a, 1, 3, 0) || h.UpdateParty(b, 1, 1, 1) {
		t.Fatal("UpdateParty")
	}

	any := PartyFilter{}
	two, one := uint8(2), uint8(1)
	if found := h.SearchParties(b, any); len(found) != 1 || found[0].Leader != 100 || found[0].Members != 1 ||
		found[0].Account != a.Account || found[0].Purpose != 2 || found[0].Character.Race != 0 {
		t.Fatalf("search: %+v", found)
	}
	if len(h.SearchParties(b, PartyFilter{Purpose: &two, Policy: &one})) != 1 || len(h.SearchParties(b, PartyFilter{Option: &one})) != 0 {
		t.Fatal("filters")
	}
	if len(h.SearchParties(a, any)) != 0 || len(h.SearchParties(e, any)) != 0 {
		t.Fatal("own party, or another Hall")
	}

	if ok, _ := h.add(a, 500); ok {
		t.Fatal("a player of another Hall added")
	}
	if ok, _ := h.add(b, 300); ok {
		t.Fatal("a player added by somebody who leads no party")
	}
	// Nobody is added without having asked: its own party would be over.
	h.EnterParty(b)
	if ok, ns := h.add(a, 200); ok || ns != nil {
		t.Fatal("a player who did not ask added")
	}
	h.ask(b, d)
	if ok, _ := h.add(a, 200); ok {
		t.Fatal("a player who asked another leader added")
	}
	if m, ok := h.PartyOf(b); !ok || len(m.Members) != 1 {
		t.Fatalf("bob's own party after the refusals: %+v", m)
	}
	h.LeaveParty(b)
	h.ask(b, a)
	h.now = h.now.Add(joinRequestTTL + time.Second)
	if ok, _ := h.add(a, 200); ok {
		t.Fatal("a player added long after its request")
	}
	h.ask(b, a)
	ok, ns := h.add(a, 200)
	same(t, "joining", to(ns), []string{"200:hall.PartyJoined", "100:hall.PartyMembers", "200:hall.PartyMembers"})
	same(t, "the list", ns[1].Msg, PartyMembers{Policy: 1, Option: 3, Members: []Member{{100, a.Account}, {200, b.Account}}})
	if !ok || len(h.SearchParties(c, any)) != 0 {
		t.Fatal("a full party (its purpose) is not listed")
	}
	_, ns = h.add(a, 200)
	same(t, "added again: the list again", to(ns), []string{"100:hall.PartyMembers", "200:hall.PartyMembers"})
	h.ask(c, a)
	if ok, _ := h.add(a, 300); !ok {
		t.Fatal("a third member refused")
	}
	h.ask(d, a)
	if ok, _ := h.add(a, 400); ok {
		t.Fatal("a fourth member")
	}

	// dave leads a party: a member of alice's who sets up its own leaves it.
	h.SetUpParty(d, PartySettings{Purpose: 3})
	same(t, "leaving for another party", to(h.SetUpParty(c, PartySettings{Purpose: 3})),
		[]string{"100:hall.PartyMembers", "200:hall.PartyMembers"})
	same(t, "a leader drops a member", to(h.DropMember(a, 200)), []string{"100:hall.PartyMembers"})
	same(t, "not a member", to(h.DropMember(a, 300)), []string(nil))
	h.ask(b, d)
	if ok, _ := h.add(d, 200); !ok {
		t.Fatal("bob not added to dave's party")
	}
	h.HideParty(d, 1)
	if len(h.SearchParties(a, any)) != 1 {
		t.Fatal("hidden parties are not listed (carol's is)")
	}
	ns = h.LeaveParty(d)
	same(t, "the leader leaves: the party is over", to(ns), []string{"200:hall.PartyMembers"})
	same(t, "a list without the leader", ns[0].Msg.(PartyMembers).Members, []Member{{200, b.Account}})
	if _, ok := h.PartyOf(b); ok {
		t.Fatal("party still there")
	}
	if m, ok := h.PartyOf(a); !ok || len(m.Members) != 1 {
		t.Fatalf("alice's party: %+v", m)
	}
}

// TestInvitations checks the other way into a party: the leader invites a
// player whose game just told it that it has no party, and the player
// accepts or refuses.
func TestInvitations(t *testing.T) {
	h := newHall(t)
	a, b, c, d := h.join(100, 1), h.join(200, 1), h.join(300, 1), h.join(400, 1)
	h.SetUpParty(a, PartySettings{Purpose: 3, Policy: 1})
	// The leader's game asks for the status of the player, whose game
	// answers by itself.
	status := func(p, leader *Player, answer string) {
		t.Helper()
		h.now = h.now.Add(2 * time.Second) // the chat limit
		if ns := h.Chat(leader, ChatMessage{Type: 3, To: p.ID, Text: "PST"}); len(ns) != 1 {
			t.Fatal("status request not delivered")
		}
		if ns := h.Chat(p, ChatMessage{Type: 3, To: leader.ID, Text: answer}); len(ns) != 1 {
			t.Fatal("status not delivered")
		}
	}
	// invite is the leader asking to add a player who did not ask to join.
	invite := func(leader *Player, id game.CharacterID) (Added, []string) {
		added, ns := h.AddMember(leader, id)
		return added, to(ns)
	}
	if added, ns := invite(a, 200); added != NotAdded || ns != nil {
		t.Fatal("a player whose game said nothing invited")
	}

	// An invitation: the player is asked, and sees the party meanwhile; it
	// is not in it.
	status(b, a, "PSR:0,0")
	added, ns := invite(a, 200)
	same(t, "invited", ns, []string{"200:hall.Invitation"})
	if m, ok := h.PartyOf(a); added != MemberInvited || !ok || len(m.Members) != 1 {
		t.Fatalf("an invited player is in the party: %v %+v", added, m)
	}
	if m, ok := h.PartyOf(b); !ok || m.Policy != 1 || len(m.Members) != 1 || m.Members[0].ID != 100 {
		t.Fatalf("the party an invited player sees: %+v", m)
	}
	// One at a time: nobody else is invited meanwhile, by this leader or
	// (the same player) by another.
	h.SetUpParty(d, PartySettings{Purpose: 2})
	status(c, a, "PSR:0,0")
	status(b, d, "PSR:0,0")
	if added, _ := invite(a, 300); added != NotAdded {
		t.Fatal("two invitations of one leader")
	}
	if added, _ := invite(d, 200); added != NotAdded {
		t.Fatal("two invitations of one player")
	}
	// It accepts: the leader gets its answer, then everybody the list.
	ok, got := h.EnterParty(b)
	same(t, "accepted", to(got), []string{"100:hall.InvitationAnswer", "100:hall.PartyMembers", "200:hall.PartyMembers"})
	same(t, "the answer", got[0].Msg, InvitationAnswer{Member: 200, Joined: true})
	if !ok {
		t.Fatal("joining refused")
	}

	// It refuses (its game leaves): the leader is told, and waits before
	// asking the same player again.
	added, _ = invite(a, 300)
	same(t, "second invitation", added, MemberInvited)
	got = h.LeaveParty(c)
	same(t, "refused", to(got), []string{"100:hall.InvitationAnswer"})
	same(t, "the answer", got[0].Msg, InvitationAnswer{Member: 300})
	if _, ok := h.PartyOf(c); ok {
		t.Fatal("a party after the refusal")
	}
	status(c, a, "PSR:0,0")
	if added, _ := invite(a, 300); added != NotAdded {
		t.Fatal("invited again right after a refusal")
	}
	h.now = h.now.Add(inviteAgain)
	status(c, a, "PSR:0,0")
	if added, _ := invite(a, 300); added != MemberInvited {
		t.Fatal("not invited again after a while")
	}
	// The leader gives up: the late answer of the player fails, and its
	// game does not open a party of its own instead.
	same(t, "given up", to(h.DropMember(a, 300)), []string(nil))
	if ok, ns := h.EnterParty(c); ok || ns != nil {
		t.Fatal("joined after the invitation was given up")
	}
	if _, ok := h.PartyOf(c); ok {
		t.Fatal("a party after a late answer")
	}

	// An invitation without answer ends by itself: the leader is told.
	h.now = h.now.Add(inviteAgain)
	status(c, a, "PSR:0,0")
	invite(a, 300)
	same(t, "not old yet", to(h.EndOldInvitations()), []string(nil))
	h.now = h.now.Add(invitationTime + time.Second)
	same(t, "too old", to(h.EndOldInvitations()), []string{"100:hall.InvitationAnswer"})
	if ok, _ := h.EnterParty(c); ok {
		t.Fatal("joined with an old invitation")
	}
	// A status given to another leader, or too long ago, opens nothing.
	status(c, d, "PSR:0,0")
	if added, _ := invite(a, 300); added != NotAdded {
		t.Fatal("a player free for another leader invited")
	}
	status(c, a, "PSR:0,0")
	h.now = h.now.Add(joinRequestTTL + time.Second)
	if added, _ := invite(a, 300); added != NotAdded {
		t.Fatal("a player invited long after its status")
	}
	// A player in a party is not asked: its game says so, and the Hall
	// knows it whatever its game says.
	h.ask(c, d)
	h.add(d, 300)
	for _, answer := range []string{"PSR:1,0", "PSR:0,0"} {
		status(c, a, answer)
		if added, _ := invite(a, 300); added != NotAdded {
			t.Fatalf("a member of another party invited (%s)", answer)
		}
	}
	if m, _ := h.PartyOf(d); len(m.Members) != 2 {
		t.Fatalf("the other party: %+v", m)
	}
	// It may still ask to join, and leave its party for this one.
	h.ask(c, a)
	if ok, _ := h.add(a, 300); !ok {
		t.Fatal("a join request refused")
	}
	// An invited player who leaves the Hall refuses.
	h.DropMember(a, 300)
	h.now = h.now.Add(inviteAgain)
	status(c, a, "PSR:0,0")
	invite(a, 300)
	same(t, "the invited player is gone", to(h.Leave(c)), []string{"100:hall.InvitationAnswer"})
}

// TestQuestRooms checks the room of a party on a parallel quest.
func TestQuestRooms(t *testing.T) {
	h := newHall(t)
	a, b, c, d := h.join(100, 1), h.join(200, 1), h.join(300, 1), h.join(400, 1)
	away := func() []bool { return []bool{h.OnQuest(100), h.OnQuest(200), h.OnQuest(300), h.OnQuest(400)} }
	// Nothing for a player without a party.
	h.StartQuest(d)
	if _, ok := h.RoomOf(d); ok || h.OnQuest(400) {
		t.Fatal("a quest room without a party")
	}
	h.SetUpParty(a, PartySettings{Purpose: 3})
	for _, p := range []*Player{b, c} {
		h.ask(p, a)
		h.add(a, p.ID)
	}
	// The leader starts: the party is in its room and off the floor of the
	// Hall, the leader first (it hosts); a member starting after it changes
	// nothing.
	same(t, "the party leaves the floor", to(h.StartQuest(a)),
		[]string{"100:hall.FloorChanged", "200:hall.FloorChanged", "300:hall.FloorChanged"})
	same(t, "a member starting after its leader", to(h.StartQuest(b)), []string(nil))
	same(t, "away", away(), []bool{true, true, true, false})
	want := Room{Teams: [2][]Member{{{100, a.Account}, {200, b.Account}, {300, c.Account}}, nil}}
	for _, p := range []*Player{a, b, c} {
		if r, ok := h.RoomOf(p); !ok || !reflect.DeepEqual(r, want) {
			t.Fatalf("quest room of %d: %+v", p.ID, r)
		}
	}
	// No team joins a quest room: a battle team opens a room of its own,
	// and another party's quest too.
	h.EnterRoom(d, 1)
	if r, _ := h.RoomOf(d); len(r.Teams[0]) != 1 || r.Teams[0][0].ID != 400 || h.OnQuest(400) {
		t.Fatalf("battle room next to a quest room: %+v", r)
	}
	same(t, "rooms", h.Halls()[1].Rooms, 2)
	h.LeaveRoom(d)
	// A member comes back: the others are told, and stay.
	same(t, "a member leaves the room: it is back on the floor, the others are told",
		to(h.LeaveRoom(c)), []string{"300:hall.FloorChanged", "100:hall.Room", "200:hall.Room"})
	same(t, "away", away(), []bool{true, true, false, false})
	// A member who leaves the party comes back too.
	h.StartQuest(a)
	same(t, "started again", away(), []bool{true, true, true, false})
	h.LeaveParty(b)
	same(t, "out of the party", away(), []bool{true, false, true, false})
	// The leader leaving the room, the party or the Hall brings everybody
	// back.
	h.LeaveRoom(a)
	same(t, "the leader leaves the room", away(), []bool{false, false, false, false})
	h.StartQuest(a)
	h.LeaveParty(a)
	same(t, "the party is over", away(), []bool{false, false, false, false})
	h.SetUpParty(a, PartySettings{Purpose: 2})
	h.ask(c, a)
	h.add(a, 300)
	h.StartQuest(a)
	h.Leave(a)
	same(t, "the leader is gone", away(), []bool{false, false, false, false})
	same(t, "no room left", h.Halls()[1].Rooms, 0)
	// A game that logs in to the Hall again is back on its floor: a member
	// alone, a leader with its party, which is still there.
	h.SetUpParty(b, PartySettings{Purpose: 2})
	h.ask(c, b)
	h.add(b, 300)
	h.StartQuest(b)
	h.RoomOf(b)
	c2 := &Player{ID: 300, Account: c.Account, Hall: 1, Region: "eu", Conn: 301}
	old, ns := h.Join(c2)
	same(t, "the member is back: the leader is told", to(ns), []string{"300:hall.FloorChanged", "200:hall.Room"})
	same(t, "away", away(), []bool{false, true, false, false})
	h.StartQuest(b)
	b2 := &Player{ID: 200, Account: b.Account, Hall: 1, Region: "eu", Conn: 201}
	h.Join(b2)
	same(t, "the leader is back", away(), []bool{false, false, false, false})
	if m, ok := h.PartyOf(c2); old != c || !ok || len(m.Members) != 2 {
		t.Fatalf("the party after its quest: %+v", m)
	}
}

func TestRooms(t *testing.T) {
	h := newHall(t)
	a, b, c, d := h.join(100, 1), h.join(200, 1), h.join(300, 1), h.join(400, 1)
	for _, kind := range []uint8{0, 4} {
		if ok, _ := h.EnterRoom(a, kind); ok {
			t.Fatalf("kind %d", kind)
		}
	}
	h.EnterRoom(a, 1)
	if r, ok := h.RoomOf(a); !ok || r.SteamLobby != 0 || !reflect.DeepEqual(r.Teams[0], []Member{{100, a.Account}}) {
		t.Fatalf("room of a: %+v", r)
	}
	_, ns := h.EnterRoom(b, 1)
	same(t, "a team joins: the players who asked are told", to(ns), []string{"100:hall.Room"})
	h.RoomOf(b)
	same(t, "a guest cannot give the Steam lobby first", to(h.SetSteamLobby(b, 0xdef)), []string(nil))
	if r, _ := h.RoomOf(a); r.SteamLobby != 0 {
		t.Fatalf("Steam lobby given by a guest: %x", r.SteamLobby)
	}
	same(t, "the host gives its Steam lobby", to(h.SetSteamLobby(a, 0xabc)), []string{"200:hall.Room"})
	same(t, "a guest cannot change it", to(h.SetSteamLobby(b, 0xdef)), []string(nil))
	if r, _ := h.RoomOf(a); r.SteamLobby != 0xabc {
		t.Fatalf("Steam lobby: %x", r.SteamLobby)
	}
	h.StartBattle(a)
	h.EnterRoom(c, 1) // the room plays: another one
	if r, _ := h.RoomOf(c); len(r.Teams[0]) != 1 || r.Teams[0][0].ID != 300 {
		t.Fatalf("room of c: %+v", r)
	}
	same(t, "b leaves", to(h.LeaveRoom(b)), []string{"100:hall.Room"})
	h.EnterRoom(d, 1) // two open rooms: the oldest
	if r, _ := h.RoomOf(d); r.Teams[0][0].ID != 100 || r.SteamLobby != 0xabc {
		t.Fatalf("room of d: %+v", r)
	}
	ns = h.Leave(a) // the host leaves: d hosts, without Steam lobby
	if r, _ := h.RoomOf(d); len(to(ns)) != 1 || r.SteamLobby != 0 || r.Teams[0][0].ID != 400 || len(r.Teams[1]) != 0 {
		t.Fatalf("after the host left: %v %+v", to(ns), r)
	}

	// A party enters as a team; its leader leaving takes it out.
	h.SetUpParty(b, PartySettings{Purpose: 2})
	h.ask(c, b)
	h.add(b, 300)
	h.EnterRoom(b, 2)
	if r, _ := h.RoomOf(c); len(r.Teams[0]) != 2 {
		t.Fatalf("party room: %+v", r)
	}
	h.LeaveRoom(b)
	if _, ok := h.RoomOf(c); ok {
		t.Fatal("the team is still in the room")
	}
	same(t, "rooms", h.Halls()[1].Rooms, 1)
}

func TestCharacters(t *testing.T) {
	h := newHall(t)
	a := h.join(100, 1)
	var rec game.Record
	rec.Rename("Alice")
	if h.Publish(a, 6, rec.Bytes()) || h.Publish(a, 2, rec.Bytes()[:5]) {
		t.Fatal("bad parts published")
	}
	if !h.Publish(a, 0, rec.Bytes()) {
		t.Fatal("Publish")
	}
	if part, ok := h.CharacterPart(100, 1); !ok || len(part) != 30 || string(part[1:6]) != "Alice" {
		t.Fatalf("part: %q %v", part, ok)
	}
	if _, ch, _ := h.st.Lookup(100); len(ch.Data) != game.RecordSize {
		t.Fatal("record not saved")
	}
	// Not in the Hall: the saved record.
	h.account(600, "Frank")
	var frank game.Record
	frank.Rename("Frank")
	h.st.SetCharacterData(game.Account(fmt.Sprintf("%016x", 600)), 600, frank.Bytes())
	if part, ok := h.CharacterPart(600, 1); !ok || string(part[1:6]) != "Frank" {
		t.Fatalf("saved part: %q %v", part, ok)
	}
	if _, ok := h.CharacterPart(999, 0); ok {
		t.Fatal("unknown character")
	}
	names := h.Names([]game.CharacterID{100, 999, 600})
	if len(names) != 2 || names[0].Name[:5] != "Alice" || names[1] != (Name{600, "Frank"}) {
		t.Fatalf("names: %+v", names)
	}
	h.SetPatrol(a, false)
	if _, ch, _ := h.st.Lookup(100); !ch.NoPatrol {
		t.Fatal("patrol choice not saved")
	}

	// Play records: the statistics the account saved.
	h.st.SavePlayRecord(a.Account, []byte(`{"playRecord":{"tpqClearCount":3}}`), 0)
	if rec, ok := h.PlayRecord(100); !ok || rec.ID != 100 || rec.TpqClear != 3 {
		t.Fatalf("play record: %+v %v", rec, ok)
	}
	if _, ok := h.PlayRecord(999); ok {
		t.Fatal("play record of an unknown character")
	}
}

func TestGiftsAndFavorites(t *testing.T) {
	h := newHall(t)
	a, b := h.join(100, 1), h.join(200, 1)
	h.st.Update(b.Account, func(u *store.User) { u.Characters["1"] = &store.Character{ID: 202} })
	item := game.Item{Type: 3, ID: 7}
	for _, it := range []struct {
		to    game.CharacterID
		count uint8
	}{{100, 1}, {999, 1}, {200, 0}} {
		if ok, _ := h.SendGift(a, it.to, item, it.count); ok {
			t.Fatalf("gift %+v sent", it)
		}
	}
	ok, ns := h.SendGift(a, 202, item, 2)
	same(t, "the account is told, whichever character it plays", to(ns), []string{"200:hall.GiftArrived"})
	gifts, system := h.GiftBoxes(b)
	if !ok || len(gifts) != 1 || len(system) != 0 || gifts[0].From != 100 {
		t.Fatalf("box: %+v %+v", gifts, system)
	}
	if _, ok := h.TakeGift(a, gifts[0].ID); ok {
		t.Fatal("taken by the sender")
	}
	if g, ok := h.TakeGift(b, gifts[0].ID); !ok || g.Count != 2 {
		t.Fatalf("take: %+v", g)
	}
	sent, _ := h.GiftHistory(a)
	if len(sent) != 1 || sent[0].Character != 202 {
		t.Fatalf("history: %+v", sent)
	}
	id, accounts := h.st.SendSystemGift(b.Account, game.Item{Type: 4, ID: 5}, 1, h.now)
	same(t, "system gift", to(h.NotifyGift([]game.Account{accounts[0], "nobody"})), []string{"200:hall.GiftArrived"})
	if _, ok := h.TakeGift(b, id); !ok {
		t.Fatal("system gift not taken")
	}

	if h.AddFavorite(a, 999) || h.AddFavorite(a, 100) || !h.AddFavorite(a, 200) {
		t.Fatal("AddFavorite")
	}
	// A favorite gives the account of its player: only for a player met in
	// the Hall (200) or one gifts were exchanged with (202), never for a
	// character known by its id alone.
	h.join(300, 2)
	h.account(400, "Away")
	if h.AddFavorite(a, 300) || h.AddFavorite(a, 400) {
		t.Fatal("a character never met became a favorite")
	}
	if _, ok := h.AccountOf(a, 300); ok {
		t.Fatal("account of a character never met")
	}
	if !h.AddFavorite(a, 202) {
		t.Fatal("a player gifts were exchanged with refused")
	}
	h.RemoveFavorite(a, 202)
	c := h.join(400, 1) // now they meet
	if !h.AddFavorite(a, 400) || !h.AddFavorite(c, 100) {
		t.Fatal("a player of the Hall refused")
	}
	h.RemoveFavorite(a, 400)
	if f := h.Favorites(a); len(f) != 1 || f[0].ID != 200 {
		t.Fatalf("favorites: %+v", f)
	}
	if !h.RemoveFavorite(a, 200) || len(h.Favorites(a)) != 0 {
		t.Fatal("RemoveFavorite")
	}
}

func TestPositions(t *testing.T) {
	h := newHall(t)
	w, _ := h.Walk(1, 1, nil)
	near := func(id game.CharacterID, x, z int32, flags uint8) *Walker {
		o, _ := h.Walk(id, 1, nil)
		h.Move(o, &Avatar{ID: 999, X: x, Z: z, Flags: flags}, true)
		return o
	}
	b := near(20, 120, 100, 0)
	near(10, 130, 100, 0)
	near(30, 101, 101, avatarHidden)
	near(40, 0, 0, 0)
	other, _ := h.Walk(50, 2, nil)
	h.Move(other, &Avatar{X: 100, Z: 100}, true)
	h.Move(w, &Avatar{X: 100, Z: 100}, false)
	if self, others := h.View(w, 0); self.ID != 1 || others != nil {
		t.Fatalf("before entering the Hall: %+v %v", self, others)
	}
	h.Move(w, nil, true)
	_, others := h.View(w, 0)
	if len(others) != 2 || others[0].ID != 10 || others[1].ID != 20 || others[0].Flags != avatarPresent {
		t.Fatalf("by id, present, without the hidden ones: %+v", others)
	}
	if ws := h.Walkers(w); len(ws) != 4 {
		t.Fatalf("walkers: %d", len(ws))
	}
	h.StopWalking(b)

	// A character walks once: a second connection takes the place of the
	// first, in its Hall or in another one.
	if h.Walking(1) != 4 || h.Walking(2) != 1 || !h.IsWalking(10) || h.IsWalking(20) {
		t.Fatalf("walking: %d %d", h.Walking(1), h.Walking(2))
	}
	again, replaced := h.Walk(10, 1, nil)
	if replaced == nil || replaced.ID != 10 || h.Walking(1) != 4 {
		t.Fatalf("second connection of a character: %v, %d walking", replaced, h.Walking(1))
	}
	h.StopWalking(replaced) // its connection closes later: nothing changes
	if !h.IsWalking(10) || h.Walking(1) != 4 {
		t.Fatal("the newer walker left with the older one")
	}
	if moved, replaced := h.Walk(10, 2, nil); replaced != again || h.Walking(1) != 3 || h.Walking(2) != 2 {
		t.Fatalf("moving to another Hall: %d %d", h.Walking(1), h.Walking(2))
	} else {
		h.StopWalking(moved)
	}
	near(10, 130, 100, 0)

	// More than 100: the closest, by id when as close. Avatar 10 is one of
	// them, and the game has it already.
	for i := 0; i < MaxSeen+2; i++ {
		near(game.CharacterID(1000+i), 100+int32(MaxSeen+2-i), 100, 0)
	}
	if _, others := h.View(w, 0); len(others) != MaxSeen-1 || others[0].ID != 1003 || others[MaxSeen-2].ID != 1101 {
		t.Fatalf("closest: %d %d %d", len(others), others[0].ID, others[len(others)-1].ID)
	}
}

// TestPositionsNews: an answer carries what the game does not have yet.
func TestPositionsNews(t *testing.T) {
	const area1, area2 = 1 << 24, 2 << 24
	h := newHall(t)
	w, _ := h.Walk(1, 1, nil)
	h.Move(w, &Avatar{X: 100, Y: area1, Z: 100}, true)
	place := func(id game.CharacterID, x, y int32) *Walker {
		o, _ := h.Walk(id, 1, nil)
		h.Move(o, &Avatar{X: x, Y: y, Z: 100}, true)
		return o
	}
	view := func(maxMoving int) []game.CharacterID {
		_, news := h.View(w, maxMoving)
		ids := []game.CharacterID{}
		for _, a := range news {
			ids = append(ids, a.ID)
		}
		return ids
	}
	expect := func(what string, got []game.CharacterID, want ...game.CharacterID) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", what, got, want)
		}
	}

	// Ids that are multiples of remindAfter: the first reminder comes one
	// answer after the avatar, then every remindAfter answers.
	a, b := place(12, 110, area1), place(24, 120, area1)
	place(36, 130, area2)
	expect("answer 1: the avatars of the area are new", view(0), 12, 24)
	expect("answer 2: the spread reminders", view(0), 12, 24)
	expect("answer 3: nothing new", view(0))
	h.Move(b, &Avatar{X: 121, Y: area1, Z: 100}, true)
	expect("answer 4: the one that moved", view(0), 24)
	for n := 5; n <= 13; n++ {
		expect("answers 5 to 13: nothing new", view(0))
	}
	expect("answer 14: the reminder of the one that stands still", view(0), 12)
	expect("answer 15: nothing new", view(0))
	expect("answer 16: the reminder of the other", view(0), 24)

	// Another area: the avatar is given once more, and comes back as new.
	h.Move(a, &Avatar{X: 110, Y: area2, Z: 100}, true)
	_, news := h.View(w, 0)
	if len(news) != 1 || news[0].ID != 12 || news[0].area() != 2 {
		t.Fatalf("an avatar that left the area: %+v", news)
	}
	expect("gone to another area: nothing more", view(0))
	h.Move(a, &Avatar{X: 110, Y: area1, Z: 100}, true)
	expect("back in the area", view(0), 12)

	// The game of w goes to the other area: it is told that the avatars
	// it had are not there, and gets the ones that are.
	h.Move(w, &Avatar{X: 100, Y: area2, Z: 100}, true)
	expect("another area", view(0), 12, 24, 36)
	h.Move(w, &Avatar{X: 100, Y: area1, Z: 100}, true)
	expect("back", view(0), 12, 24, 36)

	// A game whose avatar is hidden, or whose party is in a quest room,
	// forgets the others: it gets them all again afterwards.
	h.Move(w, &Avatar{X: 100, Y: area1, Z: 100, Flags: avatarHidden}, true)
	expect("hidden", view(0))
	h.Move(w, &Avatar{X: 100, Y: area1, Z: 100}, true)
	expect("shown again", view(0), 12, 24)
	if self := h.LookAway(w); self.ID != 1 || self.X != 100 {
		t.Fatalf("LookAway: %+v", self)
	}
	expect("back on the floor", view(0), 12, 24)

	// A hidden avatar and one that left are not given any more.
	h.Move(a, &Avatar{X: 111, Y: area1, Z: 100, Flags: avatarHidden}, true)
	h.StopWalking(b)
	for n := 0; n < 2*forgetAfter; n++ {
		expect("hidden or gone", view(0))
	}
	h.Move(a, &Avatar{X: 111, Y: area1, Z: 100}, true)
	expect("shown again", view(0), 12)
}

// TestPositionsTurns: when too many avatars move at once they take turns,
// the ones whose news are the oldest first.
func TestPositionsTurns(t *testing.T) {
	h := newHall(t)
	w, _ := h.Walk(1, 1, nil)
	h.Move(w, &Avatar{X: 100, Z: 100}, true)
	var crowd []*Walker
	step := func(x int32) {
		for i, o := range crowd {
			h.Move(o, &Avatar{X: x + int32(i), Z: 100}, true)
		}
	}
	for i := 0; i < 30; i++ {
		o, _ := h.Walk(game.CharacterID(remindAfter*(i+1)), 1, nil)
		crowd = append(crowd, o)
	}
	step(200)
	h.View(w, 25) // new
	h.View(w, 25) // the spread reminders
	ids := func(news []Avatar) (first, last game.CharacterID) {
		return news[0].ID, news[len(news)-1].ID
	}
	step(300)
	_, news := h.View(w, 25)
	if first, last := ids(news); len(news) != 25 || first != remindAfter || last != 25*remindAfter {
		t.Fatalf("first turn: %d avatars, %d to %d", len(news), first, last)
	}
	step(400)
	_, news = h.View(w, 25)
	if first, last := ids(news); len(news) != 25 || first != remindAfter || news[19].ID != 20*remindAfter ||
		news[20].ID != 26*remindAfter || last != 30*remindAfter {
		t.Fatalf("second turn: %d avatars, %d to %d: %+v", len(news), first, last, news)
	}
	for _, a := range news {
		if a.X < 400 {
			t.Fatalf("an old position: %+v", a)
		}
	}
	step(500)
	if _, news = h.View(w, 0); len(news) != 30 {
		t.Fatalf("without a limit: %d avatars", len(news))
	}
	// A limit of one: an avatar never waits until the game would remove it.
	waited := map[game.CharacterID]int{}
	for n := 0; n < 5*forgetAfter; n++ {
		step(600 + int32(n))
		_, news = h.View(w, 1)
		for _, o := range crowd {
			waited[o.ID]++
		}
		for _, a := range news {
			waited[a.ID] = 0
		}
		for id, answers := range waited {
			if answers >= remindAfter {
				t.Fatalf("limit of one: avatar %d waited for %d answers", id, answers)
			}
		}
	}
}

// TestPositionsCrowdedAnswer: an answer never carries more than MaxSeen
// avatars, the most a game takes.
func TestPositionsCrowdedAnswer(t *testing.T) {
	const area1, area2 = 1 << 24, 2 << 24
	h := newHall(t)
	w, _ := h.Walk(1, 1, nil)
	h.Move(w, &Avatar{X: 100, Y: area1, Z: 100}, true)
	for i := 0; i < MaxSeen; i++ {
		o, _ := h.Walk(game.CharacterID(1000+i), 1, nil)
		h.Move(o, &Avatar{X: 200, Y: area1, Z: 100}, true)
		o, _ = h.Walk(game.CharacterID(2000+i), 1, nil)
		h.Move(o, &Avatar{X: 200, Y: area2, Z: 100}, true)
	}
	if _, news := h.View(w, 25); len(news) != MaxSeen || news[0].ID != 1000 {
		t.Fatalf("the avatars of the area: %d", len(news))
	}
	h.Move(w, &Avatar{X: 100, Y: area2, Z: 100}, true)
	if _, news := h.View(w, 25); len(news) != MaxSeen || news[0].ID != 2000 {
		t.Fatalf("the avatars of the other area first: %d, from %d", len(news), news[0].ID)
	}
	// Then the avatars that are not there any more, in the room the
	// reminders leave.
	left := 0
	for n := 0; n < 3; n++ {
		_, news := h.View(w, 25)
		if len(news) > MaxSeen {
			t.Fatalf("an answer of %d avatars", len(news))
		}
		for _, a := range news {
			if a.area() == 1 {
				left++
			}
		}
	}
	if left != MaxSeen {
		t.Fatalf("the avatars that are not there any more: %d", left)
	}
}
