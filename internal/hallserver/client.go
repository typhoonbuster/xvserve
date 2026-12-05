package hallserver

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"xvserver/internal/game"
	"xvserver/internal/hall"
	"xvserver/internal/proto"
)

// Client is one connected game.
type Client struct {
	srv     *server
	conn    net.Conn
	addr    string           // what the limits count as its address (limit.Address)
	helloID game.CharacterID // the character the game gave in its HELLO
	// cipher is the key of the connection: the one of that character (nil
	// before the HELLO, and for a character that has none).
	cipher *proto.Cipher

	out       chan []byte
	done      chan struct{}
	closeOnce sync.Once

	login atomic.Pointer[Login] // set once, at the log-in
	// player is the player of the NRT server (only used by the goroutine of
	// the connection).
	player *hall.Player
}

// Login is who a game logged in as: its character, the Hall enterlobby
// gave it, its account (the 16 hex digits of its Steam ID) and its region
// ("eu", "us", "jp", "sa").
type Login struct {
	Character game.CharacterID
	Hall      game.HallID
	Account   game.Account
	Region    string
}

// LoggedIn reports whether the game logged in.
func (c *Client) LoggedIn() bool { return c.login.Load() != nil }

// Login returns who the game logged in as (zero before its log-in).
func (c *Client) Login() Login {
	if l := c.login.Load(); l != nil {
		return *l
	}
	return Login{}
}

// Close drops the connection.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

var errClosed = errors.New("connection closed")

// Send queues a (non-HELLO) packet for the client, dumped with
// trace_packets. It never blocks: a client whose queue is full is
// disconnected.
func (c *Client) Send(data []byte) {
	c.srv.tracef("-> id=%d %x", c.Login().Character, data)
	c.sendRaw(proto.EncodePacket(c.cipher, data))
}

func (c *Client) sendRaw(b []byte) error {
	select {
	case <-c.done:
		return errClosed
	default:
	}
	select {
	case c.out <- b:
		return nil
	default:
		c.srv.refused.Printf("[%s] client too slow, connection closed", c.srv.Name)
		c.Close()
		return errClosed
	}
}

// writeLoop sends the queued packets.
func (c *Client) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case b := <-c.out:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := c.conn.Write(b); err != nil {
				c.Close()
				return
			}
		}
	}
}
