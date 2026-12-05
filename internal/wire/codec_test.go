package wire

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

// charID and account are named types: the codec encodes them by their
// kind.
type (
	charID  uint64
	account string
)

type member struct {
	ID      charID
	Account account `wire:"16"`
}

type sample struct {
	A     uint8
	B     uint16
	C     uint32
	D     uint64
	E     int16
	F     bool
	Name  string `wire:"4"`
	Pair  [2]uint16
	List  []member
	Small []uint8 `wire:"count=u8"`
	Skip  int     `wire:"-"`
	Rest  []byte  `wire:"rest"`
}

func TestRoundTrip(t *testing.T) {
	in := sample{A: 1, B: 0x0203, C: 0x04050607, D: 0x08090a0b0c0d0e0f, E: -2, F: true, Name: "ab",
		Pair: [2]uint16{0x1011, 0x1213}, List: []member{{ID: 7, Account: "0110000100000001"}},
		Small: []uint8{9, 8}, Skip: 5, Rest: []byte{0xaa, 0xbb}}
	b := Marshal(in)
	want := []byte{1, 3, 2, 7, 6, 5, 4, 0xf, 0xe, 0xd, 0xc, 0xb, 0xa, 9, 8, 0xfe, 0xff, 1, 'a', 'b', 0, 0,
		0x11, 0x10, 0x13, 0x12, 1, 0, 7, 0, 0, 0, 0, 0, 0, 0}
	want = append(want, "0110000100000001"...)
	want = append(want, 2, 9, 8, 0xaa, 0xbb)
	if !bytes.Equal(b, want) {
		t.Fatalf("Marshal:\n got %x\nwant %x", b, want)
	}
	var out sample
	if err := Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	in.Skip = 0
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("Unmarshal: %+v, want %+v", out, in)
	}
}

func TestText(t *testing.T) {
	type s struct {
		T string `wire:"3"`
	}
	if b := Marshal(s{"abcdef"}); !bytes.Equal(b, []byte("abc")) {
		t.Fatalf("long text not cut: %q", b)
	}
	var out s
	if err := Unmarshal([]byte{'x', 0, 'y'}, &out); err != nil || out.T != "x" {
		t.Fatalf("text read up to the first zero: %q %v", out.T, err)
	}
}

func TestShortAndOptional(t *testing.T) {
	type req struct {
		From   uint64
		Target uint64 `wire:"optional"`
		Flag   uint8
	}
	var r req
	if err := Unmarshal([]byte{1, 0, 0}, &r); !errors.Is(err, ErrShort) {
		t.Fatalf("short message: %v", err)
	}
	r = req{}
	if err := Unmarshal(Marshal(struct{ From uint64 }{5}), &r); err != nil || r != (req{From: 5}) {
		t.Fatalf("missing optional fields: %+v %v", r, err)
	}
	r = req{}
	if err := Unmarshal(append(Marshal(struct{ From, Target uint64 }{5, 6}), 1, 0xff), &r); err != nil || r != (req{5, 6, 1}) {
		t.Fatalf("optional fields present, extra byte ignored: %+v %v", r, err)
	}
	var l struct{ List []uint64 }
	if err := Unmarshal([]byte{0xff, 0xff, 1}, &l); !errors.Is(err, ErrShort) {
		t.Fatalf("count larger than the message: %v", err)
	}
}

func TestPartial(t *testing.T) {
	type req struct {
		IDs []uint16 `wire:"optional,partial"`
	}
	for _, c := range []struct {
		in   []byte
		want []uint16
		err  error
	}{
		{nil, nil, nil}, // missing
		{[]byte{2, 0, 1, 0, 2, 0}, []uint16{1, 2}, nil},    // complete
		{[]byte{5, 0, 1, 0, 2, 0, 3}, []uint16{1, 2}, nil}, // fewer than announced
		{[]byte{1}, nil, ErrShort},                         // no count
	} {
		var r req
		if err := Unmarshal(c.in, &r); !errors.Is(err, c.err) || !reflect.DeepEqual(r.IDs, c.want) && len(r.IDs)+len(c.want) > 0 {
			t.Errorf("%x: %v %v, want %v %v", c.in, r.IDs, err, c.want, c.err)
		}
	}
}

func TestBadTypes(t *testing.T) {
	for _, v := range []any{
		struct{ S string }{},         // text without size
		struct{ M map[int]int }{},    // not a wire type
		struct{ unexported uint8 }{}, // unexported field
		struct {
			R []byte `wire:"rest"`
			X uint8
		}{}, // rest not last
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%T accepted", v)
				}
			}()
			Marshal(v)
		}()
	}
}

func TestOptionalPointer(t *testing.T) {
	type req struct {
		From uint64
		Flag *uint8  `wire:"optional"`
		ID   *uint64 // optional too, as it follows an optional field
	}
	var r req
	if err := Unmarshal(Marshal(struct{ From uint64 }{5}), &r); err != nil || r.From != 5 || r.Flag != nil || r.ID != nil {
		t.Fatalf("missing: %+v %v", r, err)
	}
	r = req{}
	if err := Unmarshal([]byte{5, 0, 0, 0, 0, 0, 0, 0, 0}, &r); err != nil || r.Flag == nil || *r.Flag != 0 || r.ID != nil {
		t.Fatalf("a zero is not a missing value: %+v %v", r, err)
	}
	r = req{}
	if err := Unmarshal([]byte{5, 0, 0, 0, 0, 0, 0, 0, 1, 2, 3}, &r); !errors.Is(err, ErrShort) {
		t.Fatalf("partly there: %v", err)
	}
	one, id := uint8(1), uint64(7)
	if b := Marshal(req{From: 5, Flag: &one, ID: &id}); !bytes.Equal(b, []byte{5, 0, 0, 0, 0, 0, 0, 0, 1, 7, 0, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("Marshal: %x", b)
	}
	if b := Marshal(req{From: 5}); !bytes.Equal(b, []byte{5, 0, 0, 0, 0, 0, 0, 0}) {
		t.Fatalf("nil pointers are not encoded: %x", b)
	}
}
