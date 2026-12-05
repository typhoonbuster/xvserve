package game

import "xvserver/internal/wire"

// Record is the record of a character as the game publishes it in the Hall:
// how the other players see it (race, name, looks, equipment, skills, level)
// and what it fights with when lent as a partner. The game sends it and asks
// for it in five parts; part 0 is the whole record. The server keeps it as
// the game wrote it.
type Record struct {
	Basic  Basic     // part 1
	Equips Equips    // part 2
	Skills [8]uint16 // part 3
	Spec   Spec      // part 4
	Energy uint8     // part 5 (the game's "subspec")
}

// RecordSize is the size of a record.
const RecordSize = 98

// Basic is the first part of a record: the race, the name and the looks.
type Basic struct {
	Race  uint8
	Name  [16]byte // as the game wrote it, zero-padded
	Looks [13]uint8
}

// Equips is the second part of a record: six pieces of equipment and a
// charm.
type Equips struct {
	Pieces [6]Equip
	Charm  uint8
}

// Equip is a piece of equipment: the item and its four colours.
type Equip struct {
	Item    uint16
	Colours [4]uint8
}

// Spec is the fourth part of a record: the experience, then bytes whose
// meaning is not known, then the rank and the level.
type Spec struct {
	Exp   uint32
	Other [8]uint8
	Rank  uint8
	Level uint8
}

// UnknownRace is the race the game shows for a character without a record.
const UnknownRace = 8

// RecordOf reads a record kept as bytes (store.Character.Data).
func RecordOf(data []byte) (*Record, bool) {
	var r Record
	if len(data) != RecordSize || wire.Unmarshal(data, &r) != nil {
		return nil, false
	}
	return &r, true
}

// Bytes returns the record as the game sends it.
func (r *Record) Bytes() []byte { return wire.Marshal(r) }

// Part returns a part of the record, as the game asks for it: 1 to 5, or 0
// for the whole record.
func (r *Record) Part(n int) ([]byte, bool) {
	switch n {
	case 0:
		return wire.Marshal(r), true
	case 1:
		return wire.Marshal(&r.Basic), true
	case 2:
		return wire.Marshal(&r.Equips), true
	case 3:
		return wire.Marshal(&r.Skills), true
	case 4:
		return wire.Marshal(&r.Spec), true
	case 5:
		return wire.Marshal(&r.Energy), true
	}
	return nil, false
}

// SetPart stores a part of the record, as the game publishes it (data may
// be longer than the part). A part that is too short changes nothing.
func (r *Record) SetPart(n int, data []byte) bool {
	switch n {
	case 0:
		return decode(data, r)
	case 1:
		return decode(data, &r.Basic)
	case 2:
		return decode(data, &r.Equips)
	case 3:
		return decode(data, &r.Skills)
	case 4:
		return decode(data, &r.Spec)
	case 5:
		return decode(data, &r.Energy)
	}
	return false
}

// decode reads a value from the start of data and stores it in dst only if
// all of it is there.
func decode[T any](data []byte, dst *T) bool {
	var v T
	if wire.Unmarshal(data, &v) != nil {
		return false
	}
	*dst = v
	return true
}

// Name returns the name of the character: the 16 bytes of the record, as the
// game wrote them.
func (r *Record) Name() string { return string(r.Basic.Name[:]) }

// Rename changes the name of the character.
func (r *Record) Rename(name string) {
	r.Basic.Name = [16]byte{}
	copy(r.Basic.Name[:], name)
}

// Level returns the level of the character of a record kept as bytes (0
// without a valid record).
func Level(data []byte) uint8 {
	if r, ok := RecordOf(data); ok {
		return r.Spec.Level
	}
	return 0
}

// Summary is what the searches show of a character.
type Summary struct {
	Name              string // the 16 bytes of the record, as they are
	Race, Rank, Level uint8
}

// Summary describes the character of a record (UnknownRace without one).
func (r *Record) Summary() Summary {
	if r == nil {
		return Summary{Race: UnknownRace}
	}
	return Summary{Name: r.Name(), Race: r.Basic.Race, Rank: r.Spec.Rank, Level: r.Spec.Level}
}
