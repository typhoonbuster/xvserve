package proto

import (
	"bytes"
	"testing"
)

func TestChecksum(t *testing.T) {
	// ^(sum of signed chars)
	if got := Checksum([]byte{1, 2, 3}); got != ^uint16(6) {
		t.Fatalf("got %04x", got)
	}
	if got := Checksum([]byte{0xff}); got != ^uint16(0xffff) { // -1
		t.Fatalf("signed: got %04x", got)
	}
}

func TestRoundTrip(t *testing.T) {
	c, err := NewCipher("00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("hello world, this is a payload of more than one block")
	p, err := ReadPacket(bytes.NewReader(EncodePacket(c, data)), c, MaxPacket)
	if err != nil {
		t.Fatal(err)
	}
	if p.Hello || !bytes.Equal(p.Data, data) {
		t.Fatalf("mismatch: %+v", p)
	}
	// The HELLO of a game and the server's answer: the same packet, in
	// clear, read with or without a key.
	hello := append([]byte{13, 0}, "HELLO\x88\x77\x66\x55\x44\x33\x22\x11"...)
	if h := EncodeHello(0x1122334455667788); !bytes.Equal(h, hello) {
		t.Fatalf("HELLO framing: %x", h)
	}
	for _, key := range []*Cipher{c, nil} {
		p, err = ReadPacket(bytes.NewReader(hello), key, MaxPacket)
		if err != nil || !p.Hello || p.HelloID != 0x1122334455667788 {
			t.Fatalf("HELLO: %+v %v", p, err)
		}
	}
	// A game never encrypts its HELLO: one that is encrypted is not a packet.
	if _, err := Open(c.Encrypt(hello[2:]), c); err == nil {
		t.Fatal("encrypted HELLO accepted")
	}
	// Nothing else is read without a key.
	if _, err := ReadPacket(bytes.NewReader(EncodePacket(c, data)), nil, MaxPacket); err == nil {
		t.Fatal("packet read without a key")
	}
	// Packets longer than the limit are refused.
	if _, err := ReadPacket(bytes.NewReader(EncodePacket(c, data)), c, 32); err == nil {
		t.Fatal("packet over the limit accepted")
	}
}

func TestAESPadding(t *testing.T) {
	c, _ := NewCipher("000102030405060708090a0b0c0d0e0f")
	for n := 0; n < 40; n++ {
		in := bytes.Repeat([]byte{byte(n)}, n)
		enc := c.Encrypt(in)
		if len(enc)%16 != 0 || len(enc) <= n {
			t.Fatalf("len %d -> %d", n, len(enc))
		}
		out, err := c.Decrypt(enc)
		if err != nil || !bytes.Equal(in, out) {
			t.Fatalf("n=%d: %v", n, err)
		}
	}
}

// TestCipherKey checks that only AES-128 keys (32 hex digits) are accepted.
func TestCipherKey(t *testing.T) {
	for _, k := range []string{
		"", "none", "00112233",
		"zz112233445566778899aabbccddeeff",                                 // not hex
		"00112233445566778899aabbccddeeff0011223344556677",                 // AES-192
		"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff", // AES-256
	} {
		if _, err := NewCipher(k); err == nil {
			t.Errorf("key %q accepted", k)
		}
	}
	c, err := NewCipher("00112233445566778899AABBCCDDEEFF")
	if err != nil || c.HexKey() != "00112233445566778899aabbccddeeff" {
		t.Fatalf("AES-128 key: %v", err)
	}
}
