package hall

import (
	"sync"

	"xvserver/internal/game"
)

// Characters: every player publishes its character record when entering
// the Hall, part by part, and the games ask for the records, names and play
// records of the others. A character who is not in the Hall is shown with
// the record saved when last there.

type record = game.Record

// characters are the records of the characters seen in the Hall.
type characters struct {
	mu      sync.Mutex
	records map[game.CharacterID]*record
}

func (cs *characters) setPart(id game.CharacterID, part int, data []byte) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	r := cs.records[id]
	if r == nil {
		r = new(record)
	}
	if !r.SetPart(part, data) {
		return false
	}
	cs.records[id] = r
	return true
}

func (cs *characters) part(id game.CharacterID, part int) ([]byte, bool) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if r := cs.records[id]; r != nil {
		return r.Part(part)
	}
	return nil, false
}

// record returns a copy of the record of a character (nil if unknown).
func (cs *characters) record(id game.CharacterID) *record {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if r := cs.records[id]; r != nil {
		c := *r
		return &c
	}
	return nil
}

// Publish stores a part of the character of p (part 0 is the whole record).
// The record is also saved, to lend the avatar to other players while its
// owner is away (auto patrol) and to show it to players who are not in the
// Hall.
func (h *Hall) Publish(p *Player, part int, data []byte) bool {
	if !h.chars.setPart(p.ID, part, data) {
		return false
	}
	if r := h.chars.record(p.ID); r != nil {
		h.store.SetCharacterData(p.Account, p.ID, r.Bytes())
	}
	return true
}

// CharacterPart returns a part of the record of a character: the one
// published in the Hall, or the one saved when it was last there.
func (h *Hall) CharacterPart(id game.CharacterID, part int) ([]byte, bool) {
	if data, ok := h.chars.part(id, part); ok {
		return data, true
	}
	if _, ch, found := h.store.Lookup(id); found {
		if r, ok := game.RecordOf(ch.Data); ok {
			return r.Part(part)
		}
	}
	return nil, false
}

// Name is the name of a character. Names are public (shown in the Hall).
type Name struct {
	ID   game.CharacterID
	Name string
}

// Names returns the names of the known characters among ids, from the Hall
// or from the saved data.
func (h *Hall) Names(ids []game.CharacterID) []Name {
	var names []Name
	for _, id := range ids {
		if r := h.chars.record(id); r != nil {
			names = append(names, Name{id, r.Name()})
		} else if _, ch, ok := h.store.Lookup(id); ok {
			names = append(names, Name{id, ch.Name})
		}
	}
	return names
}

// PlayRecord returns the play record ("game data") of a known character,
// shown in its player information: the statistics its account saved.
func (h *Hall) PlayRecord(id game.CharacterID) (game.PlayRecord, bool) {
	saved, ok := h.store.CharacterPlayRecord(id)
	if !ok {
		return game.PlayRecord{}, false
	}
	return game.PlayRecordOf(id, saved), true
}

// SetPatrol records whether p lends its avatar to other players while away
// ("Remain for Training", auto patrol), as chosen when leaving the Hall.
func (h *Hall) SetPatrol(p *Player, lend bool) {
	h.store.SetPatrol(p.Account, p.ID, lend)
}
