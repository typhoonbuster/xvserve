package steamticket

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"
)

// makeTicket builds an auth session ticket signed with key.
func makeTicket(t *testing.T, key *rsa.PrivateKey, steamID uint64, appID uint32, expires time.Time) string {
	le := binary.LittleEndian
	var b []byte
	b = le.AppendUint32(b, 20)
	b = append(b, make([]byte, 20)...) // GC token
	b = le.AppendUint32(b, 24)
	b = append(b, make([]byte, 24)...) // session header
	own := le.AppendUint32(nil, 0)     // length, patched below
	own = le.AppendUint32(own, 4)      // version
	own = le.AppendUint64(own, steamID)
	own = le.AppendUint32(own, appID)
	own = append(own, make([]byte, 12)...) // external IP, internal IP, flags
	own = le.AppendUint32(own, uint32(expires.Add(-21*24*time.Hour).Unix()))
	own = le.AppendUint32(own, uint32(expires.Unix()))
	own = append(own, make([]byte, 8)...)
	le.PutUint32(own, uint32(len(own)))
	h := sha1.Sum(own)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, h[:])
	if err != nil {
		t.Fatal(err)
	}
	b = le.AppendUint32(b, uint32(len(own)+len(sig)))
	b = append(b, own...)
	b = append(b, sig...)
	return hex.EncodeToString(b)
}

func TestVerify(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 1024)
	now := time.Now()
	const id = 76561197960287930
	good := makeTicket(t, key, id, 323470, now.Add(time.Hour))

	tk, err := Verify(good, 323470, &key.PublicKey, now)
	if err != nil || tk.SteamID != id || tk.AppID != 323470 {
		t.Fatalf("valid ticket: %+v %v", tk, err)
	}
	if UsernameOf(id) != "ba56000001001001" {
		t.Fatalf("username %s", UsernameOf(id))
	}
	cases := map[string]string{
		"other app":   makeTicket(t, key, id, 1, now.Add(time.Hour)),
		"expired":     makeTicket(t, key, id, 323470, now.Add(-2*time.Hour)),
		"wrong key":   makeTicket(t, other, id, 323470, now.Add(time.Hour)),
		"empty":       "",
		"not hex":     "zz",
		"truncated":   good[:200],
		"short":       "01000000",
		"huge length": "ffffffff00",
	}
	// A clock a little off does not turn a ticket down.
	if _, err := Verify(makeTicket(t, key, id, 323470, now.Add(-30*time.Minute)), 323470, &key.PublicKey, now); err != nil {
		t.Errorf("ticket expired half an hour ago: %v", err)
	}
	// Tamper with the SteamID inside a valid ticket.
	b, _ := hex.DecodeString(good)
	b[4+20+4+24+4+8] ^= 1
	cases["tampered"] = hex.EncodeToString(b)
	for name, tk := range cases {
		if _, err := Verify(tk, 323470, &key.PublicKey, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValveKey(t *testing.T) {
	if _, err := ParseKey(ValvePublicKey); err != nil {
		t.Fatal(err)
	}
}
