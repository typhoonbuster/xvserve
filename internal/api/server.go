// Package api is the game's web service ("BirdLoginServer"): the log-in, the
// Halls and the entry to them, and what the game asks outside the Hall
// servers: characters and play records shown to other players, auto patrol
// partners, favorites, gifts, news and online events.
//
// Requests come over HTTPS, signed the OAuth 1.0 way; the server only uses
// the oauth_token to find the session. A request names its endpoint and
// arguments in the path (routes.go) and may carry a JSON body. Answers are
// JSON objects carrying "result":"OK" ("NG" for a refusal), or binary
// records (see bin).
//
// Security model:
//   - authorize checks the Steam ownership ticket sent by the game (offline,
//     with Steam's public key): a client can only log in as the Steam account
//     it really owns, and only if that account owns the game;
//   - every other endpoint needs the session (oauth_token) given by authorize,
//     and a session cannot send far more requests than a game does;
//   - the Hall servers need the Hall token and the key given by enterlobby,
//     a key for each player;
//   - a player only gets the account of the characters the server presented
//     to it (favorites.go);
//   - what comes from the network is quoted and limited before it is logged.
package api

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/limit"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/steamticket"
	"xvserver/internal/store"
	"xvserver/internal/wire"
)

// maxBody bounds request bodies (the largest legitimate one is ~4 KB).
const maxBody = 64 << 10

// Config of the API server.
type Config struct {
	PublicHost string // address given to clients for the Hall servers ("auto" = Host header)
	RTPort     int
	NRTPort    int
	// CipherKey, when set, is the hex AES-128 key of every Hall session
	// (cipher_key of the configuration). By default each player gets a key
	// of its own with its Hall token, as rt_key / nrt_key.
	CipherKey string
	Halls     []HallConfig
	Info      []Information
	// RequireSteamTicket rejects log-ins without a valid Steam ticket.
	RequireSteamTicket bool
	// Debug logs one line per request and the player activity.
	Debug bool
	// PatrolRewards are the rewards of avatars lent to other players.
	PatrolRewards PatrolRewards
}

// Server is the HTTP API.
type Server struct {
	cfg      Config
	store    *store.Store
	sessions *session.Registry
	steamKey *rsa.PublicKey
	limiter  *limit.Rate // log-ins per address
	// refused logs the refused requests, a few lines a minute: anyone on
	// the network can cause them.
	refused *limit.Lines
	logMu   sync.Mutex
	// unknown are the unknown requests already reported: each is logged
	// once.
	unknown map[string]bool
	// Log is the request log (JSON lines), only set in debug mode: endpoint,
	// status, the player's number and the request body (Steam tickets and
	// Steam ids redacted).
	Log     io.Writer
	servers HallServers

	// The game rules, by feature.
	halls  *halls
	patrol *patrol

	// now is the clock (fixed by the tests).
	now func() time.Time
}

// HallServers is what the API needs from the Hall servers: who is in which
// Hall, and telling the games in the Hall that a gift arrived.
type HallServers interface {
	PlayersIn(hall game.HallID) int
	InHall(id game.CharacterID) bool
	NotifyGift(accounts []game.Account)
}

// New creates the API server.
func New(cfg Config, st *store.Store, reg *session.Registry, servers HallServers) *Server {
	k, err := steamticket.ParseKey(steamticket.ValvePublicKey)
	if err != nil {
		panic(err)
	}
	s := &Server{cfg: cfg, store: st, sessions: reg, steamKey: k, servers: servers,
		limiter: limit.NewRate(20, time.Minute), refused: limit.NewLines(30, time.Minute),
		unknown: map[string]bool{}, now: time.Now}
	clock := func() time.Time { return s.now() }
	s.halls = &halls{config: cfg.Halls, servers: servers, sessions: reg, now: clock}
	s.patrol = &patrol{store: st, rewards: cfg.PatrolRewards, now: clock}
	return s
}

