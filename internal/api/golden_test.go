package api

// Golden tests: every endpoint is called with fixed inputs, success and
// refusal cases, and the answers (status, headers, body) must stay exactly
// those recorded in testdata/*.golden. JSON bodies are compared decoded (key
// order ignored), binary bodies byte for byte. The random tokens are masked;
// the clock is fixed and only moves when a test advances it.
//
// The files were generated once, from the code before the high-level
// rework, with "go test -run Golden -update": -update only writes the files
// that do not exist, a recorded answer is never regenerated.

import (
	"bytes"
	"cmp"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/session"
	"xvserver/internal/store"
	"xvserver/internal/wire"
)

var (
	update = flag.Bool("update", false, "write the missing testdata/*.golden files from the current code")
	rawDir = flag.String("rawdir", "", "also write the exact answer bodies (random tokens masked) in this directory")
)

// TestMain fixes the local time zone (the dates of the configuration are
// local times), so that the recorded answers do not depend on the machine.
func TestMain(m *testing.M) {
	time.Local = time.FixedZone("UTC+1", 3600)
	os.Exit(m.Run())
}

// goldenTime is the clock of the golden tests.
var goldenTime = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

// players are the made-up Steam accounts of the golden tests.
var players = map[string]game.Account{
	"alice": "0110000100000001",
	"bob":   "0110000100000002",
	"carol": "0110000100000003",
	"dave":  "0110000100000004",
	"erin":  "0110000100000005",
}

const steamAppID = 323470

// goldenRecord is one recorded answer.
type goldenRecord struct {
	Step     string              `json:"step"`
	Request  string              `json:"request"`
	Status   int                 `json:"status"`
	Headers  map[string][]string `json:"headers,omitempty"`
	JSON     json.RawMessage     `json:"json,omitempty"`
	Binary   string              `json:"binary,omitempty"` // hex
	Text     string              `json:"text,omitempty"`
	Notified []game.Account      `json:"notified,omitempty"` // accounts told of a gift
}

// fakeHall stands for the Hall servers: players connected per Hall, the
// characters connected, and the accounts told of a gift.
type fakeHall struct {
	counts   map[game.HallID]int
	in       map[game.CharacterID]bool
	notified []game.Account
}

func (h *fakeHall) PlayersIn(hall game.HallID) int     { return h.counts[hall] }
func (h *fakeHall) InHall(id game.CharacterID) bool    { return h.in[id] }
func (h *fakeHall) NotifyGift(accounts []game.Account) { h.notified = append(h.notified, accounts...) }

// golden runs requests against one server and records the answers.
type golden struct {
	t       *testing.T
	name    string
	srv     *Server
	st      *store.Store
	reg     *session.Registry
	hall    *fakeHall
	now     time.Time
	tokens  map[string]string // player -> oauth_token of its last log-in
	uids    map[string]uint64
	records []goldenRecord
	raw     []byte // exact answer bodies, for -rawdir
}

// goldenKey stands for Steam's key: the tickets of the tests are signed
// with it.
var goldenKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		panic(err)
	}
	return k
})

