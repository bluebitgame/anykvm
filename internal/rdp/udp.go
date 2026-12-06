package rdp

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// MS-RDPEUDP v1 uses network byte order, independently of RDP's little-endian
// tunnel PDUs. FEC is optional; reliable delivery here uses selective ACKs.
const (
	udpSYN       = 0x0001
	udpACK       = 0x0004
	udpDATA      = 0x0008
	udpFEC       = 0x0010
	udpAckOfAcks = 0x0100
	udpLossy     = 0x0200
	udpWindow    = 128
	udpMTU       = 1232
)

type udpPacket struct {
	ack           uint32
	window, flags uint16
	vector        []byte
	sequence      uint32
	payload       []byte
}

func parseUDPPacket(p []byte) (udpPacket, error) {
	var d udpPacket
	if len(p) < 8 {
		return d, errProtocol
	}
	d.ack, d.window, d.flags = be.Uint32(p), be.Uint16(p[4:]), be.Uint16(p[6:])
	p = p[8:]
	if d.flags&udpSYN != 0 {
		if len(p) < 8 || d.flags&(udpDATA|udpLossy|udpFEC) != 0 {
			return d, errProtocol
		}
		d.sequence, d.payload = be.Uint32(p), p[4:8]
		for _, mtu := range []uint16{be.Uint16(p[4:]), be.Uint16(p[6:])} {
			if mtu < 1132 || mtu > udpMTU {
				return d, errProtocol
			}
		}
		return d, nil
	}
	if d.flags&udpACK != 0 {
		if len(p) < 2 {
			return d, errProtocol
		}
		n := int(be.Uint16(p))
		padded := (2 + n + 3) &^ 3
		if n > 2048 || padded > len(p) {
			return d, errProtocol
		}
		d.vector, p = p[2:2+n], p[padded:]
		for _, v := range d.vector {
			if v>>6 != 0 && v>>6 != 3 {
				return d, errProtocol
			}
		}
	}
	if d.flags&udpAckOfAcks != 0 {
		if len(p) < 4 {
			return d, errProtocol
		}
		p = p[4:]
	}
	if d.flags&udpDATA != 0 && d.flags&udpFEC == 0 {
		if len(p) < 8 {
			return d, errProtocol
		}
		d.sequence, d.payload = be.Uint32(p[4:]), p[8:]
	}
	return d, nil
}

func udpHeader(ack uint32, flags uint16) []byte {
	p := make([]byte, 8)
	be.PutUint32(p, ack)
	be.PutUint16(p[4:], udpWindow)
	be.PutUint16(p[6:], flags)
	return p
}

type udpSent struct {
	data    []byte
	sent    time.Time
	retries int
	timeout time.Duration
}

// udpConn provides the ordered, reliable byte stream required by crypto/tls.
// All queues are bounded; the dispatcher never blocks on a peer's application.
type udpConn struct {
	mu                             sync.Mutex
	writeMu                        sync.Mutex
	local, remote                  net.Addr
	send                           func([]byte) error
	done                           chan struct{}
	readWake, writeWake            chan struct{}
	err                            error
	rd, wd                         time.Time
	read                           bytes.Buffer
	recv                           map[uint32][]byte
	history                        map[uint32]bool
	nextRead, highest, initialRead uint32
	nextWrite, coded               uint32
	pending                        map[uint32]*udpSent
	peerWindow, congestion         int
	established                    bool
	syn                            []byte
	synSent                        time.Time
	synRetries                     int
	mtu                            int
}

func newUDPConn(local, remote net.Addr, syn udpPacket, send func([]byte) error) *udpConn {
	var seed [4]byte
	_, _ = rand.Read(seed[:])
	isn := be.Uint32(seed[:])
	c := &udpConn{local: local, remote: remote, send: send, done: make(chan struct{}),
		readWake: make(chan struct{}, 1), writeWake: make(chan struct{}, 1),
		recv: make(map[uint32][]byte), history: make(map[uint32]bool), pending: make(map[uint32]*udpSent),
		nextRead: syn.sequence + 1, highest: syn.sequence, initialRead: syn.sequence,
		nextWrite: isn + 1, coded: isn + 1, peerWindow: min(int(syn.window), udpWindow), congestion: 4,
		mtu: int(min(be.Uint16(syn.payload[2:]), udpMTU)), synSent: time.Now()}
	c.syn = append(udpHeader(syn.sequence, udpSYN|udpACK), make([]byte, 8)...)
	be.PutUint32(c.syn[8:], isn)
	be.PutUint16(c.syn[12:], min(be.Uint16(syn.payload), udpMTU))
	be.PutUint16(c.syn[14:], uint16(c.mtu))
	return c
}

func udpWake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (c *udpConn) failLocked(err error) {
	if c.err == nil {
		c.err = err
		close(c.done)
	}
}

