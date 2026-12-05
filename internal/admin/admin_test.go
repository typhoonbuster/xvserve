package admin

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"xvserver/internal/api"
	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/store"
)

type fakeLive struct {
	halls    map[game.HallID]*hall.HallState
	notified []game.Account
}

func (f *fakeLive) Halls() map[game.HallID]*hall.HallState {
	out := map[game.HallID]*hall.HallState{}
	for k, v := range f.halls {
		c := *v
		out[k] = &c
	}
	return out
}
func (f *fakeLive) NotifyGift(accounts []game.Account) { f.notified = append(f.notified, accounts...) }

func TestPassword(t *testing.T) {
	pw := newPassword()
	if len(pw) != 29 || strings.Count(pw, "-") != 5 || pw == newPassword() {
		t.Fatalf("password %q", pw)
	}
	h, err := hashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h, pw) || !checkPassword(h, pw) || checkPassword(h, pw+"x") || checkPassword("", pw) {
		t.Fatal("password check")
	}
}

// client is a browser of the admin page (session token, same-origin
// headers).
type client struct {
	t     *testing.T
	base  string
	token string
}

func (c *client) do(method, path, body string, hdr ...string) (int, map[string]any) {
	c.t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, c.base+path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", c.base)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	// No cookie: a browser would send it to every port of the machine.
	if len(resp.Cookies()) != 0 {
		c.t.Fatalf("%s sets a cookie", path)
	}
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	json.Unmarshal(b, &m)
	if m == nil {
		m = map[string]any{"raw": string(b)}
	}
	if token, ok := m["token"].(string); ok && path == "/api/login" {
		c.token = token
	}
	return resp.StatusCode, m
}

