// Package wire converts between Go structs and the binary messages and
// records of the game, so that a struct declaration reads as the layout of
// its message (see Marshal). It is the only place where the server's Go
// values become bytes; the records themselves are declared where they are
// used (package game for those shared by the API and the Hall servers).
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// Marshal and Unmarshal convert between Go structs and the game's binary
// messages and records. The fields are written one after the other, in
// order, little-endian and without padding, so a struct declaration reads
// as the layout of its message:
//
//	uint8 .. uint64, int8 .. int64   fixed size (bool: one byte, 0 or 1)
//	[N]T                             N elements
//	string `wire:"N"`                N bytes of text, cut or zero-padded
//	[]T                              u16 count, then the elements
//	[]T `wire:"count=u8"`            the same with a u8 (or u32) count
//	[]T `wire:"partial"`             the same, but only the elements present
//	                                 are read when the count is larger
//	[]byte `wire:"rest"`             all the remaining bytes (last field)
//	struct                           its fields, in order
//	`wire:"optional"`                this field and the next ones may be
//	                                 missing at the end of a message: they
//	                                 are then left at zero
//	*T                               a T that may be missing: nil when an
//	                                 optional field is missing, and not
//	                                 encoded when nil (for optional fields)
//	`wire:"-"`                       not encoded
//
// Unmarshal ignores bytes left after the last field.

// ErrShort reports a message shorter than its layout.
var ErrShort = errors.New("wire: message too short")

// Marshal encodes v (a struct or a pointer to one).
func Marshal(v any) []byte { return Append(nil, v) }

// Append encodes v at the end of b.
func Append(b []byte, v any) []byte {
	rv := reflect.Indirect(reflect.ValueOf(v))
	return codecOf(rv.Type()).encode(b, rv)
}

// Unmarshal decodes b into v, a pointer to a struct.
func Unmarshal(b []byte, v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("wire: Unmarshal needs a non-nil pointer")
	}
	_, err := codecOf(rv.Elem().Type()).decode(b, rv.Elem())
	return err
}

// codec encodes and decodes one Go type.
type codec interface {
	encode(b []byte, v reflect.Value) []byte
	// decode reads v from the start of b and returns the rest.
	decode(b []byte, v reflect.Value) ([]byte, error)
}

var codecs sync.Map // reflect.Type -> codec

func codecOf(t reflect.Type) codec {
	if c, ok := codecs.Load(t); ok {
		return c.(codec)
	}
	c, err := build(t, "")
	if err != nil {
		panic(err) // a programming error: the type cannot be encoded
	}
	codecs.Store(t, c)
	return c
}

// build makes the codec of type t with the field tag tag.
func build(t reflect.Type, tag string) (codec, error) {
	switch t.Kind() {
	case reflect.Bool, reflect.Uint8, reflect.Int8:
		return intCodec{1}, nil
	case reflect.Uint16, reflect.Int16:
		return intCodec{2}, nil
	case reflect.Uint32, reflect.Int32:
		return intCodec{4}, nil
	case reflect.Uint64, reflect.Int64:
		return intCodec{8}, nil
	case reflect.String:
		n, err := strconv.Atoi(tag)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("wire: string needs its size as tag, as in `wire:\"16\"` (%v)", t)
		}
		return textCodec{n}, nil
	case reflect.Array:
		elem, err := build(t.Elem(), "")
		if err != nil {
			return nil, err
		}
		return arrayCodec{elem}, nil
	case reflect.Slice:
		if tag == "rest" {
			if t.Elem().Kind() != reflect.Uint8 {
				return nil, fmt.Errorf("wire: rest needs []byte (%v)", t)
			}
			return restCodec{}, nil
		}
		c := sliceCodec{count: 2}
		for _, o := range strings.Split(tag, ",") {
			switch o {
			case "", "count=u16":
			case "count=u8":
				c.count = 1
			case "count=u32":
				c.count = 4
			case "partial":
				c.partial = true
			default:
				return nil, fmt.Errorf("wire: unknown slice tag %q (%v)", tag, t)
			}
		}
		elem, err := build(t.Elem(), "")
		if err != nil {
			return nil, err
		}
		c.elem = elem
		return c, nil
	case reflect.Struct:
		return buildStruct(t)
	case reflect.Pointer:
		elem, err := build(t.Elem(), tag)
		if err != nil {
			return nil, err
		}
		return pointerCodec{elem}, nil
	}
	return nil, fmt.Errorf("wire: cannot encode %v", t)
}

type field struct {
	index    int
	optional bool // this field and the next ones may be missing
	c        codec
}

type structCodec []field

func buildStruct(t reflect.Type) (codec, error) {
	var s structCodec
	optional := false
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("wire")
		if tag == "-" {
			continue
		}
		if !f.IsExported() {
			return nil, fmt.Errorf("wire: unexported field %s.%s (tag it `wire:\"-\"`)", t, f.Name)
		}
		var opts []string
		for _, o := range strings.Split(tag, ",") {
			if o == "optional" {
				optional = true
			} else if o != "" {
				opts = append(opts, o)
			}
		}
		c, err := build(f.Type, strings.Join(opts, ","))
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		if _, rest := c.(restCodec); rest && i != t.NumField()-1 {
			return nil, fmt.Errorf("wire: %s.%s: rest must be the last field", t, f.Name)
		}
		s = append(s, field{i, optional, c})
	}
	return s, nil
}

