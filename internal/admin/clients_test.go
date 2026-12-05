package admin

import (
	"errors"
	"net"
	"testing"
)

func TestAllowed(t *testing.T) {
	clients := []string{
		"127.0.0.1:50000", "[::1]:50000", "192.168.1.20:50000", "192.168.1.21:50000",
		"[::ffff:192.168.1.20]:50000", "10.1.2.3:50000", "203.0.113.7:50000",
		"[2001:db8::5]:50000", "[2001:db8:0:1::9]:50000", "[fe80::1%eth0]:50000",
	}
	for _, tc := range []struct {
		list    []string
		allowed []string // of clients; nil = every one of them
	}{
		{list: []string{"0.0.0.0"}},
		{list: []string{"::"}},
		{list: []string{"0.0.0.0/0"}},
		{list: []string{"192.168.1.20", "0.0.0.0"}},
		{list: []string{"192.168.1.20"}, allowed: []string{"192.168.1.20:50000", "[::ffff:192.168.1.20]:50000"}},
		{list: []string{" 192.168.1.0/24 ", "127.0.0.1"},
			allowed: []string{"127.0.0.1:50000", "192.168.1.20:50000", "192.168.1.21:50000", "[::ffff:192.168.1.20]:50000"}},
		// A network written with one of its addresses is that network.
		{list: []string{"10.1.2.99/8"}, allowed: []string{"10.1.2.3:50000"}},
		{list: []string{"2001:db8::5", "::1"}, allowed: []string{"[::1]:50000", "[2001:db8::5]:50000"}},
		{list: []string{"2001:db8::/32"}, allowed: []string{"[2001:db8::5]:50000", "[2001:db8:0:1::9]:50000"}},
		{list: []string{"fe80::/10"}, allowed: []string{"[fe80::1%eth0]:50000"}},
		{list: []string{"::ffff:203.0.113.7"}, allowed: []string{"203.0.113.7:50000"}},
	} {
		a, err := ParseAllowed(tc.list)
		if err != nil {
			t.Errorf("ParseAllowed(%q): %v", tc.list, err)
			continue
		}
		if a.Everyone() != (tc.allowed == nil) {
			t.Errorf("%q: Everyone() = %v", tc.list, a.Everyone())
		}
		want := map[string]bool{}
		for _, c := range tc.allowed {
			want[c] = true
		}
		for _, c := range clients {
			if got := a.Allows(c); got != (tc.allowed == nil || want[c]) {
				t.Errorf("%q: Allows(%q) = %v", tc.list, c, got)
			}
		}
		// What is not the address of a client is only let in with everyone.
		for _, c := range []string{"", "192.168.1.20", "localhost:50000"} {
			if a.Allows(c) != a.Everyone() {
				t.Errorf("%q: Allows(%q) = %v", tc.list, c, a.Allows(c))
			}
		}
	}
	for _, list := range [][]string{nil, {}, {""}, {"localhost"}, {"192.168.1"}, {"192.168.1.0/33"},
		{"192.168.1.20", "home.example"}, {"192.168.1.20:32350"}} {
		if _, err := ParseAllowed(list); err == nil {
			t.Errorf("ParseAllowed(%q): accepted", list)
		}
	}
}

// fakeListener hands out the connections of clients, in order.
type fakeListener struct{ clients []*fakeConn }

func (l *fakeListener) Accept() (net.Conn, error) {
	if len(l.clients) == 0 {
		return nil, net.ErrClosed
	}
	c := l.clients[0]
	l.clients = l.clients[1:]
	return c, nil
}
func (l *fakeListener) Close() error   { return nil }
func (l *fakeListener) Addr() net.Addr { return fakeAddr("") }

// fakeConn is the connection of a client at a given address.
type fakeConn struct {
	net.Conn
	client string
	closed bool
}

func (c *fakeConn) RemoteAddr() net.Addr { return fakeAddr(c.client) }
func (c *fakeConn) Close() error         { c.closed = true; return nil }

type fakeAddr string

func (a fakeAddr) Network() string { return "tcp" }
func (a fakeAddr) String() string  { return string(a) }

// Clients that are not allowed are turned away at once; the others get
// through untouched.
func TestAllowedListener(t *testing.T) {
	stranger := &fakeConn{client: "203.0.113.7:50000"}
	listed := &fakeConn{client: "192.168.1.20:50000"}
	stranger6 := &fakeConn{client: "[2001:db8::1]:50000"}
	machine := &fakeConn{client: "127.0.0.1:50000"}
	everyone := []*fakeConn{stranger, listed, stranger6, machine}

	a, err := ParseAllowed([]string{"192.168.1.0/24", "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	ln := a.Listener(&fakeListener{clients: everyone})
	for _, want := range []*fakeConn{listed, machine} {
		conn, err := ln.Accept()
		if err != nil || conn != net.Conn(want) {
			t.Fatalf("accepted %v, %v; want the client at %s", conn, err, want.client)
		}
	}
	if _, err := ln.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("after the last client: %v", err)
	}
	if !stranger.closed || !stranger6.closed {
		t.Error("a client that is not allowed was not turned away")
	}
	if listed.closed || machine.closed {
		t.Error("an allowed client was closed")
	}

	// With every address allowed, the listener is left as it is.
	a, _ = ParseAllowed([]string{"0.0.0.0"})
	inner := &fakeListener{clients: everyone}
	if ln := a.Listener(inner); ln != net.Listener(inner) {
		t.Error("every address allowed: the listener was wrapped")
	}
}
