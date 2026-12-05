package api

import (
	"bytes"
	"encoding/binary"
	"testing"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// TestPatrol walks an avatar lent to another player: hired, reported, thanked,
// its data and account looked up, then the rewards collected by its owner.
func TestPatrol(t *testing.T) {
	st := openStore(t)
	lent := bytes.Repeat([]byte{7}, game.RecordSize)
	for _, u := range []struct {
		account game.Account
		id      game.CharacterID
		data    []byte
	}{{"000000000000000a", 100, nil}, {"000000000000000b", 200, lent}, {"000000000000000c", 300, nil}} {
		st.Update(u.account, func(x *store.User) {
			x.Characters["0"] = &store.Character{ID: u.id, Name: "Helper", Data: u.data}
		})
	}
	reg := session.NewRegistry()
	s := New(Config{PatrolRewards: DefaultPatrolRewards}, st, reg, fakePresence{})
	sessA := reg.Login("000000000000000a", 1, "eu")
	reg.Update(sessA, func(x *session.Session) { x.Character = 100 })
	sessB := reg.Login("000000000000000b", 2, "eu")
	a := func(methodPath, body string) []byte { _, b := apiCall(t, s, sessA, methodPath, body); return b }
	le := binary.LittleEndian

	if d := unframe(t, a("GET hire_helpers/3/0", "")); len(d) != 10 || le.Uint16(d) != 1 || le.Uint64(d[2:]) != 200 {
		t.Fatalf("hire_helpers: %x", d)
	}
	// Reported and thanked once each; unknown partners are ignored.
	for i := 0; i < 2; i++ {
		a("POST report_win_result", `{"helpers":[200,999],"purpose":0}`)
		a("GET thank_you_friend/200", "")
	}
	a("GET thank_you_friend/300", "") // not hired
	_, ch, _ := st.Lookup(200)
	if p := ch.Patrol; p.Battles != 1 || p.Wins != 1 || p.Thanks != 1 {
		t.Fatalf("patrol: %+v", p)
	}
	if _, c, _ := st.Lookup(300); !c.Patrol.Empty() {
		t.Fatalf("thanked without a hire: %+v", c.Patrol)
	}

	if d := unframe(t, a("POST get_character_information", `{"ids":[200,999],"part":0}`)); len(d) != 2+8+game.RecordSize || le.Uint16(d) != 1 || !bytes.Equal(d[10:], lent) {
		t.Fatalf("get_character_information: %x", d)
	}
	if d := unframe(t, a("POST get_character_names", `{"ids":[200]}`)); len(d) != 2+24 || string(bytes.TrimRight(d[10:], "\x00")) != "Helper" {
		t.Fatalf("get_character_names: %x", d)
	}
	// The account is only given for partners (and favorites).
	if d := unframe(t, a("POST get_character_owner_information", `{"ids":[200,300]}`)); le.Uint16(d) != 1 || string(d[10:26]) != "000000000000000b" {
		t.Fatalf("get_character_owner_information: %x", d)
	}

	// The owner collects the rewards, then they are cleared.
	training := func() map[string]any {
		_, b := apiCall(t, s, sessB, "GET get_training_result/0", "")
		bonus, _ := object(t, b)["bonus"].(map[string]any)
		return bonus
	}
	bonus := training()
	r := DefaultPatrolRewards
	if bonus == nil || bonus["exp"] != float64(r.ExpPerMatch+r.ExpPerWin) || bonus["zeny"] != float64(r.ZenyPerMatch+r.ZenyPerWin+r.ZenyPerThanks) ||
		bonus["totalBattleCount"] != 1.0 || bonus["totalWinCount"] != 1.0 || bonus["thankYouCount"] != 1.0 || bonus["time"].(float64) <= 0 {
		t.Fatalf("get_training_result: %v", bonus)
	}
	apiCall(t, s, sessB, "GET clear_training_result/0", "")
	if bonus := training(); bonus != nil {
		t.Fatalf("after clear: %v", bonus)
	}

	// An avatar whose owner did not stay on patrol is not lent.
	st.SetPatrol("000000000000000b", 200, false)
	if d := unframe(t, a("GET hire_casts/0/2/1", "")); !bytes.Equal(d, []byte{0, 0, 0, 0}) {
		t.Fatalf("hire_casts: %x", d)
	}
}

// TestUpdateCharacterKeepsAvatar checks that updatecharacter (sent at every
// log-in) keeps the lent avatar and its patrol results.
func TestUpdateCharacterKeepsAvatar(t *testing.T) {
	st := openStore(t)
	reg := session.NewRegistry()
	s := New(Config{}, st, reg, fakePresence{})
	id := characterFor(9, 0)
	lent := bytes.Repeat([]byte{3}, game.RecordSize)
	st.Update("000000000000000d", func(u *store.User) {
		u.Characters["0"] = &store.Character{ID: id, Name: "Old", Data: lent, Patrol: store.Training{Since: 1, Wins: 2}}
	})
	sess := reg.Login("000000000000000d", 9, "eu")
	if code, b := apiCall(t, s, sess, "POST updatecharacter/0", `{"renew":true,"data":{"basic":{"id":2,"name":"New"}}}`); code != 200 {
		t.Fatalf("updatecharacter: %d %s", code, b)
	}
	_, ch, _ := st.Lookup(id)
	if ch.Name != "New" || ch.Race != 2 || !bytes.Equal(ch.Data, lent) || ch.Patrol.Wins != 2 {
		t.Fatalf("character: %+v", ch)
	}
}
