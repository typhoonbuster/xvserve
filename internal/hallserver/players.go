package hallserver

import (
	"xvserver/internal/game"
	"xvserver/internal/hall"
)

// Players: log-in and log-out on the NRT server, the Hall a player is in
// and the account of a character.

// logOutRequest ends the session: Lend set lends the avatar to other
// players while its owner is away ("Remain for Training", auto patrol).
type logOutRequest struct {
	Lend *bool `wire:"optional"`
}

// logOutAnswer is one byte, 0.
type logOutAnswer struct{ Zero uint8 }

// playerHallRequest asks for the Hall of a character (the player itself
// when there is no target).
type playerHallRequest struct {
	Target *game.CharacterID `wire:"optional"`
}

type playerHallAnswer struct{ Hall game.HallID }

// characterOwnerRequest asks for the account of a character.
type characterOwnerRequest struct{ Target game.CharacterID }

type characterOwnerAnswer struct {
	Target  game.CharacterID
	Account game.Account `wire:"16"`
}

// OnLogin puts a player who just logged in into its Hall; an older
// connection of the same character is closed.
func (h *nrtHandler) OnLogin(c *Client) {
	l := c.Login()
	p := &hall.Player{ID: l.Character, Account: l.Account, Hall: l.Hall, Region: l.Region, Conn: c}
	old, ns := h.Hall.Join(p)
	if old != nil {
		old.Conn.(*Client).Close()
	}
	c.player = p
	c.Send(nrtPacket(cmdLogin, 0, l.Character, nil))
	h.deliver(ns)
}

// OnClose takes a player who left out of the Hall.
func (h *nrtHandler) OnClose(c *Client) {
	if c.player != nil {
		h.deliver(h.Hall.Leave(c.player))
	}
}

func (h *nrtHandler) logOut(r call, req *logOutRequest) {
	if req.Lend != nil {
		h.Hall.SetPatrol(r.p, *req.Lend)
	}
	r.reply(true, logOutAnswer{})
}

// playerHall gives the Hall of a character; a player who is not connected
// is a failure (Hall 0).
func (h *nrtHandler) playerHall(r call, req *playerHallRequest) {
	if req.Target == nil || *req.Target == r.p.ID {
		r.reply(true, playerHallAnswer{r.p.Hall})
		return
	}
	id, ok := h.Hall.HallOf(*req.Target)
	r.reply(ok, playerHallAnswer{id})
}

func (h *nrtHandler) characterOwner(r call, req *characterOwnerRequest) {
	acc, ok := h.Hall.AccountOf(r.p, req.Target)
	if !ok {
		r.reply(false, nil)
		return
	}
	r.reply(true, characterOwnerAnswer{req.Target, acc})
}
