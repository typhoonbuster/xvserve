package admin

import (
	"net"
	"net/netip"
	"time"

	"xvserver/internal/limit"
)

// The page is for the people who run the server, not for the Internet: it
// only answers clients on this machine or on a private network, whose
// addresses cannot be reached from the Internet. Any other client is turned
// away as soon as it connects, before anything is served.
//
// A client is judged by the address it connects from. Where something else
// connects in the clients' place (a reverse proxy, or a container network
// that hides their addresses), every client looks like one of a private
// network: there, what opens the port of the page must choose who reaches it.

// OnPrivateNetwork reports whether the address of a client ("host:port") is
// this machine or one of a private network: loopback, the private ranges of
// IPv4 (10/8, 172.16/12, 192.168/16) and of IPv6 (fc00::/7), and link-local
// addresses.
func OnPrivateNetwork(hostport string) bool {
	ap, err := netip.ParseAddrPort(hostport)
	if err != nil {
		return false
	}
	a := ap.Addr().Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

// PrivateOnly wraps the listener of the page: it only takes the clients
// OnPrivateNetwork accepts, and closes the connection of any other at once.
func PrivateOnly(ln net.Listener) net.Listener {
	return &privateOnly{Listener: ln, refused: limit.NewLines(1, time.Hour)}
}

type privateOnly struct {
	net.Listener
	refused *limit.Lines // anyone on the Internet can cause these lines
}

func (l *privateOnly) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if OnPrivateNetwork(conn.RemoteAddr().String()) {
			return conn, nil
		}
		conn.Close()
		l.refused.Printf("[admin] refused a client that is not on this machine or a private network")
	}
}