func newGolden(t *testing.T, name string, cfg Config) *golden {
	st, err := store.Open(filepath.Join(t.TempDir(), "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := &golden{t: t, name: name, st: st, reg: session.NewRegistry(),
		hall: &fakeHall{counts: map[game.HallID]int{}, in: map[game.CharacterID]bool{}},
		now:  goldenTime, tokens: map[string]string{}, uids: map[string]uint64{}}
	g.srv = New(cfg, st, g.reg, g.hall)
	g.srv.now = func() time.Time { return g.now }
	g.srv.steamKey = &goldenKey().PublicKey
	return g
}

// ticket makes a Steam auth session ticket of an account (its "username",
// the hex of the Steam id's little-endian bytes), signed with goldenKey.
func ticket(acc game.Account, appID uint32, expires time.Time) string {
	id, _ := hex.DecodeString(string(acc))
	le := binary.LittleEndian
	var b []byte
	b = le.AppendUint32(b, 20)
	b = append(b, make([]byte, 20)...) // GC token
	b = le.AppendUint32(b, 24)
	b = append(b, make([]byte, 24)...) // session header
	own := le.AppendUint32(nil, 0)     // length, set below
	own = le.AppendUint32(own, 4)      // version
	own = append(own, id...)
	own = le.AppendUint32(own, appID)
	own = append(own, make([]byte, 12)...) // addresses, flags
	own = le.AppendUint32(own, uint32(expires.Add(-21*24*time.Hour).Unix()))
	own = le.AppendUint32(own, uint32(expires.Unix()))
	own = append(own, make([]byte, 8)...)
	le.PutUint32(own, uint32(len(own)))
	h := sha1.Sum(own)
	sig, err := rsa.SignPKCS1v15(rand.Reader, goldenKey(), crypto.SHA1, h[:])
	if err != nil {
		panic(err)
	}
	b = le.AppendUint32(b, uint32(len(own)+len(sig)))
	b = append(b, own...)
	return hex.EncodeToString(append(b, sig...))
}

// authorizeBody is an authorize body as the game writes it (with its
// trailing comma).
func authorizeBody(acc game.Account, ticketHex, region string) string {
	return "{\n\t\"os\" : \"steam\",\n\t\"api_version\" : \"1.0\",\n\t\"region\" : \"" + region +
		"\",\n\t\"username\" : \"" + string(acc) + "\",\n\t\"ticketBytes\" : \"" + ticketHex + "\",\n}"
}

func oauthHeader(token string) string {
	return `OAuth oauth_consumer_key="xv",oauth_nonce="1",oauth_signature="x",oauth_signature_method="HMAC-SHA1",oauth_timestamp="1",oauth_token="` +
		token + `",oauth_version="1.0"`
}

// request is one HTTP request of a golden test.
type request struct {
	step   string
	player string // whose session is used ("" = none)
	method string
	path   string // under /BirdLoginServer/, or absolute when it starts with "/"
	body   string
	auth   string // Authorization header, instead of the player's
	remote string // client address
	host   string // Host header
}

// send runs a request and records its answer when record is set.
func (g *golden) send(r request, record bool) *httptest.ResponseRecorder {
	target := r.path
	if !strings.HasPrefix(target, "/") {
		target = "/BirdLoginServer/" + target
	}
	req := httptest.NewRequest(r.method, target, strings.NewReader(r.body))
	req.RemoteAddr = cmp.Or(r.remote, "192.0.2.1:40000")
	req.Host = cmp.Or(r.host, "login.example:32346")
	switch {
	case r.auth != "":
		req.Header.Set("Authorization", r.auth)
	case r.player != "":
		req.Header.Set("Authorization", oauthHeader(g.tokens[r.player]))
	}
	rec := httptest.NewRecorder()
	g.srv.ServeHTTP(rec, req)
	if record {
		g.records = append(g.records, g.recordOf(r.step, r.method+" "+target, rec))
		body := randomToken.ReplaceAll(rec.Body.Bytes(), []byte("<token>"))
		g.raw = fmt.Appendf(g.raw, "%s\n%d %q\n", r.step, rec.Code, body)
	}
	g.hall.notified = nil
	return rec
}

// call sends "METHOD path" with body as player and records the answer.
func (g *golden) call(step, player, methodPath, body string) *httptest.ResponseRecorder {
	method, path, _ := strings.Cut(methodPath, " ")
	return g.send(request{step: step, player: player, method: method, path: path, body: body}, true)
}

// quiet sends "METHOD path" with body as player without recording it.
func (g *golden) quiet(player, methodPath, body string) *httptest.ResponseRecorder {
	method, path, _ := strings.Cut(methodPath, " ")
	return g.send(request{player: player, method: method, path: path, body: body}, false)
}

// keep remembers the session and the account number given by an authorize
// answer.
func (g *golden) keep(player string, rec *httptest.ResponseRecorder) {
	tok := rec.Header()["oauth_token"]
	if rec.Code != 200 || len(tok) != 1 {
		g.t.Fatalf("log-in of %s: %d %s", player, rec.Code, rec.Body)
	}
	g.tokens[player] = tok[0]
	var a struct {
		UID uint64 `json:"uid"`
	}
	json.Unmarshal(rec.Body.Bytes(), &a)
	g.uids[player] = a.UID
}

// login logs player in with a valid ticket and records the answer.
func (g *golden) login(player string) {
	acc := players[player]
	g.keep(player, g.call("log-in "+player, "", "POST authorize",
		authorizeBody(acc, ticket(acc, steamAppID, g.now.Add(time.Hour)), "eu")))
}

// character is the character of a slot of a player.
func (g *golden) character(player string, slot int) game.CharacterID {
	return game.CharacterID(g.uids[player]<<8 | uint64(slot) | 1<<40)
}

// characterText is the character of a slot of a player, in decimal.
func (g *golden) characterText(player string, slot int) string {
	return strconv.FormatUint(uint64(g.character(player, slot)), 10)
}

// ids is a {"ids":[...]} body.
func ids(chars ...game.CharacterID) string {
	b, _ := json.Marshal(map[string][]game.CharacterID{"ids": chars})
	return string(b)
}

// record makes a character record with a race, a name, a rank and a
// level, its other bytes set to fill.
func record(fill, race byte, name string, rank, level byte) []byte {
	var r game.Record
	wire.Unmarshal(bytes.Repeat([]byte{fill}, game.RecordSize), &r)
	r.Basic.Race, r.Spec.Rank, r.Spec.Level = race, rank, level
	r.Basic.Name = [16]byte{}
	copy(r.Basic.Name[:], name)
	return r.Bytes()
}

// playRecord records the play record the Hall servers send for character
// id (hall.PlayRecord), from the play data its account saved.
func (g *golden) playRecord(step string, id game.CharacterID) {
	saved, ok := g.srv.store.CharacterPlayRecord(id)
	r := goldenRecord{Step: step, Request: fmt.Sprintf("PlayRecord(%d)", id), Status: 404}
	if ok {
		r.Status, r.Binary = 200, hex.EncodeToString(wire.Marshal(game.PlayRecordOf(id, saved)))
	}
	g.records = append(g.records, r)
}

var (
	hex32       = regexp.MustCompile(`^[0-9a-f]{32}$`)
	randomToken = regexp.MustCompile(`"token":"[0-9a-f]{32}"`)
)

// maskToken hides a random token, keeping its format.
func maskToken(s string) string {
	if hex32.MatchString(s) {
		return "<random 32 hex digits>"
	}
	return s
}

func decodeJSON(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

func (g *golden) recordOf(step, request string, rec *httptest.ResponseRecorder) goldenRecord {
	out := goldenRecord{Step: step, Request: request, Status: rec.Code, Headers: map[string][]string{},
		Notified: g.hall.notified}
	for k, v := range rec.Header() {
		v = slices.Clone(v)
		if k == "oauth_token" || k == "oauth_token_secret" {
			for i := range v {
				v[i] = maskToken(v[i])
			}
		}
		out.Headers[k] = v
	}
	body := rec.Body.Bytes()
	switch ct := rec.Header().Get("Content-Type"); {
	case strings.HasPrefix(ct, "application/json"):
		v, err := decodeJSON(body)
		if err != nil {
			g.t.Fatalf("%s: invalid JSON answer %q: %v", step, body, err)
		}
		if m, ok := v.(map[string]any); ok {
			if tok, ok := m["token"].(string); ok {
				m["token"] = maskToken(tok)
			}
		}
		out.JSON, _ = json.Marshal(v)
	case ct == "application/octet-stream":
		out.Binary = hex.EncodeToString(body)
	default:
		out.Text = string(body)
	}
	return out
}

// finish compares the recorded answers with the golden file (or writes the
// file when it does not exist and -update is set).
func (g *golden) finish() {
	g.t.Helper()
	if *rawDir != "" {
		if err := os.WriteFile(filepath.Join(*rawDir, g.name+".raw"), g.raw, 0o644); err != nil {
			g.t.Fatal(err)
		}
	}
	path := filepath.Join("testdata", g.name+".golden")
	if _, err := os.Stat(path); os.IsNotExist(err) && *update {
		b, err := json.MarshalIndent(g.records, "", "\t")
		if err != nil {
			g.t.Fatal(err)
		}
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			g.t.Fatal(err)
		}
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			g.t.Fatal(err)
		}
		g.t.Logf("wrote %s (%d answers)", path, len(g.records))
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		g.t.Fatalf("%v (golden files are written once, with -update)", err)
	}
	var want []goldenRecord
	if err := json.Unmarshal(b, &want); err != nil {
		g.t.Fatal(err)
	}
	for i := range max(len(want), len(g.records)) {
		switch {
		case i >= len(want):
			g.t.Errorf("answer %d %q not in %s", i, g.records[i].Step, path)
		case i >= len(g.records):
			g.t.Errorf("answer %d %q missing", i, want[i].Step)
		default:
			if d := diffRecords(want[i], g.records[i]); d != "" {
				g.t.Errorf("answer %d %q (%s):\n%s", i, want[i].Step, want[i].Request, d)
			}
		}
	}
}

