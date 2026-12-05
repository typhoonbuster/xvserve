package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"xvserver/internal/game"
)

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u := s.Update("0110000100000001", func(u *User) {
		u.StorageID = 7
		u.Characters["0"] = &Character{Slot: 0, ID: 42, Name: "PlayerA"}
	})
	u.StorageID, u.Characters["0"].Name = 8, "changed" // a returned copy never changes the store
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode())
		}
	}
	b, _ := os.ReadFile(path)
	for _, bad := range []string{"ip", "token", "ticket"} {
		if strings.Contains(strings.ToLower(string(b)), `"`+bad) {
			t.Fatalf("data file contains %q: %s", bad, b)
		}
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, ch, ok := s.ByCharacter(42)
	if !ok || got.StorageID != 7 || ch.Slot != 0 || ch.Name != "PlayerA" {
		t.Fatalf("reloaded: %+v %+v", got, ch)
	}
}

// named gives the first character of an account a name: a change to save.
func named(name string) func(*User) {
	return func(u *User) { u.Characters["0"] = &Character{Slot: 0, ID: 42, Name: name} }
}

// TestGiftLimits checks expiry and the box limits.
func TestGiftLimits(t *testing.T) {
	s, err := Open(t.TempDir() + "/d.json")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Update("a", func(u *User) { u.Characters["0"] = &Character{ID: 1} })
	s.Update("b", func(u *User) { u.Characters["0"] = &Character{ID: 2} })
	old := time.Now().Add(-GiftLifetime - time.Hour)
	item := game.Item{Type: 0, ID: 1}
	if _, ok := s.SendGift("a", 1, 2, item, 1, old); !ok {
		t.Fatal("gift refused")
	}
	if g := s.Gifts("b", time.Now()); len(g) != 0 {
		t.Fatalf("expired gift kept: %+v", g)
	}
	// The history of an expired gift goes with it.
	if sent, _ := s.GiftHistory("a", time.Now()); len(sent) != 0 {
		t.Fatalf("old gift history kept: %+v", sent)
	}
	if _, recv := s.GiftHistory("b", time.Now()); len(recv) != 0 {
		t.Fatalf("old gift history kept: %+v", recv)
	}
	if _, ok := s.SendGift("b", 1, 2, item, 1, time.Now()); ok {
		t.Fatal("gift sent with another account's character")
	}
	for i := 0; i < MaxGiftsFrom; i++ {
		if _, ok := s.SendGift("a", 1, 2, item, 1, time.Now()); !ok {
			t.Fatalf("gift %d refused", i)
		}
	}
	if _, ok := s.SendGift("a", 1, 2, item, 1, time.Now()); ok {
		t.Fatal("too many gifts from one player")
	}
	if sent, recv := s.GiftHistory("a", time.Now()); len(sent) != MaxGiftsFrom || len(recv) != 0 {
		t.Fatalf("history: %d sent, %d received", len(sent), len(recv))
	}
}

