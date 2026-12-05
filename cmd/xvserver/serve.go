package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"xvserver/internal/admin"
	"xvserver/internal/api"
	"xvserver/internal/hall"
	"xvserver/internal/hallserver"
	"xvserver/internal/limit"
	"xvserver/internal/proto"
	"xvserver/internal/session"
	"xvserver/internal/store"
)

// cmdServe runs the server with its configuration file.
func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "xvserver.json", "configuration file (created if missing)")
	fs.Parse(args)

	cfg, err := loadConfig(*cfgPath, true)
	if err != nil {
		return err
	}
	if err := checkConfig(&cfg); err != nil {
		return fmt.Errorf("%s: %w", *cfgPath, err)
	}
	return serve(&cfg)
}

// serve runs every part of the server: the online Hall (its rules and its
// two servers), the HTTPS API and the admin page. It returns when one of
// them stops; Ctrl+C or SIGTERM saves the data and exits.
func serve(cfg *ServerConfig) error {
	logs := logFiles(cfg.LogDir)
	if cfg.Debug || cfg.TracePackets {
		logs.create()
	}
	cipher, err := newCipher(cfg.CipherKey)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataFile)
	if err != nil {
		return err
	}
	saveOnExit(st, cfg.DataFile)
	sessions := session.NewRegistry()

	world := hall.New(st, sessions)
	hallCfg := hallserver.Config{Cipher: cipher, Sessions: sessions, MaxConnsPerIP: cfg.MaxConnsPerIP,
		PushInterval: time.Duration(cfg.RTPushIntervalMs) * time.Millisecond,
		MaxMoving:    cfg.RTMaxMovingAvatars, Debug: cfg.Debug}
	if cfg.TracePackets {
		hallCfg.RTTrace, hallCfg.NRTTrace = logs.open("rt.log"), logs.open("nrt.log")
	}
	halls := hallserver.New(world, hallCfg)
	forgetIdleSessions(sessions, halls)

	apiSrv := api.New(apiConfig(cfg, cipher), st, sessions, halls)
	if cfg.Debug {
		// One line per request with the player's number: troubleshooting only.
		apiSrv.Log = logs.open("http.jsonl")
	}
	warnings(cfg)

	errc := make(chan error, 3) // the Hall servers, the API and the admin page
	if err := serveHalls(cfg, halls, errc); err != nil {
		return err
	}
	cert, err := api.LoadOrCreateCert(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return fmt.Errorf("TLS certificate: %w", err)
	}
	if err := serveAPI(cfg, apiSrv, cert, errc); err != nil {
		return err
	}
	if cfg.AdminPort > 0 {
		if err := startAdmin(cfg, st, halls, errc); err != nil {
			return err
		}
	}
	log.Printf("Hall: RT %d, NRT %d (advertised address: %s)", cfg.RTPort, cfg.NRTPort, cfg.PublicHost)
	log.Printf("Players set host=<address of this server> in xvredirect.ini (game folder, next to dinput8.dll)")
	return <-errc
}

// logFiles is the directory of the optional log files (log_dir), only
// written for troubleshooting: http.jsonl with debug, rt.log and nrt.log
// with trace_packets.
type logFiles string

// create makes the directory, for its owner only (also one made by an older
// version).
func (dir logFiles) create() {
	if dir != "" {
		os.MkdirAll(string(dir), 0o700)
		os.Chmod(string(dir), 0o700)
	}
}

// open opens a log file for appending (nil without a directory).
func (dir logFiles) open(name string) io.Writer {
	if dir == "" {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(string(dir), name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("log %s: %v", name, err)
		return nil
	}
	f.Chmod(0o600) // also a file created by an older version
	return f
}

// newCipher makes the cipher of every Hall session with cipher_key; nil
// without one: each player then has a key of its own.
func newCipher(key string) (*proto.Cipher, error) {
	if key == "" {
		return nil, nil
	}
	c, err := proto.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("cipher_key: %w", err)
	}
	return c, nil
}

// saveOnExit saves the data when the server is stopped (Ctrl+C or
// SIGTERM).
func saveOnExit(st *store.Store, path string) {
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		log.Printf("stopping, saving %s", path)
		if err := st.Close(); err != nil {
			log.Printf("save: %v", err)
			os.Exit(1)
		}
		os.Exit(0)
	}()
}

// forgetIdleSessions drops, every 10 minutes, the sessions of the players
// gone for a day.
func forgetIdleSessions(sessions *session.Registry, halls *hallserver.Servers) {
	go func() {
		for range time.Tick(10 * time.Minute) {
			sessions.Prune(24*time.Hour, func(x session.Session) bool { return halls.InHall(x.Character) })
		}
	}()
}

// apiConfig is the configuration of the API.
func apiConfig(cfg *ServerConfig, cipher *proto.Cipher) api.Config {
	rewards := api.DefaultPatrolRewards
	if cfg.PatrolRewards != nil {
		rewards = *cfg.PatrolRewards
	}
	cipherKey := ""
	if cipher != nil {
		cipherKey = cipher.HexKey()
	}
	return api.Config{
		PublicHost:         cfg.PublicHost,
		RTPort:             cfg.RTPort,
		NRTPort:            cfg.NRTPort,
		CipherKey:          cipherKey,
		Halls:              cfg.Halls,
		Info:               cfg.News,
		RequireSteamTicket: cfg.RequireSteamTicket,
		PatrolRewards:      rewards,
		Debug:              cfg.Debug,
	}
}

