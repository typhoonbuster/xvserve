package api

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"xvserver/internal/game"
	"xvserver/internal/session"
)

// These tests check what a client that is not the game cannot do: write
// what it wants in the log, flood the server, learn the account of a
// stranger or leave values the other games cannot read.

// logged runs fn and returns what it wrote to the log.
func logged(fn func()) string {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	fn()
	return buf.String()
}

// TestUnknownRequestLog checks the log line of an unknown request: its
// path, which comes from the network, is quoted, and written once.
func TestUnknownRequestLog(t *testing.T) {
	srv := New(Config{}, openStore(t), session.NewRegistry(), fakePresence{})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	get := func(path string) {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	out := logged(func() {
		for i := 0; i < 3; i++ {
			get("/x%0aFORGED%20LINE%1b[2J")
		}
	})
	if strings.Count(out, "\n") != 1 || strings.Contains(out, "\x1b") || !strings.Contains(out, `x\nFORGED LINE\x1b[2J`) {
		t.Fatalf("log of an unknown request: %q", out)
	}
	// Many different unknown requests: a bounded number of lines.
	out = logged(func() {
		for i := 0; i < 3*maxUnknownLogged; i++ {
			get(fmt.Sprintf("/unknown/q%dz", i))
		}
	})
	if n := strings.Count(out, "\n"); n >= maxUnknownLogged {
		t.Fatalf("%d lines for unknown requests", n)
	}
}

// TestRefusalLog checks that refused requests cannot fill the log.
func TestRefusalLog(t *testing.T) {
	srv := New(Config{RequireSteamTicket: true}, openStore(t), session.NewRegistry(), fakePresence{})
	out := logged(func() {
		for i := 0; i < 500; i++ {
			apiCall(t, srv, nil, "GET getlobbylist", "")
		}
	})
	if n := strings.Count(out, "\n"); n > 40 {
		t.Fatalf("%d lines for 500 refused requests", n)
	}
}

// TestRequestRate checks that a session cannot send far more requests than
// a game does.
func TestRequestRate(t *testing.T) {
	reg := session.NewRegistry()
	srv := New(Config{Halls: []HallConfig{{ID: 1, MaxUser: 50}}}, openStore(t), reg, fakePresence{})
	a, b := reg.Login("000000000000000a", 1, "eu"), reg.Login("000000000000000b", 2, "eu")
	refused := 0
	logged(func() {
		for i := 0; i < 1000; i++ {
			if code, _ := apiCall(t, srv, a, "GET getlobbylist", ""); code == http.StatusTooManyRequests {
				refused++
			}
		}
	})
	if refused < 500 || refused == 1000 {
		t.Fatalf("%d of 1000 requests in a row refused", refused)
	}
	if code, _ := apiCall(t, srv, b, "GET getlobbylist", ""); code != http.StatusOK {
		t.Fatalf("another session: %d", code)
	}
}

// TestHallKeys checks the key enterlobby gives for the Hall servers: one
// for each player and each entry, or the configured one for everybody.
func TestHallKeys(t *testing.T) {
	enter := func(cfg Config) (keys []string) {
		cfg.Halls = []HallConfig{{ID: 1, MaxUser: 50}}
		reg := session.NewRegistry()
		srv := New(cfg, openStore(t), reg, fakePresence{})
		for _, acc := range []game.Account{"000000000000000a", "000000000000000b", "000000000000000a"} {
			uid, _ := srv.store.LogIn(acc)
			sess := reg.Login(acc, uid, "eu")
			_, b := apiCall(t, srv, sess, "GET enterlobby/0/1", "")
			m := object(t, b)
			if m["rt_key"] != m["nrt_key"] || len(m["rt_key"].(string)) != 32 || m["rt_key"] != reg.Get(sess).HallKey {
				t.Fatalf("keys of an entry: %v, session %q", m, reg.Get(sess).HallKey)
			}
			keys = append(keys, m["rt_key"].(string))
		}
		return keys
	}
	if k := enter(Config{}); k[0] == k[1] || k[0] == k[2] {
		t.Fatalf("players share a Hall key: %v", k)
	}
	if k := enter(Config{CipherKey: "00112233445566778899aabbccddeeff"}); k[0] != "00112233445566778899aabbccddeeff" || k[1] != k[0] {
		t.Fatalf("configured key: %v", k)
	}
}

// TestBoundedValues checks what the server keeps of the values a client
// sends and other games read.
func TestBoundedValues(t *testing.T) {
	reg := session.NewRegistry()
	srv := New(Config{}, openStore(t), reg, fakePresence{})
	uid, _ := srv.store.LogIn("000000000000000a")
	sess := reg.Login("000000000000000a", uid, "eu")
	character := func() (name string, race int) {
		_, ch, _ := srv.store.Lookup(characterFor(uid, 0))
		return ch.Name, ch.Race
	}
	apiCall(t, srv, sess, "POST updatecharacter/0", `{"data":{"basic":{"id":3,"name":"Name"}}}`)
	for _, race := range []string{"-1", "8", "123456789", "-123456789"} {
		apiCall(t, srv, sess, "POST updatecharacter/0", `{"data":{"basic":{"id":`+race+`,"name":"A\u001b[31m\u0000B\u007f\nC"}}}`)
		if name, got := character(); got != 3 || name != "A[31mBC" {
			t.Fatalf("after race %s: race %d, name %q", race, got, name)
		}
	}

	teachers := strings.TrimSuffix(strings.Repeat("7,", 30000), ",")
	if code, _ := apiCall(t, srv, sess, "POST update_playrecord", `{"storageId":1,"playRecord":{"teachers":[`+teachers+`]}}`); code != http.StatusOK {
		t.Fatalf("update_playrecord: %d", code)
	}
	saved, _ := srv.store.PlayRecord("000000000000000a")
	d, ok := game.ParsePlayData(saved)
	if !ok || len(d.Stats.Teachers) != len(game.PlayRecord{}.Teachers) || len(saved) > 2000 {
		t.Fatalf("play record kept: %d bytes, %d teachers", len(saved), len(d.Stats.Teachers))
	}
}
