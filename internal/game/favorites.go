package game

// FavoriteEntry is a favorite player as the game lists it (26 bytes): its
// character, with UnknownRace when the race is not known. The level is the
// character's (the game fills it the same way for the players it meets).
type FavoriteEntry struct {
	ID    CharacterID
	Name  string `wire:"16"`
	Race  uint8
	Level uint8
}