func diffRecords(want, got goldenRecord) string {
	var d []string
	add := func(what string, got, want any) {
		d = append(d, fmt.Sprintf("  %s: got  %v\n  %s  want %v", what, got, strings.Repeat(" ", len(what)), want))
	}
	if got.Step != want.Step || got.Request != want.Request {
		add("request", got.Step+" "+got.Request, want.Step+" "+want.Request)
	}
	if got.Status != want.Status {
		add("status", got.Status, want.Status)
	}
	if len(got.Headers)+len(want.Headers) > 0 && !reflect.DeepEqual(got.Headers, want.Headers) {
		add("headers", got.Headers, want.Headers)
	}
	if !sameJSON(got.JSON, want.JSON) {
		add("json", string(got.JSON), string(want.JSON))
	}
	if got.Binary != want.Binary {
		add("binary", got.Binary, want.Binary)
	}
	if got.Text != want.Text {
		add("text", got.Text, want.Text)
	}
	if !slices.Equal(got.Notified, want.Notified) {
		add("notified", got.Notified, want.Notified)
	}
	return strings.Join(d, "\n")
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	va, ea := decodeJSON(a)
	vb, eb := decodeJSON(b)
	return ea == nil && eb == nil && reflect.DeepEqual(va, vb)
}

// baseConfig is the configuration of most golden tests.
func baseConfig() Config {
	return Config{
		PublicHost: "auto", RTPort: 32348, NRTPort: 32349,
		CipherKey:          "00112233445566778899aabbccddeeff",
		Halls:              []HallConfig{{ID: 1, MaxUser: 3}, {ID: 2, MaxUser: 3}},
		RequireSteamTicket: true,
		PatrolRewards:      DefaultPatrolRewards,
	}
}