func TestAdmin(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const accountA, accountB = "0110000100000001", "0110000100000002"
	rec := make([]byte, 98)
	rec[96] = 42
	st.Update(accountA, func(u *store.User) {
		u.Characters["0"] = &store.Character{ID: 100, Name: "Goku<b>", Race: 2, Data: rec}
	})
	st.Update(accountB, func(u *store.User) { u.Characters["0"] = &store.Character{ID: 200, Name: "Vegeta"} })

	pwFile := filepath.Join(dir, "admin.hash")
	pw, err := EnsurePassword(pwFile)
	if err != nil || pw == "" {
		t.Fatal("password not created", err)
	}
	if again, _ := EnsurePassword(pwFile); again != "" {
		t.Fatal("password replaced at restart")
	}
	live := &fakeLive{halls: map[game.HallID]*hall.HallState{1: {Players: []game.CharacterID{100, 200}, Parties: 1}}}
	srv := New(Config{Halls: []api.HallConfig{{ID: 1, MaxUser: 50}, {ID: 2, MaxUser: 50}},
		News:         []api.Information{{Title: "Config news", Message: "m"}},
		PasswordFile: pwFile, Loopback: true}, st, live)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c := &client{t: t, base: ts.URL}

	// The page itself is public; the data needs a session.
	if code, m := c.do("GET", "/", ""); code != 200 || !strings.Contains(m["raw"].(string), "xvserv-admin") {
		t.Fatalf("page: %d", code)
	}
	if code, _ := c.do("GET", "/api/state", ""); code != 401 {
		t.Fatalf("state without session: %d", code)
	}
	if code, _ := c.do("POST", "/api/login", `{"password":"nope"}`); code != 401 {
		t.Fatalf("wrong password: %d", code)
	}
	// Requests naming another host (DNS rebinding) or from another site.
	if code, _ := c.do("POST", "/api/login", `{"password":"`+pw+`"}`, "Origin", "http://evil.example"); code != 403 {
		t.Fatalf("cross-origin log-in: %d", code)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.Host = "evil.example"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("foreign host accepted")
	}
	if code, _ := c.do("POST", "/api/login", `{"password":"`+pw+`"}`); code != 200 || len(c.token) != 64 {
		t.Fatalf("log-in: %d", code)
	}
	// The token only counts in its header: as a cookie, any other web
	// server of this machine would receive it.
	req, _ = http.NewRequest("GET", ts.URL+"/api/state", nil)
	req.AddCookie(&http.Cookie{Name: "xvadmin", Value: c.token})
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session token accepted as a cookie: %d", resp.StatusCode)
	}

	code, m := c.do("GET", "/api/state", "")
	if code != 200 {
		t.Fatalf("state: %d %v", code, m)
	}
	raw, _ := json.Marshal(m)
	for _, secret := range []string{accountA, accountB, "100", "200"} {
		if strings.Contains(string(raw), `"`+secret+`"`) || strings.Contains(string(raw), ":"+secret+",") {
			t.Fatalf("state shows %s: %s", secret, raw)
		}
	}
	halls := m["halls"].([]any)
	h1 := halls[0].(map[string]any)
	if len(halls) != 2 || len(h1["players"].([]any)) != 2 || h1["parties"].(float64) != 1 {
		t.Fatalf("halls: %s", raw)
	}
	codeA := st.Code(accountA)
	p0 := h1["players"].([]any)[0].(map[string]any)
	if p0["name"] != "Goku<b>" || p0["code"] != codeA {
		t.Fatalf("player: %v", p0)
	}
	patrol := m["patrol"].([]any)
	if len(patrol) != 1 || patrol[0].(map[string]any)["level"].(float64) != 42 {
		t.Fatalf("patrol: %s", raw)
	}

	// Announcements.
	if code, _ := c.do("POST", "/api/news", `{"title":"","message":"x"}`); code != 400 {
		t.Fatalf("empty title: %d", code)
	}
	if code, _ := c.do("POST", "/api/news", `{"title":"Hi","message":"`+strings.Repeat("x", store.MaxNewsMessage+1)+`"}`); code != 400 {
		t.Fatalf("long message: %d", code)
	}
	code, m = c.do("POST", "/api/news", `{"title":"Maintenance","message":"Tonight\n22:00"}`)
	if code != 200 {
		t.Fatalf("news: %d %v", code, m)
	}
	id := uint64(m["id"].(float64))
	if news := st.News(); len(news) != 1 || news[0].Message != "Tonight\n22:00" {
		t.Fatalf("stored news: %+v", news)
	}
	_, m = c.do("GET", "/api/state", "")
	if n := m["news"].([]any); len(n) != 2 || n[1].(map[string]any)["title"] != "Config news" {
		t.Fatalf("news list: %v", n)
	}
	if code, _ := c.do("POST", "/api/news/delete", `{"id":`+jsonNum(id)+`}`); code != 200 || len(st.News()) != 0 {
		t.Fatalf("delete news: %d", code)
	}

	// System gifts: checks, one account, everyone, withdraw.
	for _, bad := range []string{`{"to":"all","type":1,"item":2,"count":0}`, `{"to":"all","type":256,"item":2,"count":1}`,
		`{"to":"all","type":1,"item":70000,"count":1}`} {
		if code, _ := c.do("POST", "/api/gifts", bad); code != 400 {
			t.Fatalf("bad gift %s: %d", bad, code)
		}
	}
	if code, _ := c.do("POST", "/api/gifts", `{"to":"AAAA-AAAA","type":1,"item":2,"count":1}`); code != 404 {
		t.Fatalf("unknown account: %d", code)
	}
	if code, m := c.do("POST", "/api/gifts", `{"to":"`+strings.ToLower(codeA)+`","type":1,"item":2,"count":1}`); code != 200 || m["accounts"].(float64) != 1 {
		t.Fatalf("gift to one: %d %v", code, m)
	}
	if len(live.notified) != 1 || live.notified[0] != accountA {
		t.Fatalf("notified: %v", live.notified)
	}
	code, m = c.do("POST", "/api/gifts", `{"to":"all","type":5,"item":6,"count":7}`)
	if code != 200 || m["accounts"].(float64) != 2 {
		t.Fatalf("gift to all: %d %v", code, m)
	}
	gid := uint64(m["id"].(float64))
	if len(st.SystemGifts(accountB, time.Now())) != 1 {
		t.Fatal("system gift not in the box")
	}
	if code, m := c.do("POST", "/api/gifts/cancel", `{"id":`+jsonNum(gid)+`}`); code != 200 || m["removed"].(float64) != 2 {
		t.Fatalf("withdraw: %d %v", code, m)
	}

	// Changes need JSON (no HTML form can send it from another site).
	req, _ = http.NewRequest("POST", ts.URL+"/api/news", strings.NewReader("title=x&message=y"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", resp.StatusCode)
	}

	// A session ends when it is not used for a while (an open page keeps
	// asking), when its time is over, and at the log-out.
	now := time.Now()
	srv.now = func() time.Time { return now }
	now = now.Add(sessionIdle - time.Minute)
	if code, _ := c.do("GET", "/api/state", ""); code != 200 {
		t.Fatalf("session closed while in use: %d", code)
	}
	now = now.Add(sessionIdle + time.Minute)
	if code, _ := c.do("GET", "/api/state", ""); code != 401 {
		t.Fatalf("idle session kept: %d", code)
	}
	if code, _ := c.do("POST", "/api/login", `{"password":"`+pw+`"}`); code != 200 {
		t.Fatalf("second log-in: %d", code)
	}
	for used := time.Duration(0); used < sessionLifetime-sessionIdle; used += sessionIdle / 2 {
		now = now.Add(sessionIdle / 2)
		if code, _ := c.do("GET", "/api/state", ""); code != 200 {
			t.Fatalf("session in use closed after %v: %d", used, code)
		}
	}
	now = now.Add(sessionIdle)
	if code, _ := c.do("GET", "/api/state", ""); code != 401 {
		t.Fatalf("session kept after its lifetime: %d", code)
	}
	c.do("POST", "/api/login", `{"password":"`+pw+`"}`)
	old := c.token
	if code, _ := c.do("POST", "/api/logout", `{}`); code != 200 {
		t.Fatalf("log-out: %d", code)
	}
	if code, _ := c.do("GET", "/api/state", ""); code != 401 {
		t.Fatalf("session kept after the log-out: %d", code)
	}
	if code, _ := c.do("POST", "/api/login", `{"password":"`+pw+`"}`); code != 200 || c.token == old {
		t.Fatalf("log-in after the log-out: %d", code)
	}

	// A new password closes the open sessions.
	if _, err := ResetPassword(pwFile); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.do("GET", "/api/state", ""); code != 401 {
		t.Fatalf("session kept after a new password: %d", code)
	}

	// Log-in attempts are limited.
	limited := false
	for range 10 {
		if code, _ := c.do("POST", "/api/login", `{"password":"nope"}`); code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("log-in attempts not limited")
	}
}

