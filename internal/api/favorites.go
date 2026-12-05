package api

import (
	"fmt"

	"xvserver/internal/game"
)

// Favorites and players met.
//
// In the Hall the game asks the Hall servers; when it is connected without
// entering the Hall (the solo city, log-in path get_cid) it asks the API,
// which answers with the same records. The game waits for the favorite
// list before entering the city: a JSON answer there ends with "server not
// available".

// favoriteList is the answer of get_favorite_list: the favorites as the
// Hall servers send them.
type favoriteList struct {
	Favorites []game.FavoriteEntry
}

// getFavoriteList: the favorite characters that still exist.
func (s *Server) getFavoriteList(c *ctx) (any, error) {
	favs := s.store.FavoriteCharacters(s.player(c).Account)
	var answer favoriteList
	for _, ch := range favs {
		answer.Favorites = append(answer.Favorites, ch.Favorite())
	}
	return bin(answer), nil
}

// favoritesRequest is the body of append_to_favorite_list and
// remove_from_favorite_list: one character.
type favoritesRequest struct {
	Favorites []game.CharacterID `json:"favorites"`
}

// favorite reads the character of a favorites request.
func (c *ctx) favorite() (game.CharacterID, error) {
	var req favoritesRequest
	if c.decode(&req) != nil || len(req.Favorites) == 0 {
		return 0, fmt.Errorf("bad favorite")
	}
	return req.Favorites[0], nil
}

// appendToFavoriteList: refused for a character the server did not present
// to the player (a favorite gives the account of its player), an unknown
// character, one of the player's own and a full list.
func (s *Server) appendToFavoriteList(c *ctx) (any, error) {
	id, err := c.favorite()
	if err != nil {
		return nil, err
	}
	acc := s.player(c).Account
	if !s.store.AddFavorite(acc, id, s.sessions.Introduced(acc, id)) {
		return nil, fmt.Errorf("favorite refused")
	}
	return done{}, nil
}

func (s *Server) removeFromFavoriteList(c *ctx) (any, error) {
	id, err := c.favorite()
	if err != nil {
		return nil, err
	}
	s.store.RemoveFavorite(s.player(c).Account, id)
	return done{}, nil
}

// playerHistory is the answer of get_player_history: the players met
// recently, not kept by this server.
type playerHistory struct {
	Count uint16 // always 0
}

func (s *Server) getPlayerHistory(c *ctx) (any, error) {
	return bin(playerHistory{}), nil
}