// TestGoldenLogin: log-in, sessions, routing and the limits of requests.
func TestGoldenLogin(t *testing.T) {
	g := newGolden(t, "login", baseConfig())
	alice, bob, carol := players["alice"], players["bob"], players["carol"]
	valid := ticket(alice, steamAppID, g.now.Add(time.Hour))

	g.keep("alice", g.call("authorize: game body, trailing comma", "", "POST authorize", authorizeBody(alice, valid, "eu")))
	old := g.tokens["alice"]
	g.keep("alice", g.call("authorize: same account again", "", "POST authorize",
		authorizeBody(alice, ticket(alice, steamAppID, g.now.Add(time.Hour)), "eu")))
	g.send(request{step: "session replaced by the new log-in", method: "GET", path: "getlobbylist", auth: oauthHeader(old)}, true)
	g.call("authorize: ticket of another account", "", "POST authorize", authorizeBody(bob, valid, "eu"))
	g.call("authorize: expired ticket", "", "POST authorize",
		authorizeBody(alice, ticket(alice, steamAppID, g.now.Add(-25*time.Hour)), "eu"))
	g.call("authorize: ticket of another game", "", "POST authorize",
		authorizeBody(alice, ticket(alice, 1, g.now.Add(time.Hour)), "eu"))
	g.call("authorize: no ticket", "", "POST authorize", authorizeBody(alice, "", "eu"))
	g.call("authorize: ticket not hex", "", "POST authorize", authorizeBody(alice, "zz", "eu"))
	g.call("authorize: invalid username", "", "POST authorize", authorizeBody("../../etc", "", "eu"))
	g.call("authorize: body not JSON", "", "POST authorize", "username="+string(alice))
	g.call("authorize: empty body", "", "POST authorize", "")
	g.keep("bob", g.call("authorize: long region", "", "POST authorize",
		authorizeBody(bob, ticket(bob, steamAppID, g.now.Add(time.Hour)), "europe")))
	g.call("authorize with GET", "", "GET authorize", authorizeBody(carol, ticket(carol, steamAppID, g.now.Add(time.Hour)), "us"))

	g.call("request_logout without a session", "", "POST request_logout", "")
	g.call("request_logout with a session", "alice", "POST request_logout", "")
	g.call("session still valid after request_logout", "alice", "GET get_cid/0", "")
	g.call("getlobbylist without a session", "", "GET getlobbylist", "")
	g.send(request{step: "unknown token", method: "GET", path: "getlobbylist",
		auth: oauthHeader("0123456789abcdef0123456789abcdef")}, true)
	g.send(request{step: "token in capitals", method: "GET", path: "getlobbylist",
		auth: oauthHeader(strings.ToUpper(g.tokens["alice"]))}, true)
	g.send(request{step: "not an OAuth header", method: "GET", path: "getlobbylist", auth: "Bearer " + g.tokens["alice"]}, true)
	g.call("unknown endpoint", "", "GET /BirdLoginServer/get_new_thing/1099511628288/0", "")
	g.call("unknown endpoint with a session", "alice", "POST /BirdLoginServer/get_new_thing", `{"a":1}`)
	g.call("empty path", "", "GET /", "")
	g.call("endpoint after other path segments", "alice", "GET /some/prefix/get_cid/2", "")
	g.call("first segment naming an endpoint", "alice", "GET get_cid/getlobbylist", "")
	g.call("get_cid/3", "alice", "GET get_cid/3", "")
	g.call("get_cid without a slot", "alice", "GET get_cid", "")
	g.call("get_cid/300", "alice", "GET get_cid/300", "")
	g.call("get_cid/-1", "alice", "GET get_cid/-1", "")
	g.call("upload_kpi", "alice", "POST upload_kpi", `{"kpi":[1,2,3]}`)
	g.call("upload_kpi without a session", "", "POST upload_kpi", "")
	g.call("update_player_history", "alice", "POST update_player_history", `{"history":[]}`)
	g.call("request too large", "alice", "POST update_playrecord", strings.Repeat("x", 64<<10+1))
	g.call("largest request", "alice", "POST update_playrecord", strings.Repeat(" ", 64<<10))
	for range 20 {
		g.send(request{method: "POST", path: "authorize", body: authorizeBody("bad", "", "eu"), remote: "198.51.100.7:5000"}, false)
	}
	g.send(request{step: "21st log-in from one address within a minute", method: "POST", path: "authorize",
		body: authorizeBody(alice, valid, "eu"), remote: "198.51.100.7:5001"}, true)
	g.send(request{step: "log-in from another address", method: "POST", path: "authorize",
		body: authorizeBody("bad", "", "eu"), remote: "198.51.100.8:5000"}, true)
	g.finish()
}

// TestGoldenSequence replays the requests of the game's log-in, to the Hall
// and to the solo city.
func TestGoldenSequence(t *testing.T) {
	g := newGolden(t, "sequence", baseConfig())
	g.hall.counts[1] = 1
	g.login("alice")
	g.call("getlobbylist", "alice", "GET getlobbylist", "")
	g.call("update_playrecord", "alice", "POST update_playrecord", `{"storageId":7,"playRecord":{"tpqClearCount":5,"teachers":[1,2,3]}}`)
	g.call("get_training_result", "alice", "GET get_training_result/0", "")
	g.call("clear_training_result", "alice", "GET clear_training_result/0", "")
	g.call("updatecharacter", "alice", "POST updatecharacter/0", `{"renew":true,"data":{"basic":{"id":1,"name":"Alice"}}}`)
	g.call("enterlobby", "alice", "GET enterlobby/0/1", "")
	g.call("get_playrecords", "alice", "POST get_playrecords", ids(g.character("alice", 0)))
	g.call("get_winner_list", "alice", "GET get_winner_list", "")
	g.login("alice")
	g.call("solo: get_cid", "alice", "GET get_cid/0", "")
	g.call("solo: get_favorite_list", "alice", "GET get_favorite_list", "")
	g.call("solo: get_item_box_status", "alice", "GET get_item_box_status", "")
	g.call("solo: get_information", "alice", "GET get_information", "")
	g.call("solo: get_event_list", "alice", "GET get_event_list", "")
	g.call("solo: get_system_message", "alice", "GET get_system_message/0", "")
	g.finish()
}

