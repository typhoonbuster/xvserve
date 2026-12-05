package admin

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"xvserver/internal/limit"
)

// Allowed is who may reach the page (admin_allowed_ips): everyone, or only
// the clients of some addresses and networks. A client that is not allowed
// is turned away as soon as it connects, before anything is served.
//
// A client is judged by the address it connects from. Where something else
// connects in the clients' place (a reverse proxy, or a container network
// that hides their addresses), that address is the one of the proxy or of
// the gateway, for every client.
type Allowed struct {
	everyone bool
	networks []netip.Prefix
}

// ParseAllowed reads admin_allowed_ips: IP addresses ("192.168.1.20",
// "2001:db8::5") and networks ("192.168.1.0/24"). "0.0.0.0" (or "::") stands
// for every address.
func ParseAllowed(list []string) (Allowed, error) {
	var a Allowed
	if len(list) == 0 {
		return a, fmt.Errorf("no address: nobody could open the page (0.0.0.0 allows every address)")
	}
	for _, s := range list {
		s = strings.TrimSpace(s)
		network, err := netip.ParsePrefix(s)
		if err != nil {
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return a, fmt.Errorf("%q is not an IP address or a network (such as 192.168.1.20 or 192.168.1.0/24)", s)
			}
			if addr.IsUnspecified() {
				a.everyone = true
				continue
			}
			addr = addr.WithZone("").Unmap()
			network = netip.PrefixFrom(addr, addr.BitLen())
		}
		if network.Bits() == 0 {
			a.everyone = true
			continue
		}
		a.networks = append(a.networks, network.Masked())
	}
	return a, nil
}

// Everyone reports whether every address may reach the page.
func (a Allowed) Everyone() bool { return a.everyone }

// Allows reports whether the client at an address ("host:port") may reach
// the page.
func (a Allowed) Allows(hostport string) bool {
	if a.everyone {
		return true
	}
	ap, err := netip.ParseAddrPort(hostport)
	if err != nil {
		return false
	}
	client := ap.Addr().WithZone("").Unmap()
	for _, network := range a.networks {
		if network.Contains(client) {
			return true
		}
	}
	return false
}

// Listener wraps the listener of the page: it only takes the clients that
// are allowed, and closes the connection of any other at once.
func (a Allowed) Listener(ln net.Listener) net.Listener {
	if a.everyone {
		return ln
	}
	return &allowedOnly{Listener: ln, allowed: a, refused: limit.NewLines(1, time.Hour)}
}

type allowedOnly struct {
	net.Listener
	allowed Allowed
	refused *limit.Lines // anyone on the network can cause these lines
}

func (l *allowedOnly) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.allowed.Allows(conn.RemoteAddr().String()) {
			return conn, nil
		}
		conn.Close()
		l.refused.Printf("[admin] refused a client whose address is not in admin_allowed_ips")
	}
}
