package hallserver

import (
	"fmt"
	"log"
	"sync"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/wire"
)

// The NRT server ("non real-time") serves everything in the Hall but the
// positions: players, characters, chat, favorites, gifts, parties, battle
// rooms and searches, one file each with its messages. A request starts
// with the character id of the sender, which the server ignores in favour
// of the logged-in one; the request messages describe what follows. An
// answer carries the character id of its receiver; its result is 0 on
// success, 1 on failure.

// nrtCommands are the commands of the NRT server. Any other command gets a
// failure: the game waits for an answer and leaves the server after a
// while otherwise.
var nrtCommands = map[uint16]nrtCommand{
	0x8000: command("heartbeat", lenient, (*nrtHandler).heartbeat),
	0x9009: command("log-out", lenient, (*nrtHandler).logOut),
	0xb001: command("chat message", ignore, (*nrtHandler).chat),
	0xd001: command("character part", ignore, (*nrtHandler).characterPart),
	0xd002: command("own character", lenient, (*nrtHandler).publishCharacter),
	0xd003: command("character names", lenient, (*nrtHandler).characterNames),
	0xd004: command("character owner", ignore, (*nrtHandler).characterOwner),
	0xd005: command("d005 (acknowledged)", lenient, ack),
	0xd006: command("d006 (empty list)", lenient, emptyList),
	0xd007: command("d007 (acknowledged)", lenient, ack),
	0xd008: command("play records", lenient, (*nrtHandler).playRecords),
	0xd009: command("Hall of a player", lenient, (*nrtHandler).playerHall),
	0xd101: command("add a favorite", ignore, (*nrtHandler).addFavorite),
	0xd102: command("remove a favorite", ignore, (*nrtHandler).removeFavorite),
	0xd103: command("favorites", lenient, (*nrtHandler).favorites),
	0xd501: command("search players", lenient, (*nrtHandler).searchPlayers),
	0xd502: command("search parties", lenient, (*nrtHandler).searchParties),
	0xd503: command("d503 (empty list)", lenient, emptyList),
	0xd702: command("d702 (acknowledged)", lenient, ack),
	0xd703: command("d703 (empty list)", lenient, emptyList),
	0xe001: command("add a party member", failure, (*nrtHandler).addMember),
	0xe002: command("enter a party", lenient, (*nrtHandler).enterParty),
	0xe003: command("leave the party", lenient, (*nrtHandler).leaveParty),
	0xe004: command("e004 (acknowledged)", lenient, ack),
	0xe005: command("e005 (acknowledged)", lenient, ack),
	0xe006: command("e006 (acknowledged)", lenient, ack),
	0xe007: command("party members", lenient, (*nrtHandler).memberList),
	0xe008: command("party settings", failure, (*nrtHandler).partySettings),
	0xe009: command("change the party settings", failure, (*nrtHandler).updateParty),
	0xe00a: command("drop a party member", failure, (*nrtHandler).dropMember),
	0xe00b: command("hide the party", lenient, (*nrtHandler).hideParty),
	0xe101: command("enter a battle room", failure, (*nrtHandler).enterRoom),
	0xe102: command("battle room", lenient, (*nrtHandler).battleRoom),
	0xe103: command("leave the battle room", lenient, (*nrtHandler).leaveRoom),
	0xe104: command("battle started", lenient, (*nrtHandler).startBattle),
	0xe105: command("leave the battle", lenient, (*nrtHandler).leaveRoom),
	0xe106: command("battle lobby", lenient, (*nrtHandler).steamLobby),
	0xe107: command("search battle rooms (empty list)", lenient, emptyList),
	0xe108: command("e108 (acknowledged)", lenient, ack),
	0xe109: command("start a party quest", lenient, (*nrtHandler).startQuest),
	0xe10a: command("search battles (empty lists)", lenient, emptyLists),
	0xe10b: command("e10b (acknowledged)", lenient, ack),
	0xf000: command("f000 (acknowledged)", lenient, ack),
	0xf001: command("send a gift", ignore, (*nrtHandler).sendGift),
	0xf002: command("gifts sent", lenient, (*nrtHandler).giftsSent),
	0xf003: command("gifts received", lenient, (*nrtHandler).giftsReceived),
	0xf004: command("gift count", lenient, (*nrtHandler).giftCount),
	0xf005: command("gift box", lenient, (*nrtHandler).giftBox),
	0xf006: command("take a gift", ignore, (*nrtHandler).takeGift),
	0xf007: command("take a gift", ignore, (*nrtHandler).takeGift),
}

// nrtCommand is a command of the NRT server.
type nrtCommand struct {
	name   string // for the packet trace
	handle func(h *nrtHandler, r call, args []byte)
}

// badRequest is what to do with a request too short for its message.
type badRequest int

const (
	ignore  badRequest = iota // no answer
	failure                   // a failure without body
	lenient                   // handled as an empty request
)

// command makes a command whose request (after the sender's id) is a Req.
func command[Req any](name string, bad badRequest, handle func(h *nrtHandler, r call, req *Req)) nrtCommand {
	return nrtCommand{name, func(h *nrtHandler, r call, args []byte) {
		var req Req
		if wire.Unmarshal(args, &req) != nil {
			switch bad {
			case ignore:
				return
			case failure:
				r.reply(false, nil)
				return
			}
			var empty Req
			req = empty
		}
		handle(h, r, &req)
	}}
}

