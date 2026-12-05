// Package limit holds the limits that keep one client, or one address, from
// taking the server away from the others: events and connections per
// address, request rates and log lines.
//
// Addresses are only kept in memory, for as long as a limit needs them.
package limit

import (
	"log"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Address returns what the limits count as one address: an IPv4 address,
// or the /64 network of an IPv6 address (one machine usually owns a whole
// /64, so its addresses must share their limits). ip is an address as
// text, without a port.
func Address(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}

// AddressOf returns the Address of a "host:port" (a remote address).
func AddressOf(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return Address(host)
}

// Rate allows n events per window and per key (an address): the log-ins of
// the API and of the admin page. Keys are forgotten after one window.
type Rate struct {
	mu        sync.Mutex
	n         int
	window    time.Duration
	hits      map[string][]time.Time
	lastPrune time.Time
}

// NewRate allows n events per window and per key.
func NewRate(n int, window time.Duration) *Rate {
	return &Rate{n: n, window: window, hits: map[string][]time.Time{}}
}

// Allow records an event for key and reports whether it is within the limit.
func (l *Rate) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Sub(l.lastPrune) > l.window {
		l.lastPrune = now
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > l.window {
				delete(l.hits, k)
			}
		}
	}
	h := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			h = append(h, t)
		}
	}
	if len(h) >= l.n {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	return true
}

// Bucket limits a rate: it gains PerSecond tokens a second, keeps at most
// Burst, and each event takes one. It starts full. A Bucket is not safe for
// use by several goroutines: its owner locks it.
type Bucket struct {
	PerSecond, Burst float64

	tokens float64
	last   time.Time
}

// Take takes a token if there is one.
func (b *Bucket) Take(now time.Time) bool {
	if b.last.IsZero() {
		b.tokens = b.Burst
	} else {
		b.tokens = min(b.tokens+now.Sub(b.last).Seconds()*b.PerSecond, b.Burst)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Lines limits the log lines that anyone on the network can cause (refused
// log-ins, unknown requests...): at most n per window. The lines over the
// limit are counted and reported in one line once the window is over.
type Lines struct {
	mu      sync.Mutex
	n       int
	window  time.Duration
	start   time.Time
	written int
	dropped int
}

// NewLines allows n log lines per window.
func NewLines(n int, window time.Duration) *Lines {
	return &Lines{n: n, window: window}
}

// Printf logs a line like log.Printf, unless the limit is reached.
func (l *Lines) Printf(format string, a ...any) {
	l.mu.Lock()
	now := time.Now()
	if now.Sub(l.start) > l.window {
		if l.dropped > 0 {
			log.Printf("(%d more lines of this kind were not logged)", l.dropped)
		}
		l.start, l.written, l.dropped = now, 0, 0
	}
	ok := l.written < l.n
	if ok {
		l.written++
	} else {
		l.dropped++
	}
	l.mu.Unlock()
	if ok {
		log.Printf(format, a...)
	}
}