// ctx is one request being answered.
type ctx struct {
	w      http.ResponseWriter
	r      *http.Request
	args   []string          // path segments after the endpoint
	params map[string]string // the same, by the names of the route
	body   []byte            // request body, the game's trailing commas removed
	sess   *session.Session
	ip     string
}

// decode reads the JSON body of the request into req.
func (c *ctx) decode(req any) error { return json.Unmarshal(c.body, req) }

// number returns a path argument as a number: 0 when it is missing or not
// a number.
func (c *ctx) number(name string) int {
	v, _ := strconv.Atoi(c.params[name])
	return v
}

// id returns a path argument as an id, if it is one.
func (c *ctx) id(name string) (uint64, bool) {
	v, err := strconv.ParseUint(c.params[name], 10, 64)
	return v, err == nil
}

// character returns a path argument as a character, if it is one.
func (c *ctx) character(name string) (game.CharacterID, bool) {
	id, ok := c.id(name)
	return game.CharacterID(id), ok
}

// hall returns a path argument as a Hall: 0 when it is missing or not a
// number.
func (c *ctx) hall(name string) game.HallID { return game.HallID(c.number(name)) }

// player returns a copy of the session of the request's player.
func (s *Server) player(c *ctx) session.Session { return s.sessions.Get(c.sess) }

// done is the answer of an endpoint that only reports success.
type done struct{}

// binAnswer is a binary answer: a struct encoded by internal/wire.
type binAnswer struct{ v any }

func bin(v any) binAnswer { return binAnswer{v} }

// frame is how the game reads a binary answer.
type frame struct {
	Data     []byte // u16 length, then the data
	Checksum uint16 // of the data
}

func (a binAnswer) encode() []byte {
	data := wire.Marshal(a.v)
	return wire.Marshal(frame{Data: data, Checksum: proto.Checksum(data)})
}

// httpError carries an HTTP status with an error.
type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

var (
	errUnauthorized = &httpError{http.StatusUnauthorized, "not authorized"}
	errTooFast      = &httpError{http.StatusTooManyRequests, "too many requests"}
	oauthTokenRe    = regexp.MustCompile(`oauth_token="([0-9a-f]{1,64})"`)
	// redactRe hides the Steam ticket and the Steam id of an authorize body.
	redactRe = regexp.MustCompile(`("(?:ticketBytes|username)"\s*:\s*")[^"]*(")`)
)

// ServeHTTP answers /BirdLoginServer/<endpoint>/<arguments...>.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	c := &ctx{w: w, r: r, body: lenientJSON(body), ip: clientIP(r), sess: s.sessionOf(r)}
	name, status, answer := s.handle(c)
	out := writeAnswer(w, status, answer)
	s.logRequest(c, start, name, status, len(out), body)
}

// handle runs the endpoint named in the request path. It returns the
// endpoint's name ("?" when unknown), the HTTP status and the answer (nil
// for a refusal).
func (s *Server) handle(c *ctx) (string, int, any) {
	rt, args, ok := findRoute(c.r.URL.Path)
	if !ok {
		// Unknown endpoints get an empty success.
		s.reportUnknown(c.r.Method, endpointOf(c.r.URL.Path))
		return "?", http.StatusOK, done{}
	}
	var answer any
	var err error = errUnauthorized
	switch {
	case c.sess != nil && !s.sessions.Allow(c.sess, time.Now()):
		err = errTooFast // far more requests than a game sends
	case !rt.session || c.sess != nil:
		c.args, c.params = args, rt.paramsOf(args)
		answer, err = rt.handle(s, c)
	}
	if err != nil {
		status := http.StatusBadRequest
		var he *httpError
		if errors.As(err, &he) {
			status = he.status
		}
		s.refused.Printf("[http] %s refused: %v", rt.name, err)
		return rt.name, status, nil
	}
	return rt.name, http.StatusOK, answer
}

// maxUnknownLogged bounds the unknown requests reported.
const maxUnknownLogged = 100

