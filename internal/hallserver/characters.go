package hallserver

import "xvserver/internal/game"

// Characters: every player publishes its character record when entering
// the Hall, and the games ask for the records, names and play records of
// the others.

// publishRequest is a part of the player's own character (see game.Record).
type publishRequest struct {
	Part *uint16 `wire:"optional"`
	Data []byte  `wire:"rest"`
}

// characterPartRequest asks for a part of the record of a character.
type characterPartRequest struct {
	Target game.CharacterID
	Part   uint16
}

type characterPartAnswer struct {
	Target game.CharacterID
	Part   uint16
	Data   []byte `wire:"rest"`
}

// idsRequest is a list of characters: the ids present, at most as many as
// announced (none when the request is empty).
type idsRequest struct {
	IDs []game.CharacterID `wire:"optional,partial"`
}

// ids returns the ids of the request, at most max.
func (r idsRequest) ids(max int) []game.CharacterID { return r.IDs[:min(len(r.IDs), max)] }

type characterName struct {
	ID   game.CharacterID
	Name string `wire:"16"`
}

type namesAnswer struct{ Names []characterName }

type playRecordsAnswer struct{ Records []game.PlayRecord }

// maxNames bounds the names and play records sent in one answer.
const maxNames = 16

// publishCharacter stores a part of the player's own character; the answer
// has no body, even for a bad part.
func (h *nrtHandler) publishCharacter(r call, req *publishRequest) {
	if req.Part != nil && !h.Hall.Publish(r.p, int(*req.Part), req.Data) {
		h.srv.tracef("bad character part %d (%d bytes) from %d", *req.Part, len(req.Data), r.p.ID)
	}
	r.reply(true, nil)
}

func (h *nrtHandler) characterPart(r call, req *characterPartRequest) {
	data, ok := h.Hall.CharacterPart(req.Target, int(req.Part))
	if !ok {
		r.reply(false, nil)
		return
	}
	r.reply(true, characterPartAnswer{req.Target, req.Part, data})
}

// characterNames gives the names of known characters; unknown characters
// are left out.
func (h *nrtHandler) characterNames(r call, req *idsRequest) {
	var answer namesAnswer
	for _, n := range h.Hall.Names(req.ids(maxNames)) {
		answer.Names = append(answer.Names, characterName{n.ID, n.Name})
	}
	r.reply(true, answer)
}

// playRecords gives the play records ("game data") of characters, the
// records of get_playrecords. Unknown characters are left out; an empty
// list makes the game report that the player information is missing.
func (h *nrtHandler) playRecords(r call, req *idsRequest) {
	var answer playRecordsAnswer
	for _, id := range req.ids(maxNames) {
		if rec, ok := h.Hall.PlayRecord(id); ok {
			answer.Records = append(answer.Records, rec)
		}
	}
	r.reply(true, answer)
}
