package limit

import (
	"net"
	"sync"
)

// Listener wraps a listener so that it serves at most total connections at
// once, and perAddress of them for one Address: a connection over a limit
// is closed at once. It protects the servers that have no limit of their
// own (the HTTPS API and the admin page).
func Listener(ln net.Listener, total, perAddress int) net.Listener {
	return &listener{Listener: ln, total: total, perAddress: perAddress, open: map[string]int{}}
}

type listener struct {
	net.Listener
	total, perAddress int

	mu   sync.Mutex
	n    int
	open map[string]int // connections of each address
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		addr := AddressOf(conn.RemoteAddr().String())
		l.mu.Lock()
		ok := l.n < l.total && l.open[addr] < l.perAddress
		if ok {
			l.n++
			l.open[addr]++
		}
		l.mu.Unlock()
		if !ok {
			conn.Close()
			continue
		}
		return &counted{Conn: conn, l: l, addr: addr}, nil
	}
}

// release forgets a closed connection.
func (l *listener) release(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n--
	if l.open[addr]--; l.open[addr] <= 0 {
		delete(l.open, addr)
	}
}

// counted is a connection counted by its listener until it is closed.
type counted struct {
	net.Conn
	l    *listener
	addr string
	once sync.Once
}

func (c *counted) Close() error {
	c.once.Do(func() { c.l.release(c.addr) })
	return c.Conn.Close()
}