func (s structCodec) encode(b []byte, v reflect.Value) []byte {
	for _, f := range s {
		b = f.c.encode(b, v.Field(f.index))
	}
	return b
}

func (s structCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	for _, f := range s {
		if f.optional && len(b) == 0 {
			return b, nil
		}
		var err error
		if b, err = f.c.decode(b, v.Field(f.index)); err != nil {
			return b, err
		}
	}
	return b, nil
}

type intCodec struct{ size int }

func (c intCodec) encode(b []byte, v reflect.Value) []byte {
	var u uint64
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			u = 1
		}
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		u = uint64(v.Int())
	default:
		u = v.Uint()
	}
	switch c.size {
	case 1:
		return append(b, byte(u))
	case 2:
		return binary.LittleEndian.AppendUint16(b, uint16(u))
	case 4:
		return binary.LittleEndian.AppendUint32(b, uint32(u))
	}
	return binary.LittleEndian.AppendUint64(b, u)
}

func (c intCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	if len(b) < c.size {
		return b, ErrShort
	}
	var u uint64
	switch c.size {
	case 1:
		u = uint64(b[0])
	case 2:
		u = uint64(binary.LittleEndian.Uint16(b))
	case 4:
		u = uint64(binary.LittleEndian.Uint32(b))
	default:
		u = binary.LittleEndian.Uint64(b)
	}
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(u != 0)
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(u) << (64 - 8*c.size) >> (64 - 8*c.size)) // sign-extended
	default:
		v.SetUint(u)
	}
	return b[c.size:], nil
}

type textCodec struct{ size int }

func (c textCodec) encode(b []byte, v reflect.Value) []byte {
	start := len(b)
	b = append(b, make([]byte, c.size)...)
	copy(b[start:], v.String())
	return b
}

func (c textCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	if len(b) < c.size {
		return b, ErrShort
	}
	text := b[:c.size]
	if i := strings.IndexByte(string(text), 0); i >= 0 {
		text = text[:i]
	}
	v.SetString(string(text))
	return b[c.size:], nil
}

type arrayCodec struct{ elem codec }

func (c arrayCodec) encode(b []byte, v reflect.Value) []byte {
	for i := 0; i < v.Len(); i++ {
		b = c.elem.encode(b, v.Index(i))
	}
	return b
}

func (c arrayCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	for i := 0; i < v.Len(); i++ {
		var err error
		if b, err = c.elem.decode(b, v.Index(i)); err != nil {
			return b, err
		}
	}
	return b, nil
}

type sliceCodec struct {
	count   int  // size of the count: 1, 2 or 4 bytes
	partial bool // read the elements present when the count is larger
	elem    codec
}

func (c sliceCodec) encode(b []byte, v reflect.Value) []byte {
	n := uint64(v.Len())
	b = intCodec{c.count}.encode(b, reflect.ValueOf(n))
	for i := 0; i < v.Len(); i++ {
		b = c.elem.encode(b, v.Index(i))
	}
	return b
}

func (c sliceCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	var n uint64
	b, err := intCodec{c.count}.decode(b, reflect.ValueOf(&n).Elem())
	if err != nil {
		return b, err
	}
	if n > uint64(len(b)) { // every element takes at least one byte
		if !c.partial {
			return b, ErrShort
		}
		n = uint64(len(b))
	}
	s := reflect.MakeSlice(v.Type(), int(n), int(n))
	for i := 0; i < int(n); i++ {
		rest, err := c.elem.decode(b, s.Index(i))
		if err != nil {
			if c.partial && errors.Is(err, ErrShort) {
				s = s.Slice(0, i) // the elements present
				break
			}
			return rest, err
		}
		b = rest
	}
	v.Set(s)
	return b, nil
}

type restCodec struct{}

func (restCodec) encode(b []byte, v reflect.Value) []byte { return append(b, v.Bytes()...) }

func (restCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	v.SetBytes(append([]byte(nil), b...))
	return nil, nil
}

// pointerCodec encodes the value of a pointer, nothing for nil, and decodes
// into a new value: with `wire:"optional"`, a pointer field tells a missing
// value (nil) from a zero.
type pointerCodec struct{ elem codec }

func (c pointerCodec) encode(b []byte, v reflect.Value) []byte {
	if v.IsNil() {
		return b
	}
	return c.elem.encode(b, v.Elem())
}

func (c pointerCodec) decode(b []byte, v reflect.Value) ([]byte, error) {
	p := reflect.New(v.Type().Elem())
	rest, err := c.elem.decode(b, p.Elem())
	if err != nil {
		return rest, err
	}
	v.Set(p)
	return rest, nil
}
