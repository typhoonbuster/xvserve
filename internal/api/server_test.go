package api

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"xvserver/internal/game"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// fakePresence reports a fixed number of connected players per Hall.
type fakePresence map[game.HallID]int

func (p fakePresence) PlayersIn(hall game.HallID) int { return p[hall] }
func (p fakePresence) InHall(game.CharacterID) bool   { return false }
func (p fakePresence) NotifyGift([]game.Account)      {}

// openStore opens an empty store for a test.
func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// apiCall sends "METHOD path" (path under /BirdLoginServer/) with body in
// the session sess (nil: none) and returns the status and the answer.
func apiCall(t *testing.T, s *Server, sess *session.Session, methodPath, body string) (int, []byte) {
	t.Helper()
	method, path, _ := strings.Cut(methodPath, " ")
	req := httptest.NewRequest(method, "/BirdLoginServer/"+path, strings.NewReader(body))
	if sess != nil {
		req.Header.Set("Authorization", `OAuth oauth_token="`+sess.OAuthToken+`"`)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// object decodes a JSON answer and checks its "result".
func object(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m["result"] != "OK" {
		t.Fatalf("answer %s: %v", b, err)
	}
	return m
}

// unframe checks the framing of a binary answer (length, checksum) and
// returns its data.
func unframe(t *testing.T, b []byte) []byte {
	t.Helper()
	le := binary.LittleEndian
	if len(b) < 4 {
		t.Fatalf("not a binary answer: %q", b)
	}
	n := int(le.Uint16(b))
	if len(b) != 2+n+2 || le.Uint16(b[2+n:]) != proto.Checksum(b[2:2+n]) {
		t.Fatalf("bad framing: %x", b)
	}
	return b[2 : 2+n]
}

// TestLoginSequence replays the requests of the game's log-in: authorize,
// getlobbylist, update_playrecord, get/clear_training_result,
// updatecharacter, enterlobby | get_cid, get_playrecords, get_winner_list.
func TestLoginSequence(t *testing.T) {
	srv := New(Config{PublicHost: "10.0.0.1", RTPort: 8001, NRTPort: 8002, CipherKey: "00112233445566778899aabbccddeeff",
		Halls: []HallConfig{{ID: 1, MaxUser: 50}}}, openStore(t), session.NewRegistry(), fakePresence{1: 3})

	token := ""
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/BirdLoginServer/"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", `OAuth oauth_consumer_key="x",oauth_token="`+token+`",oauth_version="1.0"`)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", path, rec.Code, rec.Body.Bytes())
		}
		return rec
	}
	call := func(method, path, body string) map[string]any { return object(t, do(method, path, body).Body.Bytes()) }

	// The game's JSON writer leaves a trailing comma: make sure we still accept it.
	rec := do("POST", "authorize", "{\n\t\"os\" : \"steam\",\n\t\"api_version\":\"1.0\",\n\t\"region\" : \"eu\",\n\t\"username\" : \"0110000100000001\",\n\t\"ticketBytes\" : \"\",\n}")
	// The game matches the response headers case-sensitively: the keys must be
	// exactly "oauth_token" and "oauth_token_secret", not Go's canonical form.
	h := rec.Header()
	if len(h["oauth_token"]) != 1 || h["oauth_token"][0] == "" || len(h["oauth_token_secret"]) != 1 {
		t.Fatalf("oauth headers: %v", h)
	}
	token = h["oauth_token"][0]
	if m := object(t, rec.Body.Bytes()); m["uid"] == nil || m["storageID"] == nil {
		t.Fatalf("authorize: %s", rec.Body.Bytes())
	}

	m := call("GET", "getlobbylist", "")
	area := m["area"].([]any)[0].(map[string]any)
	if area["aid"].(float64) != 1 || area["numUser"].(float64) != 3 || area["maxUser"].(float64) != float64(advertisedMax(50)) {
		t.Fatalf("lobby: %v", area)
	}
	call("POST", "update_playrecord", `{"storageId":7,"playRecord":{"tpqClearCount":5,"teachers":[1,2,3]}}`)
	call("POST", "updatecharacter/0", `{"renew":true,"data":{"basic":{"id":1,"name":"PlayerA"}}}`)
	m = call("GET", "enterlobby/0/1", "")
	if len(m["token"].(string)) != 32 || m["rt_key"] != "00112233445566778899aabbccddeeff" || m["rt_host"] != "10.0.0.1" {
		t.Fatalf("enterlobby: %v", m)
	}
	id := uint64(m["cid"].(float64))

	d := unframe(t, do("POST", "get_playrecords", `{"ids":[`+jsonU64(id)+`]}`).Body.Bytes())
	if binary.LittleEndian.Uint16(d) != 1 || binary.LittleEndian.Uint64(d[2:]) != id || binary.LittleEndian.Uint16(d[10:]) != 5 {
		t.Fatalf("playrecords content: %x", d[:16])
	}
	call("GET", "get_winner_list", "")
}

func jsonU64(v uint64) string { b, _ := json.Marshal(v); return string(b) }

