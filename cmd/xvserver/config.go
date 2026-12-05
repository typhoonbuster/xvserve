package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"

	"xvserver/internal/admin"
	"xvserver/internal/api"
	"xvserver/internal/game"
)

// ServerConfig is the content of xvserver.json.
type ServerConfig struct {
	// Address given to the games for the real-time servers. "auto" (default)
	// hands back the name the game used for the API (HTTP Host header): its
	// own server name, which xvredirect answers with this server's address.
	PublicHost string `json:"public_host"`
	// HTTPS API port, the port of xvredirect.ini (default 32346).
	HTTPSPort int    `json:"https_port"`
	CertFile  string `json:"cert_file"`
	KeyFile   string `json:"key_file"`
	RTPort    int    `json:"rt_port"`
	NRTPort   int    `json:"nrt_port"`
	Listen    string `json:"listen"` // bind address ("" = all interfaces)
	// AES-128 key of every Hall session (32 hex digits), to read captures
	// when debugging. "" (default): each player gets a random key of its
	// own every time it enters a Hall.
	CipherKey string `json:"cipher_key"`
	DataFile  string `json:"data_file"`
	// Directory of the optional log files (http.jsonl, and rt.log / nrt.log
	// with trace_packets). "" = console only.
	LogDir string `json:"log_dir"`
	// Halls, filled one after the other in this order.
	Halls []api.HallConfig  `json:"lobbies"`
	News  []api.Information `json:"news"`
	// RequireSteamTicket only accepts players whose Steam ticket proves they
	// own the game (checked offline with Steam's public key).
	RequireSteamTicket bool `json:"require_steam_ticket"`
	// Connections allowed per address on each Hall server (each game uses
	// one): players behind the same NAT share an address.
	MaxConnsPerIP int `json:"max_connections_per_ip"`
	// Debug logs what players do: one line per request and Hall action, and
	// the requests in http.jsonl (Steam tickets and Steam ids redacted).
	Debug bool `json:"debug"`
	// TracePackets dumps every Hall packet to rt.log / nrt.log (protocol
	// debugging only: large files).
	TracePackets bool `json:"trace_packets"`
	// Server-side push of Hall positions (ms, 0 = off). See
	// hallserver.Config.PushInterval.
	RTPushIntervalMs int `json:"rt_push_interval_ms"`
	// Avatars that moved carried by one answer of the positions server at
	// most (0 = no limit). See hallserver.Config.MaxMoving.
	RTMaxMovingAvatars int `json:"rt_max_moving_avatars"`
	// PatrolRewards are the rewards of an avatar lent to other players while
	// its owner is away ("auto patrol"); absent = defaults.
	PatrolRewards *api.PatrolRewards `json:"patrol_rewards,omitempty"`
	// Administration page xvserv-admin (0 = off). It listens on AdminListen
	// ("" = all interfaces, the default) and is served over HTTPS, with the
	// certificate of AdminCertFile / AdminKeyFile (created self-signed when
	// missing); on an address of this machine alone (127.0.0.1), over plain
	// HTTP. AdminAllowedIPs are the clients that may reach it: IP addresses
	// and networks ("192.168.1.0/24"); "0.0.0.0" (default) is every address.
	AdminPort         int      `json:"admin_port"`
	AdminListen       string   `json:"admin_listen"`
	AdminAllowedIPs   []string `json:"admin_allowed_ips"`
	AdminPasswordFile string   `json:"admin_password_file"` // hash of its password
	AdminCertFile     string   `json:"admin_cert_file"`
	AdminKeyFile      string   `json:"admin_key_file"`
}

// DefaultAPIPort is the HTTPS API port used by default by the server and
// set in xvredirect.ini: an unprivileged port, next to the Hall ports, so
// the server needs no special rights.
const DefaultAPIPort = 32346

// DefaultAdminPort is the port of the administration page.
const DefaultAdminPort = 32350