// TestGoldenHalls: Halls filled one after the other, reservations.
func TestGoldenHalls(t *testing.T) {
	g := newGolden(t, "halls", baseConfig())
	for _, p := range []string{"alice", "bob", "carol", "dave", "erin"} {
		g.login(p)
	}
	g.call("getlobbylist: empty server", "alice", "GET getlobbylist", "")
	g.hall.counts[1] = 2
	g.call("getlobbylist: two players in Hall 1", "alice", "GET getlobbylist", "")
	g.call("enterlobby: place in Hall 1", "alice", "GET enterlobby/0/1", "")
	g.call("getlobbylist: Hall 1 full with the reservation", "bob", "GET getlobbylist", "")
	g.call("enterlobby: Hall 1 full, Hall 2 given", "bob", "GET enterlobby/0/1", "")
	g.call("getlobbylist: one reservation in Hall 2", "bob", "GET getlobbylist", "")
	g.hall.in[g.character("alice", 0)], g.hall.counts[1] = true, 3
	g.call("enterlobby: already in the full Hall", "alice", "GET enterlobby/0/1", "")
	g.call("enterlobby: unknown Hall", "carol", "GET enterlobby/0/9", "")
	g.call("getlobbylist: two reservations in Hall 2", "carol", "GET getlobbylist", "")
	g.call("enterlobby: last place of Hall 2", "dave", "GET enterlobby/0/2", "")
	g.call("getlobbylist: all Halls full", "dave", "GET getlobbylist", "")
	g.call("enterlobby: all Halls full", "erin", "GET enterlobby/0/1", "")
	g.now = g.now.Add(61 * time.Second)
	g.call("getlobbylist: reservations expired", "erin", "GET getlobbylist", "")
	g.call("enterlobby: Hall 2 after the reservations expired", "erin", "GET enterlobby/0/2", "")
	g.call("enterlobby without a Hall", "erin", "GET enterlobby/0", "")
	g.send(request{step: "enterlobby: Host without a port", player: "erin", method: "GET", path: "enterlobby/x/2", host: "192.0.2.5"}, true)
	g.call("get_cid/2 before enterlobby", "erin", "GET get_cid/2", "")
	g.call("enterlobby keeps the character id", "erin", "GET enterlobby/0/2", "")
	g.finish()

	for _, c := range []struct{ name, host string }{{"hall_host", "hall.example"}, {"hall_host_empty", ""}} {
		cfg := baseConfig()
		cfg.PublicHost = c.host
		g := newGolden(t, c.name, cfg)
		g.login("alice")
		g.call("enterlobby", "alice", "GET enterlobby/0/1", "")
		g.finish()
	}
}

// TestGoldenCharacters: characters saved by updatecharacter and the
// information of other players' characters.
func TestGoldenCharacters(t *testing.T) {
	g := newGolden(t, "characters", baseConfig())
	for _, p := range []string{"alice", "bob", "carol"} {
		g.login(p)
	}
	g.call("updatecharacter", "alice", "POST updatecharacter/0", `{"renew":true,"data":{"basic":{"id":1,"name":"Alice"}}}`)
	g.call("updatecharacter: slot 16", "alice", "POST updatecharacter/16", `{"data":{"basic":{"id":1,"name":"Sixteen"}}}`)
	g.call("updatecharacter: slot -1", "alice", "POST updatecharacter/-1", `{"data":{"basic":{"id":1,"name":"Minus"}}}`)
	g.call("updatecharacter: slot not a number", "carol", "POST updatecharacter/x", `{"data":{"basic":{"id":4,"name":"Carol"}}}`)
	g.call("updatecharacter: long name, no race", "alice", "POST updatecharacter/1", `{"data":{"basic":{"name":"A name longer than nineteen bytes"}}}`)
	g.call("updatecharacter: body not JSON", "alice", "POST updatecharacter/2", "not json")
	g.call("updatecharacter", "bob", "POST updatecharacter/0", `{"renew":true,"data":{"basic":{"id":3,"name":"Bob"}}}`)
	g.st.SetCharacterData(players["bob"], g.character("bob", 0), record(0x5a, 3, "Bob", 4, 42))
	g.call("updatecharacter keeps the Hall record", "bob", "POST updatecharacter/0", `{"renew":true,"data":{"basic":{"id":3,"name":"Bobby"}}}`)
	all := []game.CharacterID{g.character("alice", 0), g.character("alice", 1), g.character("alice", 2), g.character("bob", 0), g.character("carol", 0), 999}
	g.call("get_character_names", "alice", "POST get_character_names", ids(all...))
	g.call("get_character_information", "alice", "POST get_character_information", `{"ids":[`+g.characterText("bob", 0)+`,`+g.characterText("alice", 0)+`,999],"part":0}`)
	g.call("get_character_owner_information: not a partner", "alice", "POST get_character_owner_information", ids(g.character("bob", 0)))
	g.reg.Introduce(players["alice"], g.character("bob", 0)) // they met in the Hall
	g.call("append_to_favorite_list", "alice", "POST append_to_favorite_list", `{"favorites":[`+g.characterText("bob", 0)+`]}`)
	g.call("get_character_owner_information: a favourite", "alice", "POST get_character_owner_information", ids(g.character("bob", 0), g.character("carol", 0)))
	many := make([]game.CharacterID, 33)
	for i := range many {
		many[i] = g.character("bob", 0)
	}
	g.call("get_character_names: 33 ids", "alice", "POST get_character_names", ids(many...))
	g.call("get_character_names: empty body", "alice", "POST get_character_names", "")
	g.call("get_character_information: ids not numbers", "alice", "POST get_character_information", `{"ids":["1"]}`)
	g.finish()
}