// gameTolerance is the share of maxUser from which the game finds a Hall full.
const gameTolerance = 0.9

// TestSequentialHalls checks that only the first Hall with room is offered,
// and that the advertised capacity lets the game fill it completely despite
// its 90 % tolerance.
func TestSequentialHalls(t *testing.T) {
	p := fakePresence{}
	reg := session.NewRegistry()
	srv := New(Config{Halls: []HallConfig{{ID: 1, MaxUser: 3}, {ID: 2, MaxUser: 3}, {ID: 3, MaxUser: 3}}},
		openStore(t), reg, p)
	sess := reg.Login("0000000000000001", 1, "eu")
	offered := func() int {
		_, b := apiCall(t, srv, sess, "GET getlobbylist", "")
		areas := object(t, b)["area"].([]any)
		if len(areas) == 0 {
			return 0
		}
		return int(areas[0].(map[string]any)["aid"].(float64))
	}
	if h := offered(); h != 1 {
		t.Fatalf("empty server: Hall %d", h)
	}
	p[1] = 2
	if h := offered(); h != 1 {
		t.Fatalf("Hall 1 not full yet: Hall %d", h)
	}
	p[1] = 3
	if h := offered(); h != 2 {
		t.Fatalf("Hall 1 full: Hall %d", h)
	}
	p[1], p[2] = 2, 3 // a player left Hall 1: it is filled again first
	if h := offered(); h != 1 {
		t.Fatalf("Hall 1 has room again: Hall %d", h)
	}
	p[1], p[2], p[3] = 3, 3, 3
	if h := offered(); h != 0 {
		t.Fatalf("all full: Hall %d", h)
	}
	// The game accepts a Hall while numUser < round(maxUser * 0.9).
	for c := 1; c <= 1000; c++ {
		adv := advertisedMax(c)
		lim := int(float64(adv)*gameTolerance + 0.5)
		if c-1 >= lim {
			t.Fatalf("capacity %d: advertised %d rejects the last place", c, adv)
		}
	}
}

// TestReservations checks that players between enterlobby and the
// connection to the Hall servers count in the Hall load.
func TestReservations(t *testing.T) {
	reg := session.NewRegistry()
	srv := New(Config{Halls: []HallConfig{{ID: 1, MaxUser: 2}, {ID: 2, MaxUser: 2}}}, openStore(t), reg, fakePresence{})
	for i, acc := range []game.Account{"0000000000000001", "0000000000000002", "0000000000000003"} {
		s := reg.Login(acc, uint64(i+1), "eu")
		if code, b := apiCall(t, srv, s, "GET enterlobby/0/1", ""); code != http.StatusOK {
			t.Fatalf("enterlobby: %d %s", code, b)
		}
		want := game.HallID(1)
		if i == 2 {
			want = 2 // Hall 1 is full (two reservations)
		}
		if got := reg.Get(s).Hall; got != want {
			t.Fatalf("player %d: Hall %d, want %d", i+1, got, want)
		}
	}
}

// TestSecurity checks the access rules of the API.
func TestSecurity(t *testing.T) {
	reg := session.NewRegistry()
	srv := New(Config{Halls: []HallConfig{{ID: 1, MaxUser: 2}}, RequireSteamTicket: true}, openStore(t), reg, fakePresence{})
	ts := httptest.NewServer(srv)
	defer ts.Close()
	status := func(method, path, token, body string) int {
		req, _ := http.NewRequest(method, ts.URL+"/BirdLoginServer/"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", `OAuth oauth_token="`+token+`"`)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := status("GET", "getlobbylist", "", ""); c != http.StatusUnauthorized {
		t.Fatalf("no session: %d", c)
	}
	if c := status("GET", "getlobbylist", "0123456789abcdef", ""); c != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d", c)
	}
	if c := status("POST", "authorize", "", `{"username":"0110000100000001","ticketBytes":""}`); c != http.StatusUnauthorized {
		t.Fatalf("missing Steam ticket: %d", c)
	}
	if c := status("POST", "authorize", "", `{"username":"../../etc","ticketBytes":""}`); c != http.StatusUnauthorized {
		t.Fatalf("bad username: %d", c)
	}
	a := reg.Login("0000000000000001", 1, "eu")
	big := strings.Repeat("x", maxBody+10)
	if c := status("POST", "update_playrecord", a.OAuthToken, big); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body: %d", c)
	}
}

// TestRedact checks that the debug request log hides the Steam id and the
// Steam ticket of an authorize body.
func TestRedact(t *testing.T) {
	body := "{\n\t\"username\" : \"0110000100000001\",\n\t\"ticketBytes\":\"14000000abcdef\",\n\t\"region\" : \"eu\",\n}"
	got := redactRe.ReplaceAllString(body, "${1}<redacted>${2}")
	if strings.Contains(got, "0110000100000001") || strings.Contains(got, "abcdef") || !strings.Contains(got, `"eu"`) {
		t.Fatalf("redacted: %s", got)
	}
}
