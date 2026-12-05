package api

import (
	"encoding/binary"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
	"xvserver/internal/wire"
)

// TestSoloOnline checks the favorites and gifts answered over HTTP when
// the game is connected without entering the Hall.
func TestSoloOnline(t *testing.T) {
	st := openStore(t)
	st.Update("000000000000000a", func(u *store.User) { u.Characters["0"] = &store.Character{ID: 100, Name: "A"} })
	st.Update("000000000000000b", func(u *store.User) { u.Characters["0"] = &store.Character{ID: 200, Name: "Friend", Race: 3} })
	reg := session.NewRegistry()
	s := New(Config{}, st, reg, fakePresence{})
	sess := reg.Login("000000000000000a", 1, "eu")
	a := func(methodPath, body string) (int, []byte) { return apiCall(t, s, sess, methodPath, body) }
	data := func(methodPath string) []byte { _, b := a(methodPath, ""); return unframe(t, b) }
	le := binary.LittleEndian

	// The favorite list must be binary even when empty.
	if d := data("GET get_favorite_list"); len(d) != 2 || le.Uint16(d) != 0 {
		t.Fatalf("empty favorites: %x", d)
	}
	if code, _ := a("POST append_to_favorite_list", `{"favorites":[999]}`); code == 200 {
		t.Fatal("unknown favorite accepted")
	}
	// A favorite gives the account of its player: a character known by its
	// id alone is refused. The city shows B as a lent avatar: then it can
	// become a favorite.
	owner := func() []byte {
		_, b := a("POST get_character_owner_information", `{"ids":[200]}`)
		return unframe(t, b)
	}
	if code, _ := a("POST append_to_favorite_list", `{"favorites":[200]}`); code == 200 {
		t.Fatal("a character never met became a favorite")
	}
	if d := owner(); le.Uint16(d) != 0 {
		t.Fatalf("account of a stranger given: %x", d)
	}
	st.SetCharacterData("000000000000000b", 200, make([]byte, game.RecordSize))
	if d := data("GET pickup_characters/5"); le.Uint16(d) != 1 {
		t.Fatalf("lent avatars shown: %x", d)
	}
	if code, b := a("POST append_to_favorite_list", "{\n\t\"favorites\":[200]\n}"); code != 200 {
		t.Fatalf("favorite refused: %s", b)
	}
	if d := owner(); le.Uint16(d) != 1 || string(d[10:26]) != "000000000000000b" {
		t.Fatalf("account of a favorite: %x", d)
	}
	want := wire.Marshal(favoriteList{[]game.FavoriteEntry{store.Character{ID: 200, Name: "Friend", Race: 3}.Favorite()}})
	if d := data("GET get_favorite_list"); string(d) != string(want) {
		t.Fatalf("favorites: %x, want %x", d, want)
	}
	a("POST remove_from_favorite_list", `{"favorites":[200]}`)
	if le.Uint16(data("GET get_favorite_list")) != 0 {
		t.Fatal("favorite not removed")
	}
	if d := data("GET get_player_history"); len(d) != 2 {
		t.Fatalf("player history: %x", d)
	}

	// Gifts: a gift from B, then the box, the pick-up and the history.
	g, ok := st.SendGift("000000000000000b", 200, 100, game.Item{Type: 1, ID: 42}, 1, time.Now())
	if !ok {
		t.Fatal("gift refused")
	}
	if d := data("GET get_item_box_status"); d[0] != 1 || d[1] != 0 {
		t.Fatalf("box status: %x", d)
	}
	if d := data("GET get_item_box_detail"); len(d) != 2+giftSize+2+8 || le.Uint16(d) != 1 {
		t.Fatalf("box: %x", d)
	}
	id := strconv.FormatUint(g.ID, 10)
	if code, _ := a("GET pick_up_system_gift/"+id, ""); code == 200 {
		t.Fatal("user gift picked up as a system gift")
	}
	if d := data("GET pick_up_user_gift/" + id); len(d) != giftSize || le.Uint16(d[33:]) != 42 {
		t.Fatalf("pick-up: %x", d)
	}
	if code, _ := a("GET pick_up_user_gift/"+id, ""); code == 200 {
		t.Fatal("gift picked up twice")
	}
	if d := data("GET get_gift_reception_history"); le.Uint16(d) != 1 || le.Uint64(d[2:]) != 200 {
		t.Fatalf("reception history: %x", d)
	}

	// A system gift (admin page) goes to the second list, sender 0.
	sid, to := st.SendSystemGift("000000000000000a", game.Item{Type: 2, ID: 7}, 3, time.Now())
	if len(to) != 1 {
		t.Fatal("system gift not sent")
	}
	if d := data("GET get_item_box_status"); d[0] != 0 || d[1] != 1 {
		t.Fatalf("box status with a system gift: %x", d)
	}
	d := data("GET get_item_box_detail")
	if len(d) != 2+2+giftSize+8 || le.Uint16(d) != 0 || le.Uint16(d[2:]) != 1 || le.Uint64(d[4+24:]) != 0 {
		t.Fatalf("box with a system gift: %x", d)
	}
	if d := data("GET pick_up_system_gift/" + strconv.FormatUint(sid, 10)); d[32] != 2 || le.Uint16(d[33:]) != 7 || d[35] != 3 {
		t.Fatalf("system gift pick-up: %x", d)
	}
}

