package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Wire format of one obd TCP packet (all integers little-endian):
//
//	u16 outerLen | outer[outerLen]
//
// For normal packets outer = Encrypt(inner), with
//
//	inner = u16 dataLen | data[dataLen] | u16 checksum
//
// and checksum = ^(sum of the data bytes taken as signed chars).
//
// The "HELLO" that opens a connection is not encrypted and has no inner
// header: outer = "HELLO" | u64 id (13 bytes). The game sends it first, with
// the id of its character, so that the server knows whose key encrypts what
// follows; the server answers the same 13 bytes. Encrypted packets are
// whole AES blocks, so a 13-byte packet is never one of them.

const helloLen = 13

// Checksum computes the obd packet checksum.
func Checksum(data []byte) uint16 {
	var s int32
	for _, b := range data {
		s += int32(int8(b))
	}
	return ^uint16(s)
}

// Packet is a decoded TCP packet.
type Packet struct {
	Hello   bool // a HELLO, of the character HelloID
	HelloID uint64
	Data    []byte // payload (without inner header) for normal packets
}

// MaxPacket is the largest outer length of the format.
const MaxPacket = 0xffff

// MaxClientPacket bounds the packets accepted from games: their largest
// messages (chat, character data) are far smaller.
const MaxClientPacket = 8 << 10

// ReadPacket reads one packet (a HELLO, or a normal packet encrypted with c)
// whose outer length is at most max.
func ReadPacket(r io.Reader, c *Cipher, max int) (*Packet, error) {
	sealed, err := ReadSealed(r, max)
	if err != nil {
		return nil, err
	}
	return Open(sealed, c)
}

// ReadSealed reads one packet as it travels: the server reads the packets of
// a game this way, as it only knows their key after the HELLO.
func ReadSealed(r io.Reader, max int) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.LittleEndian.Uint16(hdr[:]))
	if n == 0 {
		return nil, errors.New("empty packet")
	}
	if n > max {
		return nil, fmt.Errorf("packet too large (%d bytes)", n)
	}
	outer := make([]byte, n)
	if _, err := io.ReadFull(r, outer); err != nil {
		return nil, err
	}
	return outer, nil
}

// Open decodes a packet read by ReadSealed: a HELLO, which travels in
// clear, or a normal packet, decrypted with c. Without a key (nil) only a
// HELLO can be read.
func Open(outer []byte, c *Cipher) (*Packet, error) {
	if len(outer) == helloLen && bytes.HasPrefix(outer, []byte("HELLO")) {
		return &Packet{Hello: true, HelloID: binary.LittleEndian.Uint64(outer[5:])}, nil
	}
	if c == nil {
		return nil, errors.New("no key for this packet")
	}
	inner, err := c.Decrypt(outer)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	if len(inner) < 4 {
		return nil, errors.New("inner packet too short")
	}
	dl := int(binary.LittleEndian.Uint16(inner))
	if dl+4 > len(inner) {
		return nil, fmt.Errorf("inner length %d > %d", dl, len(inner)-4)
	}
	data := inner[2 : 2+dl]
	chk := binary.LittleEndian.Uint16(inner[2+dl:])
	if chk != Checksum(data) {
		return nil, fmt.Errorf("bad checksum %04x != %04x", chk, Checksum(data))
	}
	return &Packet{Data: data}, nil
}

// EncodePacket builds a normal (non-HELLO) packet.
func EncodePacket(c *Cipher, data []byte) []byte {
	inner := make([]byte, 0, len(data)+4)
	inner = binary.LittleEndian.AppendUint16(inner, uint16(len(data)))
	inner = append(inner, data...)
	inner = binary.LittleEndian.AppendUint16(inner, Checksum(data))
	outer := c.Encrypt(inner)
	out := binary.LittleEndian.AppendUint16(nil, uint16(len(outer)))
	return append(out, outer...)
}

// EncodeHello builds a HELLO: the one a game opens its connection with, and
// the server's answer, which is the same packet.
func EncodeHello(id uint64) []byte {
	out := binary.LittleEndian.AppendUint16(nil, helloLen)
	out = append(out, "HELLO"...)
	return binary.LittleEndian.AppendUint64(out, id)
}

// Header is the common header of RT/NRT command payloads:
//
//	u64 timestamp | u16 state | u16 cmdId | u16 extra
type Header struct {
	Timestamp uint64
	State     uint16
	Cmd       uint16
	Extra     uint16
}

// HeaderSize is the size of Header on the wire.
const HeaderSize = 14

// ParseHeader decodes the command header of a payload.
func ParseHeader(data []byte) (Header, bool) {
	if len(data) < HeaderSize {
		return Header{}, false
	}
	le := binary.LittleEndian
	return Header{
		Timestamp: le.Uint64(data),
		State:     le.Uint16(data[8:]),
		Cmd:       le.Uint16(data[10:]),
		Extra:     le.Uint16(data[12:]),
	}, true
}

// Append encodes the header.
func (h Header) Append(b []byte) []byte {
	le := binary.LittleEndian
	b = le.AppendUint64(b, h.Timestamp)
	b = le.AppendUint16(b, h.State)
	b = le.AppendUint16(b, h.Cmd)
	return le.AppendUint16(b, h.Extra)
}