// fullPlayRecord sets every field of a play record, with 18 teachers (the
// game keeps 17) and high bits in the first one.
const fullPlayRecord = `{"storageId":77,"playRecord":{
	"tpqClearCount":1,"offlineTMQClearCount":2,"onlineTMQClearCount":3,"freeBattleCount":4,"playerMatchCount":5,"rankMatchCount":6,
	"tenkaichiBudokaiCount":7,"noDamageClearCount":8,"shenlongCount":9,"ultimateKOCount":10,"onlineEventCount":11,"partyJoiningCount":12,
	"oneVsOneBattleCount":13,"oneVsOneWinCount":14,"oneVsOneLossCount":15,"twoVsTwoBattleCount":16,"twoVsTwoWinCount":17,"twoVsTwoLossCount":18,
	"threeVsThreeBattleCount":19,"threeVsThreeWinCount":20,"threeVsThreeLossCount":21,"dragonBallCount":22,"defeatedEnemyCount":23,
	"justGuardCount":24,"revivingCount":25,"helpingDuration":305419896,
	"extraMissionAchievementRate":31,"costumeCompletionRate":32,"tpqAchievementRate":33,"tmqAchievementRate":34,
	"craftRecipeCompletionRate":35,"totalCompletionRate":36,
	"teachers":[4026531841,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18],"currentTeacher":5,
	"kidanAttackRate":41,"strikingAttackRate":42,"kidanTechRate":43,"strikingTechRate":44,"throwingTechRate":45,
	"parryRate":46,"buffRate":47,"guardRate":48,"unknownField":1},
	"extra":true,
}`

// TestGoldenPlayRecords: play records uploaded by the game and given back.
func TestGoldenPlayRecords(t *testing.T) {
	g := newGolden(t, "playrecords", baseConfig())
	g.login("alice")
	g.login("bob")
	g.call("get_cid", "alice", "GET get_cid/0", "")
	g.call("get_playrecords: own character, nothing uploaded", "alice", "POST get_playrecords", ids(g.character("alice", 0)))
	g.call("update_playrecord: every field", "alice", "POST update_playrecord", fullPlayRecord)
	g.call("get_playrecords: own character not saved yet", "alice", "POST get_playrecords", ids(g.character("alice", 0)))
	g.playRecord("PlayRecord: character not saved yet", g.character("alice", 0))
	g.call("updatecharacter", "alice", "POST updatecharacter/0", `{"data":{"basic":{"id":1,"name":"Alice"}}}`)
	g.playRecord("PlayRecord: saved character", g.character("alice", 0))
	g.call("update_playrecord: a few fields", "bob", "POST update_playrecord", `{"playRecord":{"freeBattleCount":2,"currentTeacher":300}}`)
	g.call("updatecharacter", "bob", "POST updatecharacter/0", `{"data":{"basic":{"id":2,"name":"Bob"}}}`)
	g.call("get_playrecords: own, unknown and another player", "alice", "POST get_playrecords", ids(g.character("alice", 0), 999, g.character("bob", 0)))
	g.call("get_playrecords: no ids", "alice", "POST get_playrecords", "{}")
	many := make([]game.CharacterID, 20)
	for i := range many {
		many[i] = g.character("bob", 0)
	}
	g.call("get_playrecords: 20 ids", "alice", "POST get_playrecords", ids(many...))
	g.call("get_playrecords: ids not a list", "alice", "POST get_playrecords", `{"ids":5}`)
	g.playRecord("PlayRecord: unknown character", 999)
	g.call("update_playrecord: not JSON", "alice", "POST update_playrecord", "not json")
	g.call("update_playrecord: count out of range", "alice", "POST update_playrecord", `{"playRecord":{"tpqClearCount":70000}}`)
	g.call("update_playrecord: storage id 0 keeps the previous one", "alice", "POST update_playrecord", `{"storageId":0,"playRecord":{"tpqClearCount":9}}`)
	g.login("alice")
	g.call("update_playrecord: new storage id", "alice", "POST update_playrecord", `{"storageId":88}`)
	g.login("alice")
	g.playRecord("PlayRecord: after the new upload", g.character("alice", 0))
	g.finish()
}

// TestGoldenEvents: the server holds no online event, tournament or
// ranking; the requests of an open tournament are unknown to it.
func TestGoldenEvents(t *testing.T) {
	g := newGolden(t, "events", baseConfig())
	g.login("alice")
	g.call("get_event_list", "alice", "GET get_event_list", "")
	g.call("get_winner_list", "alice", "GET get_winner_list", "")
	g.call("get_ranking_list", "alice", "GET get_ranking_list", "")
	g.call("get_ranking", "alice", "GET get_ranking/0/0/10", "")
	g.call("get_ranking: negative start, no count", "alice", "GET get_ranking/3/-5/0", "")
	g.call("get_ranking without arguments", "alice", "GET get_ranking", "")
	g.call("join_event: no event to join", "alice", "GET join_event/0", "")
	g.call("report_qp: no tournament", "alice", "POST report_qp", `{"winner_cid":1,"winner_delta":30,"loser_cid":2,"loser_delta":-30}`)
	g.finish()
}