// TestInformation checks that news dates are JSON numbers in milliseconds
// (the game rejects the whole list otherwise, and divides them by 1000) and
// that announcements come first.
func TestInformation(t *testing.T) {
	st := openStore(t)
	reg := session.NewRegistry()
	s := New(Config{Info: []Information{
		{Title: "Open", Message: "m", BeginAt: "2015-01-01 00:00:00", EndAt: "2099-12-31 23:59:59"},
		{Title: "Over", Message: "m", BeginAt: "2015-01-01 00:00:00", EndAt: "2016-01-01 00:00:00"},
	}}, st, reg, fakePresence{})
	published := time.Now()
	st.AddNews("Admin", "hello", published)
	_, b := apiCall(t, s, reg.Login("000000000000000a", 1, "eu"), "GET get_information", "")
	var got struct {
		Information []map[string]any `json:"information"`
	}
	json.Unmarshal(b, &got)
	if len(got.Information) != 2 || got.Information[0]["title"] != "Admin" || got.Information[1]["title"] != "Open" {
		t.Fatalf("news: %s", b)
	}
	for _, n := range got.Information {
		if _, ok := n["begin_at"].(float64); !ok {
			t.Fatalf("begin_at is not a number: %s", b)
		}
		if _, ok := n["end_at"].(float64); !ok {
			t.Fatalf("end_at is not a number: %s", b)
		}
	}
	ms := func(n map[string]any, k string) int64 { return int64(n[k].(float64)) }
	if got, want := ms(got.Information[0], "begin_at"), published.Unix()*1000; got != want {
		t.Errorf("announcement begin_at %d, want %d (milliseconds)", got, want)
	}
	if got, want := ms(got.Information[1], "begin_at"), time.Date(2015, 1, 1, 0, 0, 0, 0, time.Local).UnixMilli(); got != want {
		t.Errorf("news begin_at %d, want %d (milliseconds)", got, want)
	}
	if got, want := ms(got.Information[1], "end_at"), time.Date(2099, 12, 31, 23, 59, 59, 0, time.Local).UnixMilli(); got != want {
		t.Errorf("news end_at %d, want %d (milliseconds)", got, want)
	}
}

// TestEndpointOf checks that unknown requests are logged without ids.
func TestEndpointOf(t *testing.T) {
	got := endpointOf("/BirdLoginServer/get_new_thing/1099511628288/0/e8988205")
	if want := "/BirdLoginServer/get_new_thing/*/*/*"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// TestSystemMessage: with no message, the date must be 0, or the game would
// show an empty message each time it asks.
func TestSystemMessage(t *testing.T) {
	reg := session.NewRegistry()
	s := New(Config{}, nil, reg, fakePresence{})
	_, b := apiCall(t, s, reg.Login("000000000000000a", 1, "eu"), "GET get_system_message/0", "")
	var got struct {
		Message *string  `json:"message"`
		Date    *float64 `json:"date"`
	}
	if json.Unmarshal(b, &got) != nil || got.Message == nil || *got.Message != "" || got.Date == nil || *got.Date != 0 {
		t.Fatalf("system message: %s", b)
	}
}

// giftSize is the size of a gift as the game lists it.
var giftSize = len(wire.Marshal(game.GiftEntry{}))
