// Package game is the vocabulary shared by every part of the server: the
// accounts of the players and their characters, the Halls where they meet
// and the items they give each other.
//
// The names are the server's. The game's own names (cid, aid, lobby...)
// only appear in docs/PROTOCOL.md and in the messages that must keep them.
package game

// Account is a player's account: its Steam ID as the game writes it, 16 hex
// digits (little-endian), sent at log-in. Everything the server keeps about
// a player is filed under it, and the games read it to reach each other.
type Account string

// AccountSize is the length of an account.
const AccountSize = 16

// Valid reports whether a has the length of an account.
func (a Account) Valid() bool { return len(a) == AccountSize }

// CharacterID is the id of a character, unique on the server: the server
// makes it from the number of the account and the save slot (the game's
// "cid").
type CharacterID uint64

// HallID is the id of a Hall, the online lobby where the players meet (the
// game's "aid").
type HallID uint64

// SteamLobby is the id of a Steam lobby: the host of a battle creates one and
// the other games of the battle join it.
type SteamLobby uint64

// Item is an item of the game as the game numbers it: its type and its
// number within that type.
type Item struct {
	Type uint8  `json:"type"`
	ID   uint16 `json:"item"`
}