// warnings tells of the settings that record what players do or let anyone
// in.
func warnings(cfg *ServerConfig) {
	if cfg.Debug || cfg.TracePackets {
		log.Printf("WARNING: debug/trace_packets record what players do (and, with trace_packets, their messages) in %s: turn them off after troubleshooting", cfg.LogDir)
	}
	if !cfg.RequireSteamTicket {
		log.Printf("WARNING: require_steam_ticket is off: anyone can log in as any Steam account")
	}
	if cfg.CipherKey != "" {
		log.Printf("WARNING: cipher_key is set: every player gets the same Hall key and could read the packets of the others")
	}
}

// listen opens a TCP port on the listen address.
func listen(cfg *ServerConfig, port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(cfg.Listen, strconv.Itoa(port)))
}

// serveHalls opens the ports of the Hall servers and serves them; errc gets
// the error that stops them.
func serveHalls(cfg *ServerConfig, halls *hallserver.Servers, errc chan<- error) error {
	rt, err := listen(cfg, cfg.RTPort)
	if err != nil {
		return err
	}
	nrt, err := listen(cfg, cfg.NRTPort)
	if err != nil {
		return err
	}
	go func() { errc <- fmt.Errorf("Hall servers stopped: %w", halls.Serve(rt, nrt)) }()
	return nil
}

// Connections the web servers take at once, in total and for one address
// (limit.Address): the Hall servers have limits of their own. A game opens
// few connections, but many players may share an address.
const (
	maxAPIConns             = 8192
	minAPIConnsPerAddress   = 256
	maxAdminConns           = 64
	maxAdminConnsPerAddress = 16
)

// serveAPI opens the port of the HTTPS API and serves it; errc gets the
// error that stops it.
func serveAPI(cfg *ServerConfig, h http.Handler, cert tls.Certificate, errc chan<- error) error {
	ln, err := listen(cfg, cfg.HTTPSPort)
	if err != nil {
		return fmt.Errorf("HTTPS API: %w", err)
	}
	log.Printf("HTTPS API on %s (certificate %s)", ln.Addr(), cfg.CertFile)
	srv := newHTTPServer(h, cfg.Debug)
	// HTTP/1.1 only: the game cannot use HTTP/2.
	srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){}
	ln = limit.Listener(ln, maxAPIConns, max(minAPIConnsPerAddress, 8*cfg.MaxConnsPerIP))
	go func() { errc <- srv.Serve(tls.NewListener(ln, api.GameTLSConfig(cert))) }()
	return nil
}

// newHTTPServer sets timeouts so that idle or slow clients cannot hold
// connections forever.
func newHTTPServer(h http.Handler, debug bool) *http.Server {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	if !debug {
		srv.ErrorLog = log.New(io.Discard, "", 0) // TLS handshake noise from Internet scanners
	}
	return srv
}

// startAdmin starts the administration page, for the clients of
// admin_allowed_ips: plain HTTP when it listens on this machine alone, HTTPS
// with a certificate of its own otherwise.
func startAdmin(cfg *ServerConfig, st *store.Store, halls admin.Live, errc chan<- error) error {
	pw, err := admin.EnsurePassword(cfg.AdminPasswordFile)
	if err != nil {
		return fmt.Errorf("admin password: %w", err)
	}
	allowed, err := admin.ParseAllowed(cfg.AdminAllowedIPs)
	if err != nil {
		return fmt.Errorf("admin_allowed_ips: %w", err)
	}
	local := admin.IsLoopback(cfg.AdminListen)
	ln, err := net.Listen("tcp", net.JoinHostPort(cfg.AdminListen, strconv.Itoa(cfg.AdminPort)))
	if err != nil {
		log.Printf("ERROR: cannot listen for the admin page on port %d: %v", cfg.AdminPort, err)
		return nil
	}
	ln = limit.Listener(allowed.Listener(ln), maxAdminConns, maxAdminConnsPerAddress)
	h := admin.New(admin.Config{Halls: cfg.Halls, News: cfg.News, PasswordFile: cfg.AdminPasswordFile,
		Loopback: local}, st, halls)
	srv := newHTTPServer(h, cfg.Debug)
	scheme := "http"
	if local {
		go func() { errc <- srv.Serve(ln) }()
	} else {
		scheme = "https"
		cert, err := admin.LoadOrCreateCert(cfg.AdminCertFile, cfg.AdminKeyFile, adminHosts(cfg))
		if err != nil {
			return fmt.Errorf("admin certificate: %w", err)
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		go func() { errc <- srv.ServeTLS(ln, "", "") }()
		log.Printf("Admin certificate %s, SHA-256 fingerprint (compare it with the one your browser shows): %s",
			cfg.AdminCertFile, admin.Fingerprint(cert))
	}
	host := cfg.AdminListen
	if host == "" || !local {
		host = "<address of this server>"
	}
	reach := "open to every address"
	switch {
	case !allowed.Everyone():
		reach = "only for the addresses of admin_allowed_ips"
	case local:
		reach = "this machine only"
	}
	log.Printf("Admin page (xvserv-admin): %s://%s/ (%s)", scheme, net.JoinHostPort(host, strconv.Itoa(cfg.AdminPort)), reach)
	if pw != "" {
		log.Printf("Admin password (shown once; \"xvserver admin-password\" makes a new one): %s", pw)
	}
	return nil
}

// adminHosts are the names and addresses a self-signed certificate of the
// admin page is made for: where it listens, the public host and the
// addresses of this machine.
func adminHosts(cfg *ServerConfig) []string {
	hosts := []string{"localhost"}
	if ip := net.ParseIP(cfg.AdminListen); cfg.AdminListen != "" && (ip == nil || !ip.IsUnspecified()) {
		hosts = append(hosts, cfg.AdminListen)
	}
	if cfg.PublicHost != "" && cfg.PublicHost != "auto" {
		hosts = append(hosts, cfg.PublicHost)
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
			hosts = append(hosts, ipn.IP.String())
		}
	}
	return hosts
}