// reportUnknown logs the first use of an unknown request, without its ids
// (see endpointOf), so that a missing feature shows up. The path comes from
// the network: it is written quoted, and each one once.
func (s *Server) reportUnknown(method, endpoint string) {
	endpoint = truncate([]byte(endpoint), 200)
	key := method + " " + endpoint
	s.logMu.Lock()
	report := !s.unknown[key] && len(s.unknown) < maxUnknownLogged
	if report {
		s.unknown[key] = true
	}
	s.logMu.Unlock()
	if report {
		log.Printf("[http] UNKNOWN %s %q", method, endpoint)
	}
}

// sessionOf returns the session of the request's oauth_token, if any.
func (s *Server) sessionOf(r *http.Request) *session.Session {
	m := oauthTokenRe.FindStringSubmatch(r.Header.Get("Authorization"))
	if m == nil {
		return nil
	}
	sess, _ := s.sessions.ByOAuth(m[1])
	return sess
}

// writeAnswer sends an answer: binary for a binAnswer, else JSON with
// "result" added: "OK", or "NG" for a refusal (nil). The game needs the
// Content-Length header.
func writeAnswer(w http.ResponseWriter, status int, answer any) []byte {
	var out []byte
	if b, ok := answer.(binAnswer); ok {
		w.Header().Set("Content-Type", "application/octet-stream")
		out = b.encode()
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		out = jsonAnswer(answer)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(status)
	w.Write(out)
	return out
}

// jsonAnswer encodes a JSON answer with its "result". Its keys come out in
// alphabetical order, as the game has always received them.
func jsonAnswer(answer any) []byte {
	if answer == nil {
		return []byte(`{"result":"NG"}`)
	}
	b, _ := json.Marshal(answer)
	fields := map[string]json.RawMessage{}
	json.Unmarshal(b, &fields)
	fields["result"] = json.RawMessage(`"OK"`)
	out, _ := json.Marshal(fields)
	return out
}

// requestLogLine is a line of the request log (Log).
type requestLogLine struct {
	Args     []string `json:"args"` // the path arguments
	Bytes    int      `json:"bytes"`
	Endpoint string   `json:"endpoint"`
	Method   string   `json:"method"`
	Req      string   `json:"req"` // the request body, redacted
	Status   int      `json:"status"`
	Time     string   `json:"time"`
	UID      string   `json:"uid"` // the player's number
}

// logRequest writes the debug lines of a request: one line in the log, and
// one in the request log (Log) with the redacted body.
func (s *Server) logRequest(c *ctx, start time.Time, name string, status, size int, body []byte) {
	who := "-"
	if c.sess != nil {
		who = strconv.FormatUint(s.player(c).UID, 10)
	}
	if s.cfg.Debug {
		log.Printf("[http] %s %s -> %d (%d B, %s) uid=%s", c.r.Method, name, status, size, time.Since(start).Round(time.Millisecond), who)
	}
	if s.Log != nil {
		b, _ := json.Marshal(requestLogLine{
			Args: c.args, Bytes: size, Endpoint: name, Method: c.r.Method,
			Req:    redactRe.ReplaceAllString(truncate(body, 4096), "${1}<redacted>${2}"),
			Status: status, Time: start.UTC().Format(time.RFC3339), UID: who,
		})
		s.logMu.Lock()
		s.Log.Write(append(b, '\n'))
		s.logMu.Unlock()
	}
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// endpointOf keeps the words of a request path and hides its numbers and
// ids (character ids, slots...), so that an unknown request can be reported
// without any player data.
func endpointOf(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p != "" && strings.Trim(p, "0123456789abcdefABCDEF-_") == "" {
			parts[i] = "*"
		}
	}
	return strings.Join(parts, "/")
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}

// nothing answers the endpoints the server has nothing to do for.
func (s *Server) nothing(c *ctx) (any, error) { return done{}, nil }

// debugf logs a line about a player (log-in, Hall, rewards...) only in debug
// mode: by default the server keeps no record of what each player does.
func (s *Server) debugf(format string, a ...any) {
	if s.cfg.Debug {
		log.Printf(format, a...)
	}
}