// TestGoldenPatrol: avatars lent as partners, results and rewards.
func TestGoldenPatrol(t *testing.T) {
	cfg := baseConfig()
	cfg.PatrolRewards = PatrolRewards{ExpPerMatch: 10, ZenyPerMatch: 20, ExpPerWin: 30, ZenyPerWin: 40, ZenyPerThanks: 50}
	g := newGolden(t, "patrol", cfg)
	for i, p := range []string{"alice", "bob", "carol", "dave", "erin"} {
		g.login(p)
		name := strings.ToUpper(p[:1]) + p[1:]
		g.quiet(p, "POST updatecharacter/0", `{"data":{"basic":{"id":`+strconv.Itoa(i)+`,"name":"`+name+`"}}}`)
	}
	g.st.SetCharacterData(players["bob"], g.character("bob", 0), record(0x11, 1, "Bob", 2, 30))
	g.st.SetCharacterData(players["carol"], g.character("carol", 0), record(0x22, 2, "Carol", 3, 40))
	g.st.SetCharacterData(players["erin"], g.character("erin", 0), record(0x33, 4, "Erin", 5, 50))
	g.st.SetPatrol(players["erin"], g.character("erin", 0), false)
	g.reg.Introduce(players["alice"], g.character("carol", 0)) // they met in the Hall
	g.quiet("alice", "POST append_to_favorite_list", `{"favorites":[`+g.characterText("carol", 0)+`]}`)
	bob, carol, dave := g.characterText("bob", 0), g.characterText("carol", 0), g.characterText("dave", 0)
	// later moves the clock between two battles or quests: a partner asked
	// for again at once would not count again.
	later := func() { g.now = g.now.Add(2 * hireInterval) }

	g.call("hire_helpers: two partners, the favourite first", "alice", "GET hire_helpers/2/0", "")
	later()
	g.call("hire_helpers: 0 means one", "alice", "GET hire_helpers/0/0", "")
	later()
	g.call("hire_helpers: at most 10", "alice", "GET hire_helpers/99/0", "")
	later()
	g.call("hire_helpers without arguments", "alice", "GET hire_helpers", "")
	later()
	g.call("hire_casts", "alice", "GET hire_casts/0/1/1", "")
	g.call("pickup_characters", "alice", "GET pickup_characters/5", "")
	g.call("report_win_result", "alice", "POST report_win_result", `{"helpers":[`+bob+`,`+carol+`,999],"purpose":1}`)
	g.call("report_win_result again", "alice", "POST report_win_result", `{"helpers":[`+bob+`,`+carol+`,999],"purpose":1}`)
	g.call("thank_you_friend", "alice", "GET thank_you_friend/"+bob, "")
	g.call("thank_you_friend again", "alice", "GET thank_you_friend/"+bob, "")
	g.call("thank_you_friend: not a partner", "alice", "GET thank_you_friend/999", "")
	g.call("thank_you_friend: not a number", "alice", "GET thank_you_friend/abc", "")
	g.call("thank_you_friend without an id", "alice", "GET thank_you_friend", "")
	g.call("get_character_owner_information: partners only", "alice", "POST get_character_owner_information", `{"ids":[`+bob+`,`+carol+`,`+dave+`]}`)
	g.call("get_training_result", "bob", "GET get_training_result/0", "")
	g.call("get_training_result", "carol", "GET get_training_result/0", "")
	g.call("clear_training_result", "bob", "GET clear_training_result/0", "")
	g.call("get_training_result after clear", "bob", "GET get_training_result/0", "")
	g.call("get_training_result: empty slot", "bob", "GET get_training_result/5", "")
	g.st.Update(players["dave"], func(u *store.User) { u.Characters["0"].Patrol = store.Training{Battles: 1} })
	g.call("get_training_result: no start time", "dave", "GET get_training_result/0", "")
	g.st.Update(players["erin"], func(u *store.User) {
		u.Characters["0"].Patrol = store.Training{Since: 5, Battles: 70000, Wins: 3, Quests: 2, Successes: 1, Thanks: 100000}
	})
	g.call("get_training_result: large counters", "erin", "GET get_training_result/0", "")
	g.st.SetPatrol(players["bob"], g.character("bob", 0), false)
	later()
	g.call("hire_helpers: avatar no longer lent", "alice", "GET hire_helpers/2/0", "")
	g.now = g.now.Add(4 * time.Hour)
	g.call("report_win_result: hire too old", "alice", "POST report_win_result", `{"helpers":[`+carol+`],"purpose":0}`)
	g.call("thank_you_friend: hire too old", "alice", "GET thank_you_friend/"+carol, "")
	g.call("get_training_result: nothing counted", "carol", "GET get_training_result/0", "")
	g.call("hire_helpers", "alice", "GET hire_helpers/1/0", "")
	g.call("report_win_result: more than 10 partners", "alice", "POST report_win_result", `{"helpers":[1,2,3,4,5,6,7,8,9,10,`+carol+`],"purpose":0}`)
	g.call("report_win_result: not JSON", "alice", "POST report_win_result", "not json")
	g.call("get_training_result: battle counted, no win", "carol", "GET get_training_result/0", "")
	g.finish()
}