func jsonNum(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestExposed checks the page served on another address than this machine's:
// any host name, and browsers told to keep using HTTPS.
func TestExposed(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, loopback := range []bool{true, false} {
		srv := New(Config{PasswordFile: filepath.Join(dir, "admin.hash"), Loopback: loopback}, st, &fakeLive{})
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = "admin.example"
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		hsts := rec.Header().Get("Strict-Transport-Security")
		if loopback && (rec.Code != http.StatusMisdirectedRequest || hsts != "") {
			t.Fatalf("local page: %d %q", rec.Code, hsts)
		}
		if !loopback && (rec.Code != http.StatusOK || hsts == "") {
			t.Fatalf("exposed page: %d %q", rec.Code, hsts)
		}
	}
}

// TestLoginAddresses checks that the addresses of one IPv6 network share
// their log-in attempts.
func TestLoginAddresses(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "d.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pwFile := filepath.Join(dir, "admin.hash")
	if _, err := ResetPassword(pwFile); err != nil {
		t.Fatal(err)
	}
	srv := New(Config{PasswordFile: pwFile}, st, &fakeLive{})
	attempt := func(remote string) int {
		req := httptest.NewRequest("POST", "https://admin.example/api/login", strings.NewReader(`{"password":"nope"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}
	limited := 0
	for i := 0; i < 12; i++ {
		if attempt(fmt.Sprintf("[2001:db8:1:2::%x]:4000", i+1)) == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited != 7 {
		t.Fatalf("%d of 12 attempts of one IPv6 network refused, want 7", limited)
	}
	if code := attempt("[2001:db8:1:3::1]:4000"); code != http.StatusUnauthorized {
		t.Fatalf("another network: %d", code)
	}
}

// TestCertificate checks the certificate the admin page gets when it is
// served on another address than this machine's.
func TestCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	cert, err := LoadOrCreateCert(certFile, keyFile, []string{"admin.example", "203.0.113.7", ""})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.SignatureAlgorithm != x509.ECDSAWithSHA256 || leaf.VerifyHostname("admin.example") != nil ||
		leaf.VerifyHostname("203.0.113.7") != nil || leaf.VerifyHostname("other.example") == nil {
		t.Fatalf("certificate: %v, names %v, addresses %v", leaf.SignatureAlgorithm, leaf.DNSNames, leaf.IPAddresses)
	}
	if fi, err := os.Stat(keyFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	fp := Fingerprint(cert)
	if len(fp) != 32*3-1 || strings.Count(fp, ":") != 31 {
		t.Fatalf("fingerprint %q", fp)
	}
	// The same certificate at the next start.
	again, err := LoadOrCreateCert(certFile, keyFile, nil)
	if err != nil || Fingerprint(again) != fp {
		t.Fatalf("certificate replaced at restart: %v", err)
	}
}
