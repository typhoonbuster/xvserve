package api

import (
	"bytes"
	"math"
	"slices"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// TestPatrolRules: partners counted once per hire, only by the player they
// were given to, for a limited time.
func TestPatrolRules(t *testing.T) {
	st := openStore(t)
	st.SaveCharacter("000000000000000b", 0, 200, "Helper", nil)
	st.SetCharacterData("000000000000000b", 200, bytes.Repeat([]byte{7}, game.RecordSize))
	now := goldenTime
	p := &patrol{store: st, rewards: DefaultPatrolRewards, now: func() time.Time { return now }}
	me := session.Session{Account: "000000000000000a", UID: 1}
	other := session.Session{Account: "000000000000000c", UID: 3}

	if got := p.hire(me, 0, hireQuest); !slices.Equal(got, []game.CharacterID{200}) {
		t.Fatalf("hire: %v", got)
	}
	p.won(other, []game.CharacterID{200})   // not its partner
	p.won(me, []game.CharacterID{200, 200}) // once
	p.thank(me, 200)
	p.thank(me, 200)
	if !p.isPartner(me, 200) || p.isPartner(other, 200) {
		t.Fatal("partners")
	}
	_, ch, _ := st.Lookup(200)
	if tr := ch.Patrol; tr.Quests != 1 || tr.Successes != 1 || tr.Thanks != 1 || tr.Since != now.UnixMilli() {
		t.Fatalf("patrol: %+v", tr)
	}

	// Avatars shown in the solo city count nothing, even when won with.
	if shown := p.show(other, 5); len(shown) != 1 || shown[0].ID != 200 || shown[0].Account != "000000000000000b" {
		t.Fatalf("shown: %+v", shown)
	}
	p.won(other, []game.CharacterID{200})
	if _, ch, _ := st.Lookup(200); ch.Patrol.Quests != 1 || ch.Patrol.Successes != 1 {
		t.Fatalf("a shown avatar counted: %+v", ch.Patrol)
	}

	now = now.Add(hireTTL + time.Minute)
	if p.isPartner(me, 200) {
		t.Fatal("a hire older than its time")
	}
	if b := p.result("000000000000000b", 0); b == nil || b.TotalQuestCount != 1 || b.TotalSuccessCount != 1 || b.ThankYouCount != 1 {
		t.Fatalf("result: %+v", b)
	}
	p.collect("000000000000000b", 0)
	if b := p.result("000000000000000b", 0); b != nil {
		t.Fatalf("result after collection: %+v", b)
	}
}

// TestHireInterval: asking for the same partner again and again counts
// once; a battle or a quest lasts longer than hireInterval.
func TestHireInterval(t *testing.T) {
	st := openStore(t)
	st.SaveCharacter("000000000000000b", 0, 200, "Helper", nil)
	st.SetCharacterData("000000000000000b", 200, bytes.Repeat([]byte{7}, game.RecordSize))
	now := goldenTime
	p := &patrol{store: st, rewards: DefaultPatrolRewards, now: func() time.Time { return now }}
	me := session.Session{Account: "000000000000000a", UID: 1}
	other := session.Session{Account: "000000000000000c", UID: 3}
	patrol := func() store.Training { _, ch, _ := st.Lookup(200); return ch.Patrol }

	for i := 0; i < 5; i++ {
		if got := p.hire(me, 1, hireQuest); !slices.Equal(got, []game.CharacterID{200}) {
			t.Fatalf("the partner is still given: %v", got)
		}
		p.hire(me, 1, hireBattle)
	}
	if tr := patrol(); tr.Quests != 1 || tr.Battles != 0 {
		t.Fatalf("hires at once counted: %+v", tr)
	}
	p.hire(other, 1, hireBattle) // another player: its own hire
	if tr := patrol(); tr.Quests != 1 || tr.Battles != 1 {
		t.Fatalf("hire by another player: %+v", tr)
	}
	now = now.Add(hireInterval)
	p.hire(me, 1, hireBattle)
	if tr := patrol(); tr.Quests != 1 || tr.Battles != 2 {
		t.Fatalf("a later hire not counted: %+v", tr)
	}
}

// TestPatrolRewards: the rewards of a patrol.
func TestPatrolRewards(t *testing.T) {
	r := PatrolRewards{ExpPerMatch: 10, ZenyPerMatch: 20, ExpPerWin: 30, ZenyPerWin: 40, ZenyPerThanks: 50}
	b := bonusOf(store.Training{Since: 5, Battles: 2, Quests: 1, Wins: 1, Successes: 1, Thanks: 3}, r, goldenTime)
	if b.Exp != 3*10+2*30 || b.Zeny != 3*20+2*40+3*50 || b.Time != 5 || b.TotalBattleCount != 2 ||
		b.TotalQuestCount != 1 || b.TotalWinCount != 1 || b.TotalSuccessCount != 1 || b.ThankYouCount != 3 {
		t.Fatalf("bonus: %+v", b)
	}
	// Without a start time: now. Amounts and counts within what the game reads.
	b = bonusOf(store.Training{Battles: 70000, Thanks: 1}, PatrolRewards{ExpPerMatch: 1 << 20, ZenyPerThanks: -5}, goldenTime)
	if b.Time != goldenTime.UnixMilli() || b.TotalBattleCount != math.MaxUint16 || b.Exp != math.MaxInt32 || b.Zeny != 0 {
		t.Fatalf("bounded bonus: %+v", b)
	}
}

// TestCheckGift: the items a gift may hold.
func TestCheckGift(t *testing.T) {
	for _, c := range []struct {
		typ, item, count int
		ok               bool
	}{
		{1, 42, 1, true}, {255, 65535, 255, true}, {0, 0, 1, true},
		{-1, 42, 1, false}, {256, 42, 1, false}, {1, -1, 1, false}, {1, 65536, 1, false},
		{1, 42, 0, false}, {1, 42, 256, false},
	} {
		item, count, ok := checkGift(c.typ, c.item, c.count)
		if ok != c.ok || (ok && (item != (game.Item{Type: uint8(c.typ), ID: uint16(c.item)}) || count != uint8(c.count))) {
			t.Errorf("checkGift(%d, %d, %d) = %+v %d %v", c.typ, c.item, c.count, item, count, ok)
		}
	}
}

// TestNewsAt: announcements first, as they are, then the news of the
// configuration open now, dates in milliseconds.
func TestNewsAt(t *testing.T) {
	now := goldenTime
	notices := []store.Notice{{Title: "Second", At: now.Add(-time.Hour).Unix()}, {Title: "First", At: now.Add(-48 * time.Hour).Unix()}}
	config := []Information{
		{Title: "Open", Type: 1, BeginAt: "2015-01-01 00:00:00"},
		{Title: "Over", EndAt: "2016-01-01"},
		{Title: "Future", BeginAt: "2027-01-01T00:00:00Z"},
	}
	got := newsAt(now, notices, config)
	var titles []string
	for _, n := range got {
		titles = append(titles, n.Title)
	}
	if !slices.Equal(titles, []string{"Second", "First", "Open"}) {
		t.Fatalf("news: %v", titles)
	}
	if got[0].BeginAt != now.Add(-time.Hour).Unix()*1000 || got[0].EndAt != newsEnd.UnixMilli() {
		t.Fatalf("announcement dates: %+v", got[0])
	}
	if got[2].Type != 1 || got[2].BeginAt != time.Date(2015, 1, 1, 0, 0, 0, 0, time.Local).UnixMilli() || got[2].EndAt != newsEnd.UnixMilli() {
		t.Fatalf("news dates: %+v", got[2])
	}
	if len(newsAt(now, nil, nil)) != 0 || newsAt(now, nil, nil) == nil {
		t.Fatal("no news must be an empty list")
	}
}

// TestCheckAccount: the account of a log-in, with or without Steam tickets.
func TestCheckAccount(t *testing.T) {
	s := New(Config{RequireSteamTicket: true}, nil, session.NewRegistry(), &fakeHall{})
	s.steamKey, s.now = &goldenKey().PublicKey, func() time.Time { return goldenTime }
	alice, bob := players["alice"], players["bob"]
	valid := ticket(alice, SteamAppID, goldenTime.Add(time.Hour))
	if err := s.checkAccount(authorizeRequest{Account: alice, Ticket: valid}); err != nil {
		t.Fatal(err)
	}
	for _, req := range []authorizeRequest{
		{Account: bob, Ticket: valid},         // another account's ticket
		{Account: alice},                      // no ticket
		{Account: "../../etc", Ticket: valid}, // not a Steam id
	} {
		if err := s.checkAccount(req); err == nil {
			t.Errorf("log-in accepted: %+v", req.Account)
		}
	}
	s.cfg.RequireSteamTicket = false
	if err := s.checkAccount(authorizeRequest{Account: alice}); err != nil {
		t.Fatalf("without tickets: %v", err)
	}
	if err := s.checkAccount(authorizeRequest{Account: "x"}); err == nil {
		t.Fatal("invalid username accepted without tickets")
	}
}
