package hall

import "xvserver/internal/game"

// Gifts: a player sends an item to another player's account, and the server
// sends "system" gifts from the admin page. Each account has two boxes, the
// gifts of players and those of the server; a gift lasts 30 days.

// GiftArrived tells a game that a gift arrived: it asks for its gift count
// again.
type GiftArrived struct{}

// SendGift sends count items to a character: they go to the box of the
// recipient's account, whose game is told at once if connected, whichever
// character it plays. The item comes from the sender's game; the server
// cannot check that the player owned it.
func (h *Hall) SendGift(p *Player, to game.CharacterID, item game.Item, count uint8) (bool, []Notice) {
	if _, ok := h.store.SendGift(p.Account, p.ID, to, item, count, h.Now()); !ok {
		return false, nil
	}
	if acc, _, found := h.store.Lookup(to); found {
		return true, h.NotifyGift([]game.Account{acc})
	}
	return true, nil
}

// NotifyGift tells the connected games of these accounts that a gift
// arrived.
func (h *Hall) NotifyGift(accounts []game.Account) []Notice {
	want := make(map[game.Account]bool, len(accounts))
	for _, a := range accounts {
		want[a] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var ns []Notice
	for p := range h.players {
		if want[p.Account] && h.byID[p.ID] == p {
			ns = append(ns, Notice{p, GiftArrived{}})
		}
	}
	return ns
}

// GiftBoxes returns the two gift boxes of p: the gifts of players and those
// of the server.
func (h *Hall) GiftBoxes(p *Player) (gifts, system []game.Gift) {
	now := h.Now()
	return h.store.Gifts(p.Account, now), h.store.SystemGifts(p.Account, now)
}

// TakeGift takes a gift out of its box. Gift ids are unique across both
// boxes, so both are searched (which of the game's two requests is for
// system gifts is not known).
func (h *Hall) TakeGift(p *Player, id uint64) (game.Gift, bool) {
	now := h.Now()
	if g, ok := h.store.PickUpGift(p.Account, id, now); ok {
		return g, true
	}
	return h.store.PickUpSystemGift(p.Account, id, now)
}

// GiftHistory returns the gifts p sent and received.
func (h *Hall) GiftHistory(p *Player) (sent, received []game.GiftLog) {
	return h.store.GiftHistory(p.Account, h.Now())
}
