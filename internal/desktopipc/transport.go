// Package desktopipc keeps desktop resources independent of protocol sessions.
package desktopipc

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/rpc"
	"sync"
	"time"
)

const AddressEnv = "ANYKVM_DESKTOP_ADDRESS"
const TokenEnv = "ANYKVM_DESKTOP_TOKEN"
const CaptureOnlyEnv = "ANYKVM_CAPTURE_ONLY"

// Broker accepts only authenticated workers. Tokens are generated per service
// lifetime. The login-user video helper uses a different broker and secret.
type Broker struct {
	mu                     sync.Mutex
	listener               net.Listener
	client                 *rpc.Client
	expectedPID, clientPID uint32
	generation             uint64
	changed                chan struct{}
	closed                 bool
	token                  [32]byte
}

func NewBroker() (*Broker, error) {
	b := &Broker{changed: make(chan struct{})}
	if _, err := rand.Read(b.token[:]); err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b.listener = l
	go b.accept()
	return b, nil
}
func (b *Broker) Environment() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return map[string]string{AddressEnv: b.listener.Addr().String(), TokenEnv: hex.EncodeToString(b.token[:])}
}

// SetWorkerProcessID is supplied by the trusted process supervisor before the
// child is resumed. RPC payloads cannot choose a process for NT-handle copying.
func (b *Broker) SetWorkerProcessID(pid uint32) { b.mu.Lock(); b.expectedPID = pid; b.mu.Unlock() }
func (b *Broker) connectionProcessID(c *rpc.Client) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client != c {
		return 0
	}
	return b.clientPID
}

// ResetCredentials revokes a departing login user's helper capability before
// the next helper starts. The SYSTEM broker never needs to share this secret.
func (b *Broker) ResetCredentials() error {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		b.Close() // Revocation must fail closed even if randomness is unavailable.
		return err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return net.ErrClosed
	}
	old := b.client
	b.client = nil
	b.token = token
	b.expectedPID, b.clientPID = 0, 0
	b.notify()
	b.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}
func (b *Broker) notify() { close(b.changed); b.changed = make(chan struct{}) }
func (b *Broker) accept() {
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		go func() {
			conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			var token [32]byte
			_, err := io.ReadFull(conn, token[:])
			if err != nil {
				conn.Close()
				return
			}
			conn.SetReadDeadline(time.Time{})
			c := rpc.NewClient(conn)
			b.mu.Lock()
			if b.closed || subtle.ConstantTimeCompare(token[:], b.token[:]) != 1 {
				b.mu.Unlock()
				c.Close()
				return
			}
			old := b.client
			b.client = c
			b.clientPID = b.expectedPID
			b.generation++
			b.notify()
			b.mu.Unlock()
			if old != nil {
				old.Close()
			}
		}()
	}
}
func (b *Broker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	b.notify()
	b.listener.Close()
	if b.client != nil {
		b.client.Close()
	}
	return nil
}
func (b *Broker) current(stop <-chan struct{}) (*rpc.Client, uint64, error) {
	for {
		b.mu.Lock()
		c, g, w, closed := b.client, b.generation, b.changed, b.closed
		b.mu.Unlock()
		if closed {
			return nil, 0, net.ErrClosed
		}
		select {
		case <-stop:
			return nil, 0, net.ErrClosed
		default:
		}
		if c != nil {
			return c, g, nil
		}
		select {
		case <-stop:
			return nil, 0, net.ErrClosed
		case <-w:
		}
	}
}
func (b *Broker) failed(c *rpc.Client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client == c {
		b.client = nil
		b.notify()
	}
	c.Close()
}

func (b *Broker) available() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.closed && b.client != nil
}

func (b *Broker) callTimeout(method string, arg, reply any, timeout time.Duration) error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return errors.New("desktop is transitioning")
	}
	done := c.Go("Desktop."+method, arg, reply, make(chan *rpc.Call, 1)).Done
	select {
	case result := <-done:
		return result.Error
	case <-time.After(timeout):
		b.failed(c)
		return errors.New("desktop operation timed out")
	}
}

// call never replays commands. Only capture callers explicitly retry after a
// worker generation ends; input submitted during transitions is discarded.
func (b *Broker) call(method string, arg, reply any) error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c == nil {
		return errors.New("desktop is transitioning")
	}
	err := c.Call("Desktop."+method, arg, reply)
	if err != nil {
		if _, ok := err.(rpc.ServerError); !ok {
			b.failed(c)
		}
	}
	return err
}

// Serve joins the broker, then serves RPC until the supervisor stops this worker.
func Serve(address, token string, receiver any, stop <-chan struct{}) error {
	secret, err := hex.DecodeString(token)
	if err != nil || len(secret) != 32 {
		return errors.New("invalid desktop worker token")
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return errors.New("desktop worker endpoint is not loopback")
	}
	c, err := net.DialTimeout("tcp4", address, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err = c.Write(secret); err != nil {
		return err
	}
	server := rpc.NewServer()
	if err = server.RegisterName("Desktop", receiver); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-stop:
			c.Close()
		case <-done:
		}
	}()
	server.ServeConn(c)
	close(done)
	if closer, ok := receiver.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
	return nil
}
