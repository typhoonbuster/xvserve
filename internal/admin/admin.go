// Package admin serves xvserv-admin, the administration page of the server:
// state of the Halls, avatars lent for the auto patrol, announcements and
// gifts of the server ("system" gifts).
//
// The page shows as little as possible about players: character names and
// an account code made up from the Steam id (store.Code), never the Steam id
// itself, an address or a chat message.
//
// Security: only the clients of admin_allowed_ips reach the page, every
// address by default (clients.go); a random password (only its hash is
// kept); sessions in memory,
// whose token the page keeps for its browser tab and sends in a header (not
// a cookie: a browser sends the cookies of a machine to every port of it, so
// any other local web server would get the session); changes only through
// POST requests with a JSON body from the page itself; log-in attempts
// limited per address and checked one at a time; and, while the page only
// listens on this machine, requests must name it in their Host header (no
// DNS rebinding). On any other address it is served over HTTPS with a
// certificate of its own (cert.go).
package admin

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"xvserver/internal/api"
	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/limit"
	"xvserver/internal/store"
)

//go:embed static
var static embed.FS

// Live is the Hall server as seen by the admin page.
type Live interface {
	Halls() map[game.HallID]*hall.HallState
	NotifyGift(accounts []game.Account)
}

// Config of the admin page.
type Config struct {
	Halls        []api.HallConfig
	News         []api.Information // news of xvserver.json (read-only here)
	PasswordFile string
	// Loopback: the page only listens on this machine; requests must name
	// it (127.0.0.1, localhost or ::1) in their Host header. Otherwise it is
	// served over HTTPS, and tells browsers to keep using HTTPS.
	Loopback bool
}

const (
	sessionLifetime = 12 * time.Hour   // of a session, however much it is used
	sessionIdle     = 30 * time.Minute // without a request: an open page asks every few seconds
	maxSessions     = 32
	maxRequestBody  = 16 << 10
)

type session struct {
	expires  time.Time
	lastUsed time.Time
	hash     string // password hash it was opened with: a new password closes it
}

// Server is the admin page.
type Server struct {
	cfg      Config
	store    *store.Store
	live     Live
	pw       passwordFile
	mux      *http.ServeMux
	mu       sync.Mutex
	sessions map[string]session
	limiter  *limit.Rate // log-in attempts per address
	// checking lets one password be checked at a time: a check is costly on
	// purpose, and many at once must not take the whole machine.
	checking sync.Mutex
	refused  *limit.Lines // wrong passwords, a few lines a minute
	now      func() time.Time
}

// New creates the admin page.
func New(cfg Config, st *store.Store, live Live) *Server {
	s := &Server{cfg: cfg, store: st, live: live, pw: passwordFile{path: cfg.PasswordFile},
		sessions: map[string]session{}, limiter: limit.NewRate(5, time.Minute),
		refused: limit.NewLines(10, time.Minute), now: time.Now}
	files, _ := fs.Sub(static, "static")
	m := http.NewServeMux()
	m.Handle("GET /{$}", serveFile(files, "index.html"))
	m.Handle("GET /app.js", serveFile(files, "app.js"))
	m.Handle("GET /style.css", serveFile(files, "style.css"))
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/logout", s.logout)
	m.HandleFunc("GET /api/state", s.auth(s.state))
	m.HandleFunc("POST /api/news", s.auth(s.addNews))
	m.HandleFunc("POST /api/news/delete", s.auth(s.deleteNews))
	m.HandleFunc("POST /api/gifts", s.auth(s.sendGift))
	m.HandleFunc("POST /api/gifts/cancel", s.auth(s.cancelGift))
	s.mux = m
	return s
}

func serveFile(files fs.FS, name string) http.Handler {
	b, err := fs.ReadFile(files, name)
	if err != nil {
		panic(err)
	}
	ctype := map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8",
		".css": "text/css; charset=utf-8"}[name[strings.LastIndex(name, "."):]]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ctype)
		w.Write(b)
	})
}

