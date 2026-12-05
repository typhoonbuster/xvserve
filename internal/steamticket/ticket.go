// Package steamticket checks Steam auth session tickets offline.
//
// The game sends the ticket returned by ISteamUser::GetAuthSessionTicket in
// the "ticketBytes" field of its authorize request. That ticket embeds an app
// ownership ticket signed by Steam (RSA-1024, PKCS#1 v1.5, SHA-1), which
// proves that the player is the owner of the SteamID it claims and owns the
// game, without contacting Steam:
//
//	u32 len | GC token section
//	u32 len | session header section
//	u32 total length of the ownership ticket
//	ownership ticket: u32 len | u32 version | u64 steamid | u32 appid |
//	                  u32 external ip | u32 internal ip | u32 flags |
//	                  u32 time issued | u32 time expires | ...
//	signature (128 bytes) over the first "len" bytes of the ownership ticket
package steamticket

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

// ValvePublicKey is Steam's public key for app ownership tickets, as
// published in open-source Steam libraries.
const ValvePublicKey = `-----BEGIN PUBLIC KEY-----
MIGdMA0GCSqGSIb3DQEBAQUAA4GLADCBhwKBgQDf7BrWLBBmLBc1OhSwfFkRf53T
2Ct64+AVzRkeRuh7h3SiGEYxqQMUeYKO6UWiSRKpI2hzic9pobFhRr3Bvr/WARvY
gdTckPv+T1JzZsuVcNfFjrocejN1oWI0Rrtgt4Bo+hOneoo3S57G9F1fOpn5nsQ6
6WOiu4gZKODnFMBCiQIBEQ==
-----END PUBLIC KEY-----`

// ParseKey decodes a PEM RSA public key.
func ParseKey(p string) (*rsa.PublicKey, error) {
	b, _ := pem.Decode([]byte(p))
	if b == nil {
		return nil, errors.New("steamticket: bad PEM key")
	}
	k, err := x509.ParsePKIXPublicKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("steamticket: not an RSA key")
	}
	return rk, nil
}

// Ticket is the verified content of an ownership ticket.
type Ticket struct {
	SteamID uint64
	AppID   uint32
	Expires time.Time
}

const sigLen = 128

// clockSkew is how late after its expiry date a ticket is still accepted:
// the clock of the server may be a little off.
const clockSkew = time.Hour

// Verify decodes a hex auth session ticket and checks its Steam signature,
// the app id and the expiry date (within clockSkew).
func Verify(ticketHex string, appID uint32, key *rsa.PublicKey, now time.Time) (Ticket, error) {
	var t Ticket
	if len(ticketHex) == 0 || len(ticketHex) > 4096 {
		return t, errors.New("missing or oversized ticket")
	}
	b, err := hex.DecodeString(ticketHex)
	if err != nil {
		return t, fmt.Errorf("ticket is not hex: %w", err)
	}
	le := binary.LittleEndian
	o := 0
	for i := 0; i < 2; i++ { // GC token, session header
		if o+4 > len(b) {
			return t, errors.New("truncated ticket")
		}
		n := int(le.Uint32(b[o:]))
		if n < 0 || o+4+n > len(b) {
			return t, errors.New("truncated ticket")
		}
		o += 4 + n
	}
	if o+4 > len(b) {
		return t, errors.New("no ownership ticket")
	}
	o += 4 // total length of the ownership ticket
	if o+4 > len(b) {
		return t, errors.New("truncated ownership ticket")
	}
	n := int(le.Uint32(b[o:]))
	if n < 40 || o+n+sigLen > len(b) {
		return t, errors.New("truncated ownership ticket")
	}
	signed := b[o : o+n]
	sig := b[o+n : o+n+sigLen]
	h := sha1.Sum(signed)
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA1, h[:], sig); err != nil {
		return t, errors.New("invalid Steam signature")
	}
	t.SteamID = le.Uint64(signed[8:])
	t.AppID = le.Uint32(signed[16:])
	t.Expires = time.Unix(int64(le.Uint32(signed[36:])), 0)
	if t.AppID != appID {
		return t, fmt.Errorf("ticket is for app %d", t.AppID)
	}
	if now.After(t.Expires.Add(clockSkew)) {
		return t, errors.New("expired ticket")
	}
	return t, nil
}

// UsernameOf returns the "username" the game derives from a SteamID: the 16
// hex digits of its little-endian bytes.
func UsernameOf(steamID uint64) string {
	return hex.EncodeToString(binary.LittleEndian.AppendUint64(nil, steamID))
}
