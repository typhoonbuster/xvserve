package admin

import (
	"errors"
	"net"
	"testing"
)

func TestOnPrivateNetwork(t *testing.T) {
	for client, want := range map[string]bool{
		// this machine
		"127.0.0.1:50000": true, "127.8.9.10:50000": true, "[::1]:50000": true,
		// private networks
		"10.1.2.3:50000": true, "172.16.0.1:50000": true, "172.31.255.254:50000": true,
		"192.168.1.20:50000": true, "[fd12:3456:789a::1]:50000": true,
		"[::ffff:192.168.1.20]:50000": true,
		// link-local addresses
		"169.254.10.20:50000": true, "[fe80::1%eth0]:50000": true,
		// the Internet, and the ranges next to the private ones
		"203.0.113.7:50000": false, "198.51.100.8:50000": false, "[2001:db8::1]:50000": false,
		"[::ffff:203.0.113.7]:50000": false, "9.255.255.255:50000": false, "11.0.0.1:50000": false,
		"172.15.255.255:50000": false, "172.32.0.1:50000": false, "192.169.0.1:50000": false,
		"100.64.0.1:50000": false, "[fe00::1]:50000": false,
		// not the address of a client
		"": false, "localhost:50000": false, "10.1.2.3": false, "@": false,
	} {
		if got := OnPrivateNetwork(client); got != want {
			t.Errorf("OnPrivateNetwork(%q) = %v, want %v", client, got, want)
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

// Clients from the Internet are turned away at once; the others get through
// untouched.
func TestPrivateOnly(t *testing.T) {
	internet := &fakeConn{client: "203.0.113.7:50000"}
	network := &fakeConn{client: "192.168.1.20:50000"}
	internet6 := &fakeConn{client: "[2001:db8::1]:50000"}
	machine := &fakeConn{client: "127.0.0.1:50000"}
	ln := PrivateOnly(&fakeListener{clients: []*fakeConn{internet, network, internet6, machine}})
	for _, want := range []*fakeConn{network, machine} {
		conn, err := ln.Accept()
		if err != nil || conn != net.Conn(want) {
			t.Fatalf("accepted %v, %v; want the client at %s", conn, err, want.client)
		}
	}
	if _, err := ln.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("after the last client: %v", err)
	}
	if !internet.closed || !internet6.closed {
		t.Error("a client from the Internet was not turned away")
	}
	if network.closed || machine.closed {
		t.Error("an accepted client was closed")
	}
}
