package hall

import (
	"xvserver/internal/game"
	"xvserver/internal/store"
)

// Favorites: each account keeps a list of favorite players. The game asks
// for the list when entering the Hall, then for the account of each one.

// AddFavorite adds a character to the favorites of p: one the server
// presented to p (a player of its Hall, a partner) or a player it
// exchanged gifts with.
func (h *Hall) AddFavorite(p *Player, id game.CharacterID) bool {
	return h.store.AddFavorite(p.Account, id, h.known.Introduced(p.Account, id))
}

// RemoveFavorite removes a character from the favorites of p.
func (h *Hall) RemoveFavorite(p *Player, id game.CharacterID) bool {
	return h.store.RemoveFavorite(p.Account, id)
}

// Favorites returns the favorite characters of p.
func (h *Hall) Favorites(p *Player) []store.Character {
	return h.store.FavoriteCharacters(p.Account)
}
