package hall

import (
	"strings"
	"time"

	"xvserver/internal/game"
)

// Chat: a message goes to one player, to the sender's party (the party
// channel) or to the whole Hall. The games also use it among themselves:
// status requests ("PST"/"PSR"), join requests ("PTH"), party connections
// ("PTJ"), battle and quest starts ("RDY", "BGN", "RID").

// ChatType is the type of a chat message, as the game sets it.
type ChatType uint16

// PartyChannel is the type of the messages of the party channel; the games
// drop them when not in a party.
const PartyChannel ChatType = 2

// ChatMessage is a chat message; To 0 is the party channel or the Hall.
type ChatMessage struct {
	From game.CharacterID
	Type ChatType
	To   game.CharacterID
	Text string
}

// A leader gets a new member in one of two ways, and the Hall remembers for
// joinRequestTTL what the game of the player told that leader:
//   - the player asks to join: its game sends the leader a private "PTH:..."
//     (joinRequest), and the leader accepts;
//   - the leader invites the player: its game asks the game of the player for
//     its status ("PST"), which answers by itself "PSR:<party state>,<flag>".
//     Party state 0 (noParty) is a player without a party: the leader's game
//     then asks the Hall to add it, and the Hall asks the player.
//
// A leader can add nobody else (see AddMember).
const (
	joinRequest    = "PTH"
	noParty        = "PSR:0,"
	joinRequestTTL = 5 * time.Minute
)

// Chat limits: messages longer than maxChatText are dropped, and a player
// may send chatBurst messages at once then chatRate per second.
const (
	maxChatText = 512
	chatRate    = 1.0
	chatBurst   = 8.0
)

// Chat relays a message of p to its recipient, or when To is 0 to the party
// of p (party channel; nobody outside a party) or to its whole Hall. The
// sender is p, whatever the message says. Messages too long, and messages
// over the rate limit (a flood), are dropped.
func (h *Hall) Chat(p *Player, m ChatMessage) []Notice {
	if len(m.Text) > maxChatText {
		return nil
	}
	m.From = p.ID
	now := h.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	p.chatTokens += now.Sub(p.chatLast).Seconds() * chatRate
	if p.chatTokens > chatBurst {
		p.chatTokens = chatBurst
	}
	p.chatLast = now
	if p.chatTokens < 1 {
		return nil
	}
	p.chatTokens--
	var ns []Notice
	switch {
	case m.To != 0:
		if t := h.byID[m.To]; t != nil && t != p {
			switch {
			case strings.HasPrefix(m.Text, joinRequest):
				p.asked, p.askedAt = t.ID, now
			case strings.HasPrefix(m.Text, noParty):
				p.free, p.freeAt = t.ID, now
			}
			ns = append(ns, Notice{t, m})
		}
	case m.Type == PartyChannel:
		if pt := h.partyOf(p.ID); pt != nil {
			for _, id := range pt.members {
				if t := h.byID[id]; t != nil && t != p {
					ns = append(ns, Notice{t, m})
				}
			}
		}
	default:
		for t := range h.halls[p.Hall] {
			if t != p {
				ns = append(ns, Notice{t, m})
			}
		}
	}
	return ns
}
