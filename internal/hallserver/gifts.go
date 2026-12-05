package hallserver

import "xvserver/internal/game"

// Gifts: items sent to the accounts of other players, and "system" gifts
// of the server.

// sendGiftRequest sends count items to a character.
type sendGiftRequest struct {
	To    game.CharacterID
	Item  game.Item
	Count uint8
}

// giftCountAnswer is the number of gifts in each box.
type giftCountAnswer struct{ Gifts, System uint8 }

// takeGiftRequest takes a gift out of its box; the answer is the gift.
type takeGiftRequest struct{ Gift uint64 }

func (h *nrtHandler) sendGift(r call, req *sendGiftRequest) {
	ok, ns := h.Hall.SendGift(r.p, req.To, req.Item, req.Count)
	r.reply(ok, nil)
	h.deliver(ns)
}

func (h *nrtHandler) giftCount(r call, _ *noArgs) {
	gifts, system := h.Hall.GiftBoxes(r.p)
	r.reply(true, giftCountAnswer{uint8(min(len(gifts), 255)), uint8(min(len(system), 255))})
}

func (h *nrtHandler) giftBox(r call, _ *noArgs) {
	gifts, system := h.Hall.GiftBoxes(r.p)
	r.reply(true, game.NewGiftBox(gifts, system, h.Hall.Now()))
}

func (h *nrtHandler) takeGift(r call, req *takeGiftRequest) {
	g, ok := h.Hall.TakeGift(r.p, req.Gift)
	if !ok {
		r.reply(false, nil)
		return
	}
	r.reply(true, g.Entry())
}

func (h *nrtHandler) giftsSent(r call, _ *noArgs) {
	sent, _ := h.Hall.GiftHistory(r.p)
	r.reply(true, game.GiftHistory{Lines: sent})
}

func (h *nrtHandler) giftsReceived(r call, _ *noArgs) {
	_, received := h.Hall.GiftHistory(r.p)
	r.reply(true, game.GiftHistory{Lines: received})
}