// call is a request being handled: who sent it and how to answer.
type call struct {
	c   *Client
	p   *hall.Player
	cmd uint16
}

// reply answers the request with a success or a failure, and a message
// (nil for none).
func (r call) reply(ok bool, answer any) {
	var extra uint16
	if !ok {
		extra = 1
	}
	r.c.Send(nrtPacket(r.cmd, extra, r.c.Login().Character, answer))
}

// nrtState is the "state" of every NRT server packet: the log-in sets it to
// 1 and the server never changes it.
const nrtState = 1

// nrtPacket builds a packet of the NRT server: the header, the character
// it is for (the sender, for chat messages), then the message (nil for
// none).
func nrtPacket(cmd, extra uint16, id game.CharacterID, msg any) []byte {
	b := wire.Append(serverPacket(nrtState, cmd, extra, nil), id)
	if msg != nil {
		b = wire.Append(b, msg)
	}
	return b
}

// A notice is a message the server sends without being asked; it knows
// its command.
type notice interface{ command() uint16 }

// deliver sends the notices of the Hall to their players. A notice is
// about its receiver, but for a chat message (its sender) and an invitation
// (the leader who invites). A floor change goes through the positions
// server.
func (h *nrtHandler) deliver(ns []hall.Notice) {
	for _, n := range ns {
		var msg notice
		var extra uint16
		id := n.To.ID
		switch m := n.Msg.(type) {
		case hall.PartyMembers:
			msg = partyMembersOf(m)
		case hall.PartyJoined:
			msg = partyJoined{}
		case hall.Invitation:
			msg, id = serverNotice{noticeInvitation}, m.Leader
		case hall.InvitationAnswer:
			msg = memberAdded{m.Member}
			if !m.Joined {
				extra = 1
			}
		case hall.Room:
			msg = battleRoomOf(m)
		case hall.ChatMessage:
			msg, id = chatMessage{uint16(m.Type), m.To, []byte(m.Text)}, m.From
		case hall.GiftArrived:
			msg = serverNotice{noticeGift}
		case hall.FloorChanged:
			h.positions.refresh(n.To.ID)
			continue
		default:
			panic(fmt.Sprintf("hallserver: unknown notice %T", n.Msg))
		}
		n.To.Conn.(*Client).Send(nrtPacket(msg.command(), extra, id, msg))
	}
}

// serverNotice is a notice of the server (0xf000) of one of the kinds the
// game knows: a gift arrived, or the leader the packet names invites the
// player into its party.
type serverNotice struct{ Kind uint64 }

func (serverNotice) command() uint16 { return 0xf000 }

const (
	noticeInvitation = 0xe00f
	noticeGift       = 0xf00f
)

// noArgs is a request without arguments (any are ignored).
type noArgs struct{}

// count is a list as the game reads it when the server keeps none: a count
// of 0.
type count struct{ N uint16 }

// ack answers with a success and no body.
func ack(h *nrtHandler, r call, _ *noArgs) { r.reply(true, nil) }

// heartbeat answers the keep-alive of a game. The server has no clock of
// its own for the Hall: the games' heartbeats, every 20 seconds or so, are
// when it ends the invitations left without an answer.
func (h *nrtHandler) heartbeat(r call, _ *noArgs) {
	r.reply(true, nil)
	h.deliver(h.Hall.EndOldInvitations())
}

// emptyList answers a request for a list the server does not keep.
func emptyList(h *nrtHandler, r call, _ *noArgs) { r.reply(true, count{}) }

// emptyLists answers with two empty lists.
func emptyLists(h *nrtHandler, r call, _ *noArgs) { r.reply(true, [2]count{}) }

// nrtHandler implements the NRT server.
type nrtHandler struct {
	srv  *server
	Hall *hall.Hall
	// positions is the other server, told when a player leaves the floor
	// of the Hall or comes back.
	positions *rtHandler
	mu        sync.Mutex
	unknown   map[uint16]bool // unknown commands already reported (each one is logged once)
}

func newNRTHandler(s *server, world *hall.Hall, positions *rtHandler) *nrtHandler {
	return &nrtHandler{srv: s, Hall: world, positions: positions, unknown: map[uint16]bool{}}
}

// Name names a command in the packet trace.
func (h *nrtHandler) Name(cmd uint16) string { return nrtCommands[cmd].name }

// OnPacket handles the commands of a logged-in client.
func (h *nrtHandler) OnPacket(c *Client, hd clientHeader, body []byte) {
	if c.player == nil {
		return
	}
	r := call{c, c.player, hd.Cmd}
	if command, ok := nrtCommands[hd.Cmd]; ok {
		command.handle(h, r, body[min(len(body), 8):]) // after the sender's id
		return
	}
	var answer any
	if roomAnswer(hd.Cmd) {
		answer = count{} // read even on failure
	}
	r.reply(false, answer)
	h.srv.tracef("unhandled cmd %#04x from %d (state %d)", hd.Cmd, c.Login().Character, hd.State)
	h.reportUnknown(hd.Cmd, hd.State, len(body))
}

// reportUnknown logs the first use of an unsupported command (number only),
// so that missing features show up without packet tracing.
func (h *nrtHandler) reportUnknown(cmd, state uint16, size int) {
	h.mu.Lock()
	seen := h.unknown[cmd]
	h.unknown[cmd] = true
	h.mu.Unlock()
	if !seen {
		log.Printf("[NRT] unsupported command %#04x (state %d, %d bytes), answered with a failure", cmd, state, size)
	}
}