// TestGoldenGifts: favorites, gifts and histories outside the Hall.
func TestGoldenGifts(t *testing.T) {
	g := newGolden(t, "gifts", baseConfig())
	for _, p := range []string{"alice", "bob", "carol"} {
		g.login(p)
	}
	g.quiet("alice", "POST updatecharacter/0", `{"data":{"basic":{"id":1,"name":"Alice"}}}`)
	g.quiet("bob", "POST updatecharacter/0", `{"data":{"basic":{"id":3,"name":"Bob"}}}`)
	g.st.SetCharacterData(players["bob"], g.character("bob", 0), record(0x44, 3, "Bob", 6, 42))
	alice, bob := g.characterText("alice", 0), g.characterText("bob", 0)
	gift := func(to, rest string) string { return "GET send_gift/1/" + to + rest }
	g.reg.Introduce(players["alice"], g.character("bob", 0)) // they met in the Hall

	g.call("get_favorite_list: empty", "alice", "GET get_favorite_list", "")
	g.call("append_to_favorite_list: unknown character", "alice", "POST append_to_favorite_list", `{"favorites":[999]}`)
	g.call("append_to_favorite_list: own character", "alice", "POST append_to_favorite_list", `{"favorites":[`+alice+`]}`)
	g.call("append_to_favorite_list: no id", "alice", "POST append_to_favorite_list", "{}")
	g.call("append_to_favorite_list", "alice", "POST append_to_favorite_list", "{\n\t\"favorites\" : ["+bob+"],\n}")
	g.call("append_to_favorite_list again", "alice", "POST append_to_favorite_list", `{"favorites":[`+bob+`]}`)
	g.call("get_favorite_list", "alice", "GET get_favorite_list", "")
	g.call("remove_from_favorite_list: not JSON", "alice", "POST remove_from_favorite_list", "x")
	g.call("remove_from_favorite_list: not a favourite", "alice", "POST remove_from_favorite_list", `{"favorites":[999]}`)
	g.call("remove_from_favorite_list", "alice", "POST remove_from_favorite_list", `{"favorites":[`+bob+`]}`)
	g.call("get_favorite_list after removal", "alice", "GET get_favorite_list", "")
	g.call("get_player_history", "alice", "GET get_player_history", "")
	g.call("send_gift", "bob", gift(alice, "/1/42/1"), "")
	g.call("send_gift: missing count", "bob", gift(alice, "/1/42"), "")
	g.call("send_gift: type out of range", "bob", gift(alice, "/256/42/1"), "")
	g.call("send_gift: item out of range", "bob", gift(alice, "/1/65536/1"), "")
	g.call("send_gift: count 0", "bob", gift(alice, "/1/42/0"), "")
	g.call("send_gift: count out of range", "bob", gift(alice, "/1/42/256"), "")
	g.call("send_gift: recipient not a number", "bob", gift("abc", "/1/42/1"), "")
	g.call("send_gift: unknown recipient", "bob", gift("999", "/1/42/1"), "")
	g.call("send_gift: to oneself", "bob", gift(bob, "/1/42/1"), "")
	g.call("get_item_box_status", "alice", "GET get_item_box_status", "")
	g.st.SendSystemGift(players["alice"], game.Item{Type: 2, ID: 7}, 3, g.now)
	g.call("get_item_box_status with a system gift", "alice", "GET get_item_box_status", "")
	g.call("get_item_box_detail", "alice", "GET get_item_box_detail", "")
	g.call("pick_up_system_gift: a player's gift", "alice", "GET pick_up_system_gift/1", "")
	g.call("pick_up_user_gift", "alice", "GET pick_up_user_gift/1", "")
	g.call("pick_up_user_gift again", "alice", "GET pick_up_user_gift/1", "")
	g.call("pick_up_user_gift: not a number", "alice", "GET pick_up_user_gift/abc", "")
	g.call("pick_up_user_gift without an id", "alice", "GET pick_up_user_gift", "")
	g.call("pick_up_system_gift", "alice", "GET pick_up_system_gift/2", "")
	g.call("get_gift_reception_history", "alice", "GET get_gift_reception_history", "")
	g.call("get_gift_transmission_history: nothing sent", "alice", "GET get_gift_transmission_history", "")
	g.call("get_gift_transmission_history", "bob", "GET get_gift_transmission_history", "")
	for range 9 {
		g.quiet("bob", gift(alice, "/1/43/1"), "")
	}
	g.call("send_gift: tenth gift waiting from one player", "bob", gift(alice, "/1/43/1"), "")
	g.call("send_gift: eleventh gift waiting from one player", "bob", gift(alice, "/1/43/1"), "")
	g.now = g.now.Add(31 * 24 * time.Hour)
	g.call("get_item_box_status: gifts expired", "alice", "GET get_item_box_status", "")
	g.call("get_gift_reception_history: expired", "alice", "GET get_gift_reception_history", "")
	g.call("get_gift_transmission_history: expired", "bob", "GET get_gift_transmission_history", "")
	g.call("send_gift without a character", "carol", gift(alice, "/1/42/1"), "")
	g.finish()
}

// TestGoldenNews: announcements, news of the configuration, system message.
func TestGoldenNews(t *testing.T) {
	cfg := baseConfig()
	cfg.Info = []Information{
		{Title: "Open", Type: 1, Message: "m1", BeginAt: "2015-01-01 00:00:00", EndAt: "2099-12-31 23:59:59"},
		{Title: "Over", Message: "m2", BeginAt: "2015-01-01 00:00:00", EndAt: "2016-01-01 00:00:00"},
		{Title: "Default dates", Message: "m3"},
		{Title: "Future", Message: "m4", BeginAt: "2027-01-01T00:00:00Z"},
		{Title: "Bad date", Message: "m5", BeginAt: "soon", EndAt: "2026-07-01"},
	}
	g := newGolden(t, "news", cfg)
	g.st.AddNews("First", "hello", g.now.Add(-48*time.Hour))
	g.st.AddNews("Second", "<b>&</b>", g.now.Add(-time.Hour))
	g.login("alice")
	g.call("get_information", "alice", "GET get_information", "")
	g.call("get_system_message", "alice", "GET get_system_message/0", "")
	g.call("get_system_message: another date", "alice", "GET get_system_message/1700000000", "")
	g.call("get_system_message without a date", "alice", "GET get_system_message", "")
	g.finish()

	cfg.Info = nil
	g = newGolden(t, "news_empty", cfg)
	g.login("alice")
	g.call("get_information: no news", "alice", "GET get_information", "")
	g.finish()
}
