package hallserver

import (
	"xvserver/internal/game"
	"xvserver/internal/hall"
)

// Chat: a message goes to one player, to the sender's party or to the whole
// Hall (see hall.Chat).

// chatRequest is a message to relay: to 0 is the party channel (type 2) or
// the Hall. The text is cut to the bytes present.
type chatRequest struct {
	Type uint16
	To   game.CharacterID
	Len  uint16
	Text []byte `wire:"rest"`
}

// chatMessage is a message relayed to its recipients, the sender in the
// header.
type chatMessage struct {
	Type uint16
	To   game.CharacterID
	Text []byte
}

func (chatMessage) command() uint16 { return 0xb001 }

// chat relays a message; message contents are not logged (trace_packets, a
// troubleshooting option, dumps every packet).
func (h *nrtHandler) chat(r call, req *chatRequest) {
	text := req.Text[:min(int(req.Len), len(req.Text))]
	h.deliver(h.Hall.Chat(r.p, hall.ChatMessage{Type: hall.ChatType(req.Type), To: req.To, Text: string(text)}))
}