func (c *udpConn) input(p []byte) {
	d, err := parseUDPPacket(p)
	if err != nil || len(p) > udpMTU || d.flags&udpLossy != 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	if d.flags&udpSYN != 0 {
		if d.sequence == c.initialRead {
			_ = c.send(c.syn)
		}
		return
	}
	if !c.established {
		if d.flags&udpACK == 0 || d.ack != c.nextWrite-1 {
			return
		}
		c.established = true
	}
	c.peerWindow = min(int(d.window), udpWindow)
	if d.flags&udpACK != 0 {
		total := uint32(0)
		for _, v := range d.vector {
			total += uint32(v&63) + 1
		}
		seq := d.ack - total + 1
		acked := false
		for _, v := range d.vector {
			for n := int(v&63) + 1; n > 0; n-- {
				if v>>6 == 0 {
					if _, ok := c.pending[seq]; ok {
						delete(c.pending, seq)
						acked = true
					}
				}
				seq++
			}
		}
		if acked {
			c.congestion = min(udpWindow, c.congestion+1)
		}
		udpWake(c.writeWake)
	}
	if d.flags&udpDATA == 0 || d.flags&udpFEC != 0 {
		return
	}
	distance := int32(d.sequence - c.nextRead)
	if distance >= udpWindow || distance < -udpWindow {
		return
	}
	if distance >= 0 && !c.history[d.sequence] {
		if c.read.Len()+len(c.recv)*udpMTU+len(d.payload) > udpWindow*udpMTU {
			return
		}
		c.recv[d.sequence] = append([]byte(nil), d.payload...)
		c.history[d.sequence] = true
		if int32(d.sequence-c.highest) > 0 {
			c.highest = d.sequence
		}
		for {
			data, ok := c.recv[c.nextRead]
			if !ok {
				break
			}
			c.read.Write(data)
			delete(c.recv, c.nextRead)
			c.nextRead++
		}
		for seq := range c.history {
			if int32(c.highest-seq) >= udpWindow {
				delete(c.history, seq)
			}
		}
		udpWake(c.readWake)
	}
	if err := c.send(c.ackLocked()); err != nil {
		c.failLocked(err)
	}
}

func (c *udpConn) ackLocked() []byte {
	vector := make([]byte, 0, udpWindow)
	count := min(uint32(udpWindow), c.highest-c.initialRead)
	for i := uint32(0); i < count; i++ {
		seq := c.highest - count + 1 + i
		state := byte(0xc0)
		if c.history[seq] || int32(seq-c.nextRead) < 0 {
			state = 0
		}
		if len(vector) > 0 && vector[len(vector)-1]&0xc0 == state && vector[len(vector)-1]&63 < 63 {
			vector[len(vector)-1]++
		} else {
			vector = append(vector, state)
		}
	}
	p := append(udpHeader(c.highest, udpACK), byte(len(vector)>>8), byte(len(vector)))
	p = append(p, vector...)
	for len(p)%4 != 0 {
		p = append(p, 0)
	}
	return p
}

func (c *udpConn) tick(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	if !c.established {
		if now.Sub(c.synSent) < 800*time.Millisecond {
			return
		}
		if c.synRetries >= 3 {
			c.failLocked(os.ErrDeadlineExceeded)
			return
		}
		c.synRetries++
		c.synSent = now
		if err := c.send(c.syn); err != nil {
			c.failLocked(err)
		}
		return
	}
	for _, packet := range c.pending {
		if now.Sub(packet.sent) < packet.timeout {
			continue
		}
		if packet.retries >= 5 {
			c.failLocked(os.ErrDeadlineExceeded)
			return
		}
		packet.retries++
		packet.sent = now
		packet.timeout *= 2
		c.congestion = max(2, c.congestion/2)
		be.PutUint32(packet.data[8:], c.coded)
		c.coded++
		if err := c.send(packet.data); err != nil {
			c.failLocked(err)
			return
		}
	}
}

func udpWait(wake, done <-chan struct{}, deadline time.Time) error {
	var timer *time.Timer
	var timeout <-chan time.Time
	if !deadline.IsZero() {
		timer = time.NewTimer(time.Until(deadline))
		timeout = timer.C
		defer timer.Stop()
	}
	select {
	case <-done:
		return net.ErrClosed
	case <-wake:
		return nil
	case <-timeout:
		return os.ErrDeadlineExceeded
	}
}

func (c *udpConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		c.mu.Lock()
		if c.err != nil {
			err := c.err
			c.mu.Unlock()
			return 0, err
		}
		deadline := c.rd
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			c.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		}
		if c.read.Len() > 0 {
			n, _ := c.read.Read(p)
			c.mu.Unlock()
			return n, nil
		}
		c.mu.Unlock()
		if err := udpWait(c.readWake, c.done, deadline); err != nil {
			return 0, err
		}
	}
}

func (c *udpConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	written := 0
	for len(p) > 0 {
		c.mu.Lock()
		if c.err != nil {
			err := c.err
			c.mu.Unlock()
			return written, err
		}
		deadline := c.wd
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			c.mu.Unlock()
			return written, os.ErrDeadlineExceeded
		}
		if !c.established || len(c.pending) >= min(c.peerWindow, c.congestion) {
			c.mu.Unlock()
			if err := udpWait(c.writeWake, c.done, deadline); err != nil {
				return written, err
			}
			continue
		}
		n := min(len(p), c.mtu-16)
		packet := append(udpHeader(c.highest, udpDATA), make([]byte, 8)...)
		be.PutUint32(packet[8:], c.coded)
		c.coded++
		be.PutUint32(packet[12:], c.nextWrite)
		packet = append(packet, p[:n]...)
		c.pending[c.nextWrite] = &udpSent{data: packet, sent: time.Now(), timeout: 800 * time.Millisecond}
		c.nextWrite++
		err := c.send(packet)
		if err != nil {
			c.failLocked(err)
		}
		c.mu.Unlock()
		if err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (c *udpConn) Close() error         { c.mu.Lock(); c.failLocked(net.ErrClosed); c.mu.Unlock(); return nil }
func (c *udpConn) LocalAddr() net.Addr  { return c.local }
func (c *udpConn) RemoteAddr() net.Addr { return c.remote }
func (c *udpConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.rd, c.wd = t, t
	c.mu.Unlock()
	udpWake(c.readWake)
	udpWake(c.writeWake)
	return nil
}
func (c *udpConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rd = t
	c.mu.Unlock()
	udpWake(c.readWake)
	return nil
}
func (c *udpConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.wd = t
	c.mu.Unlock()
	udpWake(c.writeWake)
	return nil
}

var _ net.Conn = (*udpConn)(nil)
var _ io.ReadWriter = (*udpConn)(nil)
