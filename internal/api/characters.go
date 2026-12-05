package api

import (
	"fmt"
	"slices"
	"strings"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// Characters.
//
// updatecharacter saves the name and the race of a save slot, shown to
// other players. The full appearance is published on the Hall servers,
// which keep its last record for the auto patrol.
//
// The game asks for other players' characters by id ({"ids":[cid,...]}),
// and gets binary lists of the known ones. A character's account is only
// given for the partners the player was given and for its favorites
// (players met in the Hall get it from the Hall servers).

// Limits of the characters.
const (
	maxSlot  = 15 // save slots: 0 to 15
	nameSize = 19 // bytes of a name the game shows
	maxIDs   = 32 // ids of one request for characters
)

// validSlot reports whether slot is one of the game's save slots.
func validSlot(slot int) bool { return slot >= 0 && slot <= maxSlot }

// shownName cuts a character name to the bytes the game shows, without the
// control characters a name cannot hold.
func shownName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, name)
	b := []byte(name)
	return string(b[:min(len(b), nameSize)])
}

// raceOf returns the race an updatecharacter body gives, if it is one of
// the game's.
func raceOf(race *int) *int {
	if race == nil || *race < 0 || *race >= game.UnknownRace {
		return nil
	}
	return race
}

// characterUpdate is the part of an updatecharacter body the server keeps.
type characterUpdate struct {
	Data struct {
		Basic struct {
			ID   *int   `json:"id"` // the race
			Name string `json:"name"`
		} `json:"basic"`
	} `json:"data"`
}

// updateCharacter: updatecharacter/<slot>, the name and the race of the
// slot, which becomes the session's character.
func (s *Server) updateCharacter(c *ctx) (any, error) {
	slot := c.number("slot")
	if !validSlot(slot) {
		return nil, fmt.Errorf("bad slot")
	}
	var req characterUpdate
	c.decode(&req) // a body that cannot be read leaves a nameless character
	player := s.player(c)
	id := characterFor(player.UID, slot)
	s.store.SaveCharacter(player.Account, slot, id, shownName(req.Data.Basic.Name), raceOf(req.Data.Basic.ID))
	s.sessions.Update(c.sess, func(x *session.Session) { x.Character = id })
	return done{}, nil
}

// idsRequest asks for characters.
type idsRequest struct {
	IDs []game.CharacterID `json:"ids"`
}

// characterIDs reads the ids of a request (at most n; none when the body
// cannot be read).
func (c *ctx) characterIDs(n int) []game.CharacterID {
	var req idsRequest
	c.decode(&req)
	return req.IDs[:min(len(req.IDs), n)]
}

// known is a character found in the store, with its account.
type known struct {
	id      game.CharacterID
	account game.Account
	ch      store.Character
}

// knownCharacters returns the characters of the request that exist.
func (s *Server) knownCharacters(c *ctx) []known {
	var out []known
	for _, id := range c.characterIDs(maxIDs) {
		if acc, ch, ok := s.store.Lookup(id); ok {
			out = append(out, known{id, acc, ch})
		}
	}
	return out
}

// list is a binary list: u16 count, then the items.
type list[T any] struct {
	Items []T
}

type characterName struct {
	ID   game.CharacterID
	Name string `wire:"16"`
}

type characterInfo struct {
	ID     game.CharacterID
	Record game.Record // as published in the Hall
}

type characterOwner struct {
	ID      game.CharacterID
	Account game.Account `wire:"16"` // the Steam id, hex
}

// getCharacterNames: the names of characters.
func (s *Server) getCharacterNames(c *ctx) (any, error) {
	var names list[characterName]
	for _, k := range s.knownCharacters(c) {
		names.Items = append(names.Items, characterName{k.id, k.ch.Name})
	}
	return bin(names), nil
}

// getCharacterInformation: the Hall records of characters (those that have
// one).
func (s *Server) getCharacterInformation(c *ctx) (any, error) {
	var infos list[characterInfo]
	for _, k := range s.knownCharacters(c) {
		if rec, ok := game.RecordOf(k.ch.Data); ok {
			infos.Items = append(infos.Items, characterInfo{k.id, *rec})
		}
	}
	return bin(infos), nil
}

// getCharacterOwnerInformation: the accounts of the characters the player
// knows: partners it was given and favorites.
func (s *Server) getCharacterOwnerInformation(c *ctx) (any, error) {
	player := s.player(c)
	favs := s.store.Favorites(player.Account)
	var accounts list[characterOwner]
	for _, k := range s.knownCharacters(c) {
		if s.patrol.isPartner(player, k.id) || slices.Contains(favs, k.id) {
			accounts.Items = append(accounts.Items, characterOwner{k.id, k.account})
		}
	}
	return bin(accounts), nil
}
