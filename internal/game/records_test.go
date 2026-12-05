package game

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"xvserver/internal/wire"
)

// TestSizes checks the sizes of the records the game reads.
func TestSizes(t *testing.T) {
	var r Record
	for _, c := range []struct {
		v    any
		size int
	}{
		{&r, RecordSize}, {&r.Basic, 30}, {&r.Equips, 37}, {&r.Skills, 16}, {&r.Spec, 14}, {&r.Energy, 1},
		{PlayRecord{}, 213}, {FavoriteEntry{}, 26}, {GiftEntry{}, 36},
	} {
		if n := len(wire.Marshal(c.v)); n != c.size {
			t.Errorf("%T: %d bytes, want %d", c.v, n, c.size)
		}
	}
}

// TestRecordParts checks the parts of a character record.
func TestRecordParts(t *testing.T) {
	data := make([]byte, RecordSize)
	for i := range data {
		data[i] = byte(i)
	}
	r, ok := RecordOf(data)
	if !ok || !bytes.Equal(r.Bytes(), data) {
		t.Fatal("RecordOf")
	}
	if r.Basic.Race != 0 || r.Spec.Rank != 95 || r.Spec.Level != 96 || Level(data) != 96 || Level(nil) != 0 {
		t.Fatalf("fields: %+v", r.Spec)
	}
	if p, ok := r.Part(4); !ok || len(p) != 14 || p[0] != 83 {
		t.Fatalf("part 4: %v %v", p, ok)
	}
	if _, ok := r.Part(6); ok {
		t.Fatal("part 6")
	}
	if r.SetPart(2, make([]byte, 36)) || r.Bytes()[30] != 30 {
		t.Fatal("a short part was stored")
	}
	if !r.SetPart(5, []byte{9, 9}) || r.Energy != 9 || r.Bytes()[97] != 9 {
		t.Fatal("SetPart")
	}
	r.Rename("Bot")
	if b := r.Bytes(); r.Name() != "Bot\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00" || b[0] != 0 || b[17] != 17 {
		t.Fatalf("Rename: %q", r.Name())
	}
	if s := r.Summary(); s.Race != 0 || s.Rank != 95 || s.Level != 96 {
		t.Fatalf("Summary: %+v", s)
	}
	var none *Record
	if s := none.Summary(); s.Race != UnknownRace || s.Name != "" {
		t.Fatalf("no record: %+v", s)
	}
	if _, ok := RecordOf(make([]byte, 97)); ok {
		t.Fatal("RecordOf: short data")
	}
}

// TestGiftRecords checks the layouts of the gift records.
func TestGiftRecords(t *testing.T) {
	le := binary.LittleEndian
	g := Gift{ID: 3, From: 100, SentAt: 1000, Item: Item{Type: 4, ID: 0x1234}, Count: 2}
	entry := le.AppendUint64(le.AppendUint64(le.AppendUint64(le.AppendUint64(nil, 3), 1000), 3), 100)
	entry = append(le.AppendUint16(append(entry, 4), 0x1234), 2)
	if got := wire.Marshal(g.Entry()); !bytes.Equal(got, entry) {
		t.Fatalf("gift entry: %x, want %x", got, entry)
	}
	box := le.AppendUint64(le.AppendUint16(append(le.AppendUint16(nil, 1), entry...), 0), 99)
	if got := wire.Marshal(NewGiftBox([]Gift{g}, nil, time.UnixMilli(99))); !bytes.Equal(got, box) {
		t.Fatalf("gift box: %x, want %x", got, box)
	}
	logs := le.AppendUint64(le.AppendUint64(le.AppendUint64(le.AppendUint16(nil, 1), 5), 6), 7)
	if got := wire.Marshal(GiftHistory{[]GiftLog{{Character: 5, At: 6, Gift: 7}}}); !bytes.Equal(got, logs) {
		t.Fatalf("gift history: %x, want %x", got, logs)
	}
}

// TestPlayRecord: the teachers keep 29 bits, the tournament records are
// empty, and saved play data that cannot be read gives an empty record.
func TestPlayRecord(t *testing.T) {
	st := PlayStats{FreeBattleCount: 4, Teachers: make([]uint32, 20), CurrentTeacher: 300}
	st.Teachers[0], st.Teachers[17] = 0xf0000001, 5
	p := NewPlayRecord(7, &st)
	if p.ID != 7 || p.FreeBattle != 4 || p.Teachers[0] != 0x10000001 || p.CurrentTeacher != 44 {
		t.Fatalf("record: %+v", p)
	}
	for _, r := range NewPlayRecord(0, nil).Tournaments {
		if r != noTournamentRecord {
			t.Fatal("tournament record not empty")
		}
	}
	if p := PlayRecordOf(8, []byte(`{"storageId":9,"playRecord":{"freeBattleCount":4}}`)); p.ID != 8 || p.FreeBattle != 4 {
		t.Fatalf("saved play data: %+v", p)
	}
	if p := PlayRecordOf(8, []byte("{")); p.ID != 8 || p.FreeBattle != 0 || p.Tournaments[0] != noTournamentRecord {
		t.Fatalf("unreadable play data: %+v", p)
	}
	if _, ok := ParsePlayData(nil); ok {
		t.Fatal("no play data")
	}
}