func defaultServerConfig() ServerConfig {
	return ServerConfig{
		PublicHost: "auto",
		HTTPSPort:  DefaultAPIPort,
		CertFile:   "xvserver-cert.pem",
		KeyFile:    "xvserver-key.pem",
		RTPort:     32348,
		NRTPort:    32349,
		DataFile:   "xvserver-data.json",
		LogDir:     "logs",
		// Halls are filled one after the other: the next one only opens
		// when the previous ones are full.
		Halls: []api.HallConfig{
			{ID: 1, MaxUser: 50}, {ID: 2, MaxUser: 50}, {ID: 3, MaxUser: 50},
			{ID: 4, MaxUser: 50}, {ID: 5, MaxUser: 50},
		},
		News: []api.Information{{
			Title: "Private server", Type: 0,
			Message: "Welcome to this private Xenoverse server.",
			BeginAt: "2015-01-01 00:00:00", EndAt: "2099-12-31 23:59:59",
		}},
		RequireSteamTicket: true,
		MaxConnsPerIP:      32,
		RTMaxMovingAvatars: 25,
		AdminPort:          DefaultAdminPort,
		AdminAllowedIPs:    []string{"0.0.0.0"},
		AdminPasswordFile:  "xvserver-admin.hash",
		AdminCertFile:      "xvserver-admin-cert.pem",
		AdminKeyFile:       "xvserver-admin-key.pem",
	}
}

// loadConfig reads a configuration file over the defaults. With create, a
// missing file is written with the defaults.
func loadConfig(path string, create bool) (ServerConfig, error) {
	cfg := defaultServerConfig()
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &cfg); err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
	case os.IsNotExist(err) && create:
		b, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(path, b, 0o600); err != nil { // it may hold cipher_key
			return cfg, err
		}
		log.Printf("default configuration written to %s", path)
	case !os.IsNotExist(err):
		return cfg, err
	}
	return cfg, nil
}

// checkConfig validates the configuration.
func checkConfig(cfg *ServerConfig) error {
	for _, p := range []struct {
		name string
		port int
	}{{"https_port", cfg.HTTPSPort}, {"rt_port", cfg.RTPort}, {"nrt_port", cfg.NRTPort}} {
		if p.port < 1 || p.port > 65535 {
			return fmt.Errorf("invalid %s %d", p.name, p.port)
		}
	}
	if len(cfg.Halls) == 0 {
		return fmt.Errorf("at least one lobby is needed")
	}
	seen := map[game.HallID]bool{}
	for _, hc := range cfg.Halls {
		if hc.ID == 0 || hc.MaxUser <= 0 || hc.MaxUser > 1000 || seen[hc.ID] {
			return fmt.Errorf("invalid lobby %+v (aid must be unique and > 0, maxUser 1..1000)", hc)
		}
		seen[hc.ID] = true
	}
	if cfg.RTPushIntervalMs < 0 {
		cfg.RTPushIntervalMs = 0
	}
	if cfg.RTMaxMovingAvatars < 0 {
		cfg.RTMaxMovingAvatars = 0
	}
	if cfg.AdminPort < 0 || cfg.AdminPort > 65535 {
		return fmt.Errorf("invalid admin_port %d", cfg.AdminPort)
	}
	if cfg.AdminPort > 0 {
		if _, err := admin.ParseAllowed(cfg.AdminAllowedIPs); err != nil {
			return fmt.Errorf("admin_allowed_ips: %w", err)
		}
	}
	if cfg.AdminPort > 0 && cfg.AdminPasswordFile == "" {
		return fmt.Errorf("admin_password_file is needed with admin_port")
	}
	if cfg.AdminPort > 0 && !admin.IsLoopback(cfg.AdminListen) && (cfg.AdminCertFile == "" || cfg.AdminKeyFile == "") {
		return fmt.Errorf("admin_cert_file and admin_key_file are needed when admin_listen is not this machine")
	}
	if r := cfg.PatrolRewards; r != nil {
		for _, v := range []int{r.ExpPerMatch, r.ZenyPerMatch, r.ExpPerWin, r.ZenyPerWin, r.ZenyPerThanks} {
			if v < 0 || v > 1000000 {
				return fmt.Errorf("invalid patrol_rewards %+v (0..1000000)", *r)
			}
		}
	}
	return nil
}
