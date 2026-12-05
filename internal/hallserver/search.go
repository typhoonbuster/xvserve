package hallserver

import (
	"xvserver/internal/game"
	"xvserver/internal/hall"
)

// Searches: the parties one can join and the players of the Hall.

// partySearch filters the parties by their settings: purpose, policy and
// option, each 0xff (or missing) for any.
type partySearch struct {
	Purpose, Policy, Option *uint8 `wire:"optional"`
}

func (s partySearch) filter() hall.PartyFilter {
	setting := func(v *uint8) *uint8 {
		if v == nil || *v == 0xff {
			return nil
		}
		return v
	}
	return hall.PartyFilter{Purpose: setting(s.Purpose), Policy: setting(s.Policy), Option: setting(s.Option)}
}

// partyEntry is a party a search found (49 bytes): the leader and its
// character, the party's purpose and number of members.
type partyEntry struct {
	Leader  game.CharacterID
	Name    string       `wire:"16"`
	Region  string       `wire:"4"`
	Account game.Account `wire:"16"`
	Race    uint8
	Rank    uint8
	Level   uint8
	Purpose uint8
	Members uint8
}

// playerEntry is a player a search found (51 bytes). The status (0..2) is
// left at 0; race, rank and level follow the order of the party entry (not
// checked in game yet).
type playerEntry struct {
	ID      game.CharacterID
	Name    string `wire:"16"`
	Region  string `wire:"4"`
	Status  uint8
	Race    uint8
	Rank    uint8
	Level   uint32
	Account game.Account `wire:"16"`
}

type partiesAnswer struct{ Parties []partyEntry }

// playersAnswer: the 4 filter bytes of the request are not applied, their
// meaning is not known.
type playersAnswer struct{ Players []playerEntry }

func (h *nrtHandler) searchParties(r call, req *partySearch) {
	var answer partiesAnswer
	for _, f := range h.Hall.SearchParties(r.p, req.filter()) {
		answer.Parties = append(answer.Parties, partyEntry{Leader: f.Leader, Name: f.Character.Name,
			Region: f.Region, Account: f.Account, Race: f.Character.Race, Rank: f.Character.Rank,
			Level: f.Character.Level, Purpose: f.Purpose, Members: uint8(f.Members)})
	}
	r.reply(true, answer)
}

func (h *nrtHandler) searchPlayers(r call, _ *noArgs) {
	var answer playersAnswer
	for _, f := range h.Hall.SearchPlayers(r.p) {
		answer.Players = append(answer.Players, playerEntry{ID: f.ID, Name: f.Character.Name,
			Region: f.Region, Race: f.Character.Race, Rank: f.Character.Rank, Level: uint32(f.Character.Level),
			Account: f.Account})
	}
	r.reply(true, answer)
}
