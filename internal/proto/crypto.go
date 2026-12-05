// Package proto implements the wire format of the Silicon Studio "obd" TCP
// sessions used by Dragon Ball Xenoverse for its real-time (RT, "agent") and
// non-real-time (NRT) lobby servers.
package proto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
)

// Cipher is the session cipher handed to the game through the
// "rt_key"/"nrt_key" fields of the enterlobby response: AES-128-CBC with a
// zero IV (a fresh cipher is built for every packet by the game) and PKCS#7
// padding. The game encrypts every packet of a Hall session but the HELLO
// that opens it.
type Cipher struct {
	block cipher.Block
	Key   []byte
}

// keySize is the size of the session key: AES-128, as the game uses.
const keySize = 16

// NewCipher builds a cipher from a hex key of exactly 32 digits.
func NewCipher(hexKey string) (*Cipher, error) {
	k, err := hex.DecodeString(hexKey)
	if err != nil || len(k) != keySize {
		return nil, errors.New("the key must be 32 hex digits (AES-128)")
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return &Cipher{block: b, Key: k}, nil
}

// HexKey returns the key as the game expects it in JSON.
func (c *Cipher) HexKey() string { return hex.EncodeToString(c.Key) }

var zeroIV = make([]byte, aes.BlockSize)

// Encrypt pads and encrypts plain.
func (c *Cipher) Encrypt(plain []byte) []byte {
	n := aes.BlockSize - len(plain)%aes.BlockSize
	buf := make([]byte, len(plain)+n)
	copy(buf, plain)
	copy(buf[len(plain):], bytes.Repeat([]byte{byte(n)}, n))
	cipher.NewCBCEncrypter(c.block, zeroIV).CryptBlocks(buf, buf)
	return buf
}

// Decrypt decrypts and unpads data.
func (c *Cipher) Decrypt(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("aes: bad ciphertext length")
	}
	buf := make([]byte, len(data))
	cipher.NewCBCDecrypter(c.block, zeroIV).CryptBlocks(buf, data)
	n := int(buf[len(buf)-1])
	if n == 0 || n > aes.BlockSize || n > len(buf) {
		return nil, errors.New("aes: bad padding")
	}
	for _, p := range buf[len(buf)-n:] {
		if int(p) != n {
			return nil, errors.New("aes: bad padding")
		}
	}
	return buf[:len(buf)-n], nil
}
