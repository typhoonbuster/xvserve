package api

import (
	"encoding/json"
	"fmt"

	"xvserver/internal/game"
	"xvserver/internal/session"
)

// Play records.
//
// The game uploads the statistics of the account (update_playrecord, JSON)
// and asks for the play records of characters (get_playrecords): its own
// and those of other players, shown in their player information. The Hall
// servers send them too, as the "game data" of another player (see
// game.PlayRecord).

// updatePlayRecord: the statistics of the account, given back by
// get_playrecords. They are kept re-encoded from the known fields only.
func (s *Server) updatePlayRecord(c *ctx) (any, error) {
	d, ok := game.ParsePlayData(c.body)
	if !ok {
		return nil, fmt.Errorf("bad play record")
	}
	clean, _ := json.Marshal(d)
	s.store.SavePlayRecord(s.player(c).Account, clean, d.StorageID)
	return done{}, nil
}

// maxPlayRecords bounds the play records of one request.
const maxPlayRecords = 16

// getPlayRecords: the play records of characters (an empty one when no id
// is given).
func (s *Server) getPlayRecords(c *ctx) (any, error) {
	player := s.player(c)
	var records list[game.PlayRecord]
	for _, id := range c.characterIDs(maxPlayRecords) {
		records.Items = append(records.Items, s.recordOf(player, id))
	}
	if len(records.Items) == 0 {
		records.Items = append(records.Items, game.NewPlayRecord(0, nil))
	}
	return bin(records), nil
}

// recordOf returns the play record of character id: the statistics of its
// account, or of the player's own account for its character not saved yet;
// empty for an unknown character.
func (s *Server) recordOf(player session.Session, id game.CharacterID) game.PlayRecord {
	saved, ok := s.store.CharacterPlayRecord(id)
	if !ok && id == player.Character {
		saved, _ = s.store.PlayRecord(player.Account)
	}
	return game.PlayRecordOf(id, saved)
}
