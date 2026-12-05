package hallserver

import (
	"bytes"
	"testing"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/wire"
)

// The positions are encoded explicitly (appendPositions) rather than with
// the wire codec: these benchmarks measure both on a full answer (100
// avatars), and the decoding of an entry (with the codec).

// codecPositions is the answer of the positions server as the codec would
// encode it: the receiver's avatar, then the others.
type codecPositions struct {
	Self   hall.Avatar
	Others []hall.Avatar
}

func crowd() (hall.Avatar, []hall.Avatar) {
	self := hall.Avatar{ID: 1, X: 10, Y: 20, Z: 30, Pose: 4, Gear: 5, Extra1: [3]uint8{1, 2, 3}, Flags: 4, Extra2: [4]uint8{5, 6, 7, 8}}
	others := make([]hall.Avatar, hall.MaxSeen)
	for i := range others {
		others[i] = self
		others[i].ID = game.CharacterID(100 + i)
	}
	return self, others
}

// TestPositionsCodec checks that both encodings give the same bytes.
func TestPositionsCodec(t *testing.T) {
	self, others := crowd()
	if a, b := appendPositions(nil, self, others), wire.Marshal(codecPositions{self, others}); !bytes.Equal(a, b) {
		t.Fatalf("explicit %x\n   codec %x", a, b)
	}
	var a hall.Avatar
	if err := wire.Unmarshal(appendEntry(nil, &self), &a); err != nil || a != self {
		t.Fatalf("decode: %+v %v", a, err)
	}
}

func BenchmarkPositionsExplicit(b *testing.B) {
	self, others := crowd()
	b.ReportAllocs()
	for b.Loop() {
		appendPositions(make([]byte, 0, entrySize*(len(others)+1)+2), self, others)
	}
}

func BenchmarkPositionsCodec(b *testing.B) {
	self, others := crowd()
	b.ReportAllocs()
	for b.Loop() {
		wire.Marshal(codecPositions{self, others})
	}
}

func BenchmarkEntry(b *testing.B) {
	data := appendEntry(nil, &hall.Avatar{ID: 1, X: 10})
	b.ReportAllocs()
	for b.Loop() {
		parseEntry(data)
	}
}