// TestAdminData checks the account codes, announcements, system gifts and
// known items of the admin page, and that they survive a restart.
func TestAdminData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.Update("000000000000000a", func(u *User) { u.Characters["0"] = &Character{ID: 100, Name: "A", Data: []byte{1}} })
	st.Update("000000000000000b", func(u *User) { u.Characters["0"] = &Character{ID: 200, Name: "B", NoPatrol: true, Data: []byte{1}} })

	code := st.Code("000000000000000a")
	if len(code) != 9 || code[4] != '-' || strings.Contains(code, "000000000000000a") || code == st.Code("000000000000000b") {
		t.Fatalf("code %q", code)
	}
	if acc, ok := st.AccountByCode(strings.ToLower(code)); !ok || acc != "000000000000000a" {
		t.Fatalf("code lookup: %q %v", acc, ok)
	}
	if acc := st.Accounts(); len(acc) != 2 || acc[0].Names[0] != "A" {
		t.Fatalf("accounts: %+v", acc)
	}
	if lent := st.LentAvatars(); len(lent) != 1 || lent[0].Name != "A" || lent[0].Code != code {
		t.Fatalf("lent avatars: %+v", lent)
	}

	n1, _ := st.AddNews("One", "first", now)
	n2, _ := st.AddNews("Two", "second", now)
	if news := st.News(); len(news) != 2 || news[0].ID != n2.ID {
		t.Fatalf("news: %+v", news)
	}
	if !st.DeleteNews(n1.ID) || st.DeleteNews(n1.ID) {
		t.Fatal("delete news")
	}

	if _, ok := st.SendGift("000000000000000a", 100, 200, game.Item{Type: 3, ID: 9}, 1, now); !ok {
		t.Fatal("gift refused")
	}
	if items := st.GiftItems(); len(items) != 1 || items[0] != (game.Item{Type: 3, ID: 9}) {
		t.Fatalf("items: %+v", items)
	}
	id, to := st.SendSystemGift("", game.Item{Type: 1, ID: 2}, 3, now)
	if len(to) != 2 {
		t.Fatalf("system gift reached %v", to)
	}
	if b := st.SystemGiftBatches(now); len(b) != 1 || b[0].ID != id || b[0].Waiting != 2 {
		t.Fatalf("batches: %+v", b)
	}
	if _, ok := st.PickUpSystemGift("000000000000000a", id, now); !ok {
		t.Fatal("system gift pick-up")
	}
	if _, ok := st.PickUpGift("000000000000000b", id, now); ok {
		t.Fatal("system gift taken from the user box")
	}
	if b := st.SystemGiftBatches(now); len(b) != 1 || b[0].Waiting != 1 {
		t.Fatalf("batches after pick-up: %+v", b)
	}
	if g := st.SystemGifts("000000000000000b", now.Add(GiftLifetime+time.Hour)); len(g) != 0 {
		t.Fatal("system gift does not expire")
	}
	st.Close()

	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.Code("000000000000000a") != code {
		t.Fatal("codes change after a restart")
	}
	if len(st.News()) != 1 || len(st.GiftItems()) != 1 || st.CancelSystemGift(id) != 0 {
		t.Fatal("admin data not saved")
	}
}

// TestSaveFailure checks that changes are not lost when the file cannot be
// written (disk full, directory gone...): they are saved when it works
// again, and the last good file stays whole meanwhile.
func TestSaveFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a directory that cannot be written")
	}
	dir := filepath.Join(t.TempDir(), "data")
	os.Mkdir(dir, 0o700)
	path := filepath.Join(dir, "data.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Update("0110000100000001", named("Saved"))
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	s.Update("0110000100000001", named("Changed"))
	if err := s.Flush(); err == nil {
		t.Fatal("no error from a file that cannot be written")
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "Saved") {
		t.Fatalf("the last good file was damaged: %s", b)
	}
	os.Chmod(dir, 0o700)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "Changed") {
		t.Fatalf("the change was lost: %s", b)
	}
}

// TestBackup checks the copy kept of the file as it was at the start.
func TestBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Update("0110000100000001", named("Before"))
	s.Close()
	if _, err := os.Stat(path + ".bak"); err == nil {
		t.Fatal("backup of a file that did not exist")
	}
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	s.Update("0110000100000001", named("After"))
	s.Close()
	bak, _ := os.ReadFile(path + ".bak")
	now, _ := os.ReadFile(path)
	if !strings.Contains(string(bak), "Before") || strings.Contains(string(bak), "After") || !strings.Contains(string(now), "After") {
		t.Fatalf("backup: %s\nfile: %s", bak, now)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path + ".bak"); fi.Mode().Perm() != 0o600 {
			t.Fatalf("backup mode %v", fi.Mode())
		}
	}
}

// TestLogInKeepsFile checks that a log-in of a known account changes
// nothing to save.
func TestLogInKeepsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	uid, _ := s.LogIn("0110000100000001")
	s.Flush()
	s.mu.Lock()
	dirty := s.dirty
	s.mu.Unlock()
	if again, _ := s.LogIn("0110000100000001"); again != uid || dirty {
		t.Fatalf("uid %d then %d, dirty %v", uid, again, dirty)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirty {
		t.Fatal("a log-in of a known account marks the file as changed")
	}
}
