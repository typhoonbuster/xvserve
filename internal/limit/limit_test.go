package limit

import (
	"bytes"
	"log"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAddress(t *testing.T) {
	for ip, want := range map[string]string{
		"203.0.113.7":          "203.0.113.7",
		"::ffff:203.0.113.7":   "203.0.113.7",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2::1":      "2001:db8:1:2::/64",
		"2001:db8:1:3::1":      "2001:db8:1:3::/64",
		"fe80::1%eth0":         "fe80::/64",
		"::1":                  "::/64",
		"not an address":       "not an address",
	} {
		if got := Address(ip); got != want {
			t.Errorf("Address(%q) = %q, want %q", ip, got, want)
		}
	}
	if got := AddressOf("[2001:db8:1:2::9]:4000"); got != "2001:db8:1:2::/64" {
		t.Errorf("AddressOf: %q", got)
	}
	if got := AddressOf("203.0.113.7:4000"); got != "203.0.113.7" {
		t.Errorf("AddressOf: %q", got)
	}
}

func TestRate(t *testing.T) {
	l := NewRate(2, time.Minute)
	if !l.Allow("a") || !l.Allow("a") || l.Allow("a") {
		t.Fatal("third event within the window allowed")
	}
	if !l.Allow("b") {
		t.Fatal("other address limited")
	}
	l.hits["a"] = []time.Time{time.Now().Add(-2 * time.Minute), time.Now().Add(-2 * time.Minute)}
	if !l.Allow("a") {
		t.Fatal("events of a past window still counted")
	}
}

func TestBucket(t *testing.T) {
	now := time.Now()
	b := Bucket{PerSecond: 2, Burst: 3}
	for i := 0; i < 3; i++ {
		if !b.Take(now) {
			t.Fatalf("burst: event %d refused", i)
		}
	}
	if b.Take(now) {
		t.Fatal("event over the burst allowed")
	}
	if now = now.Add(time.Second); !b.Take(now) || !b.Take(now) || b.Take(now) {
		t.Fatal("two tokens a second expected")
	}
	if now = now.Add(time.Hour); !b.Take(now) || !b.Take(now) || !b.Take(now) || b.Take(now) {
		t.Fatal("a long rest fills the bucket, no more")
	}
}

func TestLines(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	l := NewLines(2, time.Minute)
	for i := 0; i < 5; i++ {
		l.Printf("refused %d", i)
	}
	if got := strings.Count(buf.String(), "refused"); got != 2 {
		t.Fatalf("%d lines logged, want 2: %s", got, buf.String())
	}
	l.start = time.Now().Add(-2 * time.Minute) // the window is over
	l.Printf("refused again")
	if !strings.Contains(buf.String(), "3 more lines") || !strings.Contains(buf.String(), "refused again") {
		t.Fatalf("no report of the dropped lines: %s", buf.String())
	}
}

func TestListener(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := Listener(inner, 3, 2)
	defer ln.Close()
	accepted := make(chan net.Conn, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	dial := func(from byte) net.Conn {
		d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, from)}}
		c, err := d.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	// served reports whether the server kept the connection.
	served := func(c net.Conn) bool {
		select {
		case s := <-accepted:
			t.Cleanup(func() { s.Close() })
			return true
		case <-time.After(300 * time.Millisecond):
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("data from a refused connection")
		}
		return false
	}
	if !served(dial(2)) || !served(dial(2)) {
		t.Fatal("two connections of an address refused")
	}
	if served(dial(2)) {
		t.Fatal("third connection of an address served")
	}
	if !served(dial(3)) {
		t.Fatal("another address refused")
	}
	if served(dial(4)) {
		t.Fatal("connection over the total served")
	}
}

// TestListenerRelease checks that a closed connection gives its place back.
func TestListenerRelease(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := Listener(inner, 1, 1)
	defer ln.Close()
	for i := 0; i < 3; i++ {
		c, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		s, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		s.Close() // closing twice gives the place back once
		c.Close()
	}
	if l := ln.(*listener); l.n != 0 || len(l.open) != 0 {
		t.Fatalf("connections still counted: %d %v", l.n, l.open)
	}
}
