package hall

import (
	"cmp"
	"maps"
	"slices"

	"xvserver/internal/game"
)

// Searches: the parties one can join and the players of the Hall. The order
// of the results means nothing to the game: they are sorted by character,
// to be repeatable.

// maxFound bounds the results of a search.
const maxFound = 32

// PartyFilter selects the parties by their settings; nil matches any.
type PartyFilter struct {
	Purpose, Policy, Option *uint8
}

func (f PartyFilter) matches(pt *party) bool {
	match := func(want *uint8, v uint8) bool { return want == nil || *want == v }
	return match(f.Purpose, pt.purpose) && match(f.Policy, pt.policy) && match(f.Option, pt.option)
}

// FoundParty is a party a search found: its leader and the leader's
// character (game.UnknownRace if not published), its purpose and its size.
type FoundParty struct {
	Leader    game.CharacterID
	Account   game.Account
	Region    string
	Character game.Summary
	Purpose   uint8
	Members   int
}

// FoundPlayer is a player a search found, with its character.
type FoundPlayer struct {
	ID        game.CharacterID
	Account   game.Account
	Region    string
	Character game.Summary
}

// SearchParties lists the parties of the Hall of p that match the filter
// and are not full, hidden or the party of p.
func (h *Hall) SearchParties(p *Player, f PartyFilter) []FoundParty {
	h.mu.Lock()
	defer h.mu.Unlock()
	var found []FoundParty
	own := h.partyOf(p.ID)
	for _, leader := range slices.Sorted(maps.Keys(h.parties)) {
		pt := h.parties[leader]
		if len(found) >= maxFound {
			break
		}
		if pt.hall != p.Hall || pt.hide != 0 || len(pt.members) >= pt.capacity() || pt == own || !f.matches(pt) {
			continue
		}
		l := h.byID[leader]
		if l == nil {
			continue
		}
		found = append(found, FoundParty{leader, l.Account, l.Region, h.chars.record(leader).Summary(),
			pt.purpose, len(pt.members)})
	}
	return found
}

// SearchPlayers lists the other players of the Hall of p who published
// their character.
func (h *Hall) SearchPlayers(p *Player) []FoundPlayer {
	h.mu.Lock()
	defer h.mu.Unlock()
	var players []*Player
	for o := range h.halls[p.Hall] {
		if o.ID != p.ID && h.byID[o.ID] == o {
			players = append(players, o)
		}
	}
	slices.SortFunc(players, func(a, b *Player) int { return cmp.Compare(a.ID, b.ID) })
	var found []FoundPlayer
	for _, o := range players {
		if len(found) >= maxFound {
			break
		}
		if r := h.chars.record(o.ID); r != nil {
			found = append(found, FoundPlayer{o.ID, o.Account, o.Region, r.Summary()})
		}
	}
	return found
}
