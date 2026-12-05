package store

import (
	"encoding/json"
	"slices"
	"strconv"

	"xvserver/internal/game"
)

// Operations of the HTTP API (internal/api).

// LogIn returns the account number and the save number of an account,
// created at its first log-in.
func (s *Store) LogIn(acc game.Account) (uid, storageID uint64) {
	u := s.Update(acc, nil)
	return u.UID, u.StorageID
}

// SaveCharacter saves the name and, when given, the race of a save slot of
// an account. The slot is updated in place: it also holds the avatar lent to
// other players and its patrol results.
func (s *Store) SaveCharacter(acc game.Account, slot int, id game.CharacterID, name string, race *int) {
	s.Update(acc, func(u *User) {
		key := strconv.Itoa(slot)
		ch := u.Characters[key]
		if ch == nil || ch.ID != id {
			ch = &Character{Slot: slot, ID: id}
			u.Characters[key] = ch
		}
		ch.Name = name
		if race != nil {
			ch.Race = *race
		}
	})
}

// SavePlayRecord keeps the play record of an account, and its save number
// unless it is 0.
func (s *Store) SavePlayRecord(acc game.Account, record json.RawMessage, storageID uint64) {
	s.Update(acc, func(u *User) {
		u.PlayRecord = record
		if storageID != 0 {
			u.StorageID = storageID
		}
	})
}

// PlayRecord returns the play record of an account (empty when it has
// none), if the account is known.
func (s *Store) PlayRecord(acc game.Account) (json.RawMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.st.Users[acc]
	if !ok {
		return nil, false
	}
	return slices.Clone(u.PlayRecord), true
}

// CharacterPlayRecord returns the play record of the account owning
// character id (empty when it has none), if the character is known.
func (s *Store) CharacterPlayRecord(id game.CharacterID) (json.RawMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, _ := s.character(id)
	if u == nil {
		return nil, false
	}
	return slices.Clone(u.PlayRecord), true
}

// Favorites returns the favorite characters of an account.
func (s *Store) Favorites(acc game.Account) []game.CharacterID {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.st.Users[acc]; ok {
		return slices.Clone(u.Favorites)
	}
	return nil
}
