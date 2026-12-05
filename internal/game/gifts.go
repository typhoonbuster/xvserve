package game

import "time"

// Gifts: a player sends an item to the account of another player, and the
// server sends gifts from the admin page ("system" gifts). Each account has
// two boxes, the gifts of players and those of the server.

// Gift is a gift waiting in a box: Count times an item, sent by a character
// or by the server (From 0). The store keeps it as JSON.
type Gift struct {
	ID     uint64      `json:"id"`
	From   CharacterID `json:"from"`    // 0: the server
	SentAt int64       `json:"sent_at"` // Unix time in milliseconds
	Item               // as the sender's game gave it
	Count  uint8       `json:"count"`
}

// GiftLog is a line of the gift history of an account: the other
// character, the time (Unix ms) and the gift. The game reads it as is.
type GiftLog struct {
	Character CharacterID `json:"cid"`
	At        int64       `json:"at"`
	Gift      uint64      `json:"gift"`
}

// GiftEntry is a gift as the game lists it (36 bytes). The game keeps the
// third field as the id it sends back to take the gift, and shows 720 h
// minus the age of the gift; the first field is not used by the gift box
// and carries the id too.
type GiftEntry struct {
	ID     uint64
	SentAt int64 // Unix ms
	Gift   uint64
	From   CharacterID // 0: the server
	Item   Item
	Count  uint8
}

// Entry describes a gift as the game lists it.
func (g Gift) Entry() GiftEntry {
	return GiftEntry{ID: g.ID, SentAt: g.SentAt, Gift: g.ID, From: g.From, Item: g.Item, Count: g.Count}
}

// GiftBox is the gift box of an account as the game reads it: the gifts of
// players, then those of the server (the game only looks a sender up when
// it is not 0), and the time (Unix ms).
type GiftBox struct {
	Gifts  []GiftEntry
	System []GiftEntry
	Now    int64
}

// NewGiftBox describes the two gift boxes of an account.
func NewGiftBox(gifts, system []Gift, now time.Time) GiftBox {
	box := GiftBox{Now: now.UnixMilli()}
	for _, g := range gifts {
		box.Gifts = append(box.Gifts, g.Entry())
	}
	for _, g := range system {
		box.System = append(box.System, g.Entry())
	}
	return box
}

// GiftHistory is a gift history as the game reads it.
type GiftHistory struct{ Lines []GiftLog }