// ServeHTTP applies the security checks common to every request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	if !s.cfg.Loopback {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	if s.cfg.Loopback && !IsLoopback(r.Host) {
		http.Error(w, "unknown host", http.StatusMisdirectedRequest)
		return
	}
	if r.Method == http.MethodPost {
		if !sameOrigin(r) {
			http.Error(w, "cross-origin request", http.StatusForbidden)
			return
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			http.Error(w, "JSON expected", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	}
	s.mux.ServeHTTP(w, r)
}

// IsLoopback reports whether a host (a Host header, or a listen address)
// names this machine only.
func IsLoopback(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// sameOrigin rejects requests sent by another site (browsers name the page
// that sent a request in Origin and Sec-Fetch-Site).
func sameOrigin(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		o = strings.TrimPrefix(strings.TrimPrefix(o, "https://"), "http://")
		return strings.EqualFold(o, r.Host)
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// --- sessions ---

// bearer returns the session token of a request: the page sends it in the
// Authorization header.
func bearer(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.Allow(limit.AddressOf(r.RemoteAddr)) {
		fail(w, http.StatusTooManyRequests, "too many attempts, wait a minute")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if readJSON(r, &req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	hash := s.pw.current()
	s.checking.Lock()
	ok := hash != "" && checkPassword(hash, strings.TrimSpace(req.Password))
	s.checking.Unlock()
	if !ok {
		s.refused.Printf("[admin] wrong password")
		fail(w, http.StatusUnauthorized, "wrong password")
		return
	}
	b := make([]byte, 32)
	rand.Read(b)
	token := hex.EncodeToString(b)
	now := s.now()
	s.mu.Lock()
	for t, x := range s.sessions {
		if !x.open(now) {
			delete(s.sessions, t)
		}
	}
	if len(s.sessions) >= maxSessions { // drop the oldest
		var oldest string
		for t, x := range s.sessions {
			if oldest == "" || x.expires.Before(s.sessions[oldest].expires) {
				oldest = t
			}
		}
		delete(s.sessions, oldest)
	}
	s.sessions[token] = session{expires: now.Add(sessionLifetime), lastUsed: now, hash: hash}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
}

// open reports whether a session can still be used at time now.
func (x session) open(now time.Time) bool {
	return now.Before(x.expires) && now.Sub(x.lastUsed) <= sessionIdle
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	delete(s.sessions, bearer(r))
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// auth only lets requests of an open session through.
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, hash, now := bearer(r), s.pw.current(), s.now()
		s.mu.Lock()
		x, found := s.sessions[token]
		ok := found && x.open(now) && hash != "" && x.hash == hash
		if ok {
			x.lastUsed = now
			s.sessions[token] = x
		} else if found {
			delete(s.sessions, token)
		}
		s.mu.Unlock()
		if !ok {
			fail(w, http.StatusUnauthorized, "log-in needed")
			return
		}
		next(w, r)
	}
}

// --- state ---

type playerJSON struct {
	Name string `json:"name"`
	Code string `json:"code"`
}

type hallJSON struct {
	ID      game.HallID  `json:"aid"`
	Max     int          `json:"max"`
	Players []playerJSON `json:"players"`
	Parties int          `json:"parties"`
	Rooms   int          `json:"rooms"`
}

type patrolJSON struct {
	Name      string `json:"name"`
	Code      string `json:"code"`
	Race      int    `json:"race"`
	Level     int    `json:"level"`
	Since     int64  `json:"since"` // Unix ms, 0 = nothing to collect
	Battles   int    `json:"battles"`
	Wins      int    `json:"wins"`
	Quests    int    `json:"quests"`
	Successes int    `json:"successes"`
	Thanks    int    `json:"thanks"`
}

type newsJSON struct {
	ID      uint64 `json:"id,omitempty"` // 0: news of xvserver.json
	Title   string `json:"title"`
	Message string `json:"message"`
	At      int64  `json:"at,omitempty"` // Unix ms
	Begin   string `json:"begin,omitempty"`
	End     string `json:"end,omitempty"`
}

type giftJSON struct {
	ID        uint64 `json:"id"`
	SentAt    int64  `json:"sent_at"` // Unix ms
	game.Item        // keys "type" and "item"
	Count     uint8  `json:"count"`
	Waiting   int    `json:"waiting"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	live := s.live.Halls()
	var halls []hallJSON
	add := func(id game.HallID, max int) {
		h := hallJSON{ID: id, Max: max, Players: []playerJSON{}}
		if st := live[id]; st != nil {
			h.Parties, h.Rooms = st.Parties, st.Rooms
			for _, character := range st.Players {
				p := playerJSON{Name: "?"}
				if acc, ch, ok := s.store.Lookup(character); ok {
					p = playerJSON{Name: ch.Name, Code: s.store.Code(acc)}
				}
				h.Players = append(h.Players, p)
			}
			slices.SortFunc(h.Players, func(a, b playerJSON) int { return strings.Compare(a.Name, b.Name) })
		}
		halls = append(halls, h)
	}
	for _, hc := range s.cfg.Halls { // the game only enters configured Halls
		add(hc.ID, hc.MaxUser)
	}

	patrol := []patrolJSON{}
	for _, a := range s.store.LentAvatars() {
		t := a.Patrol
		since := t.Since
		if t.Empty() {
			since = 0
		}
		patrol = append(patrol, patrolJSON{Name: a.Name, Code: a.Code, Race: a.Race, Level: int(game.Level(a.Data)),
			Since: since, Battles: t.Battles, Wins: t.Wins, Quests: t.Quests, Successes: t.Successes, Thanks: t.Thanks})
	}

	news := []newsJSON{}
	for _, n := range s.store.News() {
		news = append(news, newsJSON{ID: n.ID, Title: n.Title, Message: n.Message, At: n.At * 1000})
	}
	for _, n := range s.cfg.News {
		news = append(news, newsJSON{Title: n.Title, Message: n.Message, Begin: n.BeginAt, End: n.EndAt})
	}

	gifts := []giftJSON{}
	for _, b := range s.store.SystemGiftBatches(now) {
		gifts = append(gifts, giftJSON{ID: b.ID, SentAt: b.SentAt, Item: b.Item, Count: b.Count, Waiting: b.Waiting})
	}
	items := s.store.GiftItems()
	if items == nil {
		items = []game.Item{}
	}
	accounts := s.store.Accounts()
	if accounts == nil {
		accounts = []store.AccountSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"halls": halls, "patrol": patrol, "news": news, "gifts": gifts, "items": items, "accounts": accounts,
		"limits": map[string]int{"title": store.MaxNewsTitle, "message": store.MaxNewsMessage},
	})
}

// --- announcements ---

// cleanText checks an announcement text: not empty, at most max characters,
// no control character except line breaks (when allowed).
func cleanText(s string, max int, lines bool) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return "", errors.New("empty text")
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return "", errors.New("text too long")
	}
	for _, r := range s {
		if unicode.IsControl(r) && !(lines && r == '\n') {
			return "", errors.New("invalid character")
		}
	}
	return s, nil
}

func (s *Server) addNews(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	if readJSON(r, &req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	title, err := cleanText(req.Title, store.MaxNewsTitle, false)
	if err != nil {
		fail(w, http.StatusBadRequest, "title: "+err.Error())
		return
	}
	msg, err := cleanText(req.Message, store.MaxNewsMessage, true)
	if err != nil {
		fail(w, http.StatusBadRequest, "message: "+err.Error())
		return
	}
	n, ok := s.store.AddNews(title, msg, s.now())
	if !ok {
		fail(w, http.StatusConflict, "too many announcements: delete one first")
		return
	}
	log.Printf("[admin] announcement %d published", n.ID)
	writeJSON(w, http.StatusOK, map[string]uint64{"id": n.ID})
}

func (s *Server) deleteNews(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID uint64 `json:"id"`
	}
	if readJSON(r, &req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.store.DeleteNews(req.ID) {
		fail(w, http.StatusNotFound, "no such announcement")
		return
	}
	log.Printf("[admin] announcement %d deleted", req.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- system gifts ---

func (s *Server) sendGift(w http.ResponseWriter, r *http.Request) {
	var req struct {
		To    string `json:"to"` // "all" or an account code
		Type  int    `json:"type"`
		Item  int    `json:"item"`
		Count int    `json:"count"`
	}
	if readJSON(r, &req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	if req.Type < 0 || req.Type > 0xff || req.Item < 0 || req.Item > 0xffff || req.Count < 1 || req.Count > 0xff {
		fail(w, http.StatusBadRequest, "type 0..255, item 0..65535, count 1..255")
		return
	}
	var to game.Account // "": every account
	if !strings.EqualFold(strings.TrimSpace(req.To), "all") {
		acc, ok := s.store.AccountByCode(req.To)
		if !ok {
			fail(w, http.StatusNotFound, "unknown account code")
			return
		}
		to = acc
	}
	item := game.Item{Type: uint8(req.Type), ID: uint16(req.Item)}
	id, reached := s.store.SendSystemGift(to, item, uint8(req.Count), s.now())
	if len(reached) == 0 {
		fail(w, http.StatusConflict, "no gift box could take it (no account, or boxes full)")
		return
	}
	s.live.NotifyGift(reached)
	log.Printf("[admin] system gift %d (type %d, item %d, x%d) sent to %d account(s)", id, req.Type, req.Item, req.Count, len(reached))
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "accounts": len(reached)})
}

func (s *Server) cancelGift(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID uint64 `json:"id"`
	}
	if readJSON(r, &req) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	n := s.store.CancelSystemGift(req.ID)
	if n == 0 {
		fail(w, http.StatusNotFound, "no such gift waiting")
		return
	}
	log.Printf("[admin] system gift %d withdrawn from %d box(es)", req.ID, n)
	writeJSON(w, http.StatusOK, map[string]int{"removed": n})
}
