package api

import (
	"fmt"
	"math"
	"time"

	"xvserver/internal/game"
)

// Gifts.
//
// A gift goes to the box of the recipient's account and waits there 30
// days; the store keeps the limits of the boxes. In the Hall the game sends
// and reads gifts through the Hall servers; outside it uses the API, which
// answers with the same records (package game). The server's
// gifts (the "system" box) are sent from the admin page.

// checkGift checks what a gift holds, as the game sends it: the type of the
// item and the count take one byte (at least one item), the item number two
// bytes.
func checkGift(typ, item, count int) (game.Item, uint8, bool) {
	if typ < 0 || typ > math.MaxUint8 || item < 0 || item > math.MaxUint16 || count < 1 || count > math.MaxUint8 {
		return game.Item{}, 0, false
	}
	return game.Item{Type: uint8(typ), ID: uint16(item)}, uint8(count), true
}

// sendGift: send_gift/.../<to>/<type>/<item>/<count>, a gift to the account
// owning character <to>.
func (s *Server) sendGift(c *ctx) (any, error) {
	to, ok := c.character("to")
	item, count, valid := checkGift(c.number("type"), c.number("item"), c.number("count"))
	if !ok || !valid {
		return nil, fmt.Errorf("bad gift")
	}
	player := s.player(c)
	if _, sent := s.store.SendGift(player.Account, player.Character, to, item, count, s.now()); !sent {
		return nil, fmt.Errorf("gift refused")
	}
	s.giftArrived(to)
	return done{}, nil
}

// giftArrived tells the game of the account owning character id, when it
// is in the Hall, that a gift arrived.
func (s *Server) giftArrived(id game.CharacterID) {
	if acc, _, ok := s.store.Lookup(id); ok {
		s.servers.NotifyGift([]game.Account{acc})
	}
}

// boxStatus is the answer of get_item_box_status: the number of gifts
// waiting in each box.
type boxStatus struct {
	PlayerGifts uint8
	ServerGifts uint8
}

func (s *Server) getItemBoxStatus(c *ctx) (any, error) {
	acc, now := s.player(c).Account, s.now()
	return bin(boxStatus{
		PlayerGifts: uint8(min(len(s.store.Gifts(acc, now)), math.MaxUint8)),
		ServerGifts: uint8(min(len(s.store.SystemGifts(acc, now)), math.MaxUint8)),
	}), nil
}

// getItemBoxDetail: the gifts waiting, players' then the server's.
func (s *Server) getItemBoxDetail(c *ctx) (any, error) {
	acc, now := s.player(c).Account, s.now()
	return bin(game.NewGiftBox(s.store.Gifts(acc, now), s.store.SystemGifts(acc, now), now)), nil
}

// pickUpUserGift and pickUpSystemGift: pick_up_..._gift/<gift>, a gift taken
// out of its box.
func (s *Server) pickUpUserGift(c *ctx) (any, error) { return s.pickUpGift(c, s.store.PickUpGift) }
func (s *Server) pickUpSystemGift(c *ctx) (any, error) {
	return s.pickUpGift(c, s.store.PickUpSystemGift)
}

func (s *Server) pickUpGift(c *ctx, take func(game.Account, uint64, time.Time) (game.Gift, bool)) (any, error) {
	id, ok := c.id("gift")
	if !ok {
		return nil, fmt.Errorf("bad gift")
	}
	g, ok := take(s.player(c).Account, id, s.now())
	if !ok {
		return nil, fmt.Errorf("no such gift")
	}
	return bin(g.Entry()), nil
}

// getGiftReceptionHistory: the gifts received in the last 30 days.
func (s *Server) getGiftReceptionHistory(c *ctx) (any, error) {
	_, received := s.store.GiftHistory(s.player(c).Account, s.now())
	return bin(game.GiftHistory{Lines: received}), nil
}

// getGiftTransmissionHistory: the gifts sent in the last 30 days.
func (s *Server) getGiftTransmissionHistory(c *ctx) (any, error) {
	sent, _ := s.store.GiftHistory(s.player(c).Account, s.now())
	return bin(game.GiftHistory{Lines: sent}), nil
}
