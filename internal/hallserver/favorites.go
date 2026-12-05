package hallserver

import "xvserver/internal/game"

// Favorites: each account keeps a list of favorite players.

// favoriteRequest adds a player to the favorites or removes it. The answer
// repeats the target; on failure the game says the player could not be
// added. After a success the game updates its list itself.
type favoriteRequest struct{ Target game.CharacterID }

type favoriteAnswer struct{ Target game.CharacterID }

type favoritesAnswer struct{ Favorites []game.FavoriteEntry }

func (h *nrtHandler) addFavorite(r call, req *favoriteRequest) {
	r.reply(h.Hall.AddFavorite(r.p, req.Target), favoriteAnswer{req.Target})
}

func (h *nrtHandler) removeFavorite(r call, req *favoriteRequest) {
	r.reply(h.Hall.RemoveFavorite(r.p, req.Target), favoriteAnswer{req.Target})
}

func (h *nrtHandler) favorites(r call, _ *noArgs) {
	var answer favoritesAnswer
	for _, ch := range h.Hall.Favorites(r.p) {
		answer.Favorites = append(answer.Favorites, ch.Favorite())
	}
	r.reply(true, answer)
}
