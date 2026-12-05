package store

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"xvserver/internal/game"
)

// TestAPIOperations checks the operations of the HTTP API.
func TestAPIOperations(t *testing.T) {
	s, err := Open(t.TempDir() + "/d.json")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const a, b = "000000000000000a", "000000000000000b"

	uid, storage := s.LogIn(a)
	if again, _ := s.LogIn(a); uid != 1 || storage != 0 || again != uid {
		t.Fatalf("log-in: uid %d (then %d), storage %d", uid, again, storage)
	}

	// A slot saved again keeps its Hall record and patrol results.
	race := 3
	s.SaveCharacter(a, 0, 100, "Old", &race)
	s.SetCharacterData(a, 100, []byte{1, 2})
	s.AddPatrol(100, time.Now(), func(t *Training) { t.Wins++ })
	s.SaveCharacter(a, 0, 100, "New", nil)
	_, ch, _ := s.Lookup(100)
	if ch.Name != "New" || ch.Race != 3 || !bytes.Equal(ch.Data, []byte{1, 2}) || ch.Patrol.Wins != 1 {
		t.Fatalf("saved character: %+v", ch)
	}
	s.SaveCharacter(a, 1, 101, "", nil)

	// Play records: by account and by character; the save number is kept
	// when 0 is sent.
	s.SavePlayRecord(a, json.RawMessage(`{"x":1}`), 7)
	s.SavePlayRecord(a, json.RawMessage(`{"x":2}`), 0)
	if _, storage := s.LogIn(a); storage != 7 {
		t.Fatalf("storage id %d", storage)
	}
	if r, ok := s.PlayRecord(a); !ok || string(r) != `{"x":2}` {
		t.Fatalf("play record %s %v", r, ok)
	}
	if r, ok := s.CharacterPlayRecord(101); !ok || string(r) != `{"x":2}` {
		t.Fatalf("play record of a character %s %v", r, ok)
	}
	if _, ok := s.CharacterPlayRecord(999); ok {
		t.Fatal("play record of an unknown character")
	}
	s.LogIn(b)
	if r, ok := s.PlayRecord(b); !ok || len(r) != 0 {
		t.Fatalf("account without a play record: %s %v", r, ok)
	}

	s.SaveCharacter(b, 0, 200, "B", nil)
	s.SaveCharacter(a, 1, 101, "A2", nil)

	// Favorites are a copy. A stranger cannot become one.
	if s.AddFavorite(a, 200, false) {
		t.Fatal("a character never met became a favorite")
	}
	s.AddFavorite(a, 200, true)
	favs := s.Favorites(a)
	favs[0] = 0
	if got := s.Favorites(a); !slices.Equal(got, []game.CharacterID{200}) || s.Favorites("unknown") != nil {
		t.Fatalf("favorites: %v", got)
	}
}
