package rdp

import (
	"anykvm/internal/logging"
	"anykvm/internal/netstats"
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"io"
	"net"
	"sync"
	"time"
)

const reliableUDPFlags uint32 = 0x201 // UDPFECR and SOFTSYNC_TCP_TO_UDP.

var udpTunnelWrites = sync.Pool{New: func() any { return new([vcChunk + 4]byte) }}

type udpOffer struct {
	client                       *client
	id                           uint32
	cookie                       [16]byte
	expires                      time.Time
	conn                         *udpConn
	tls                          *tls.Conn
	accepted, switched, response bool
	readReady                    chan struct{}
}

type udpListener struct {
	s      *Server
	conn   *net.UDPConn
	mu     sync.Mutex
	closed bool
	wake   chan struct{}
	peers  map[string]*udpConn
	offers map[uint32]*udpOffer
}

func (s *Server) startUDP(addr net.Addr) (*udpListener, error) {
	uaddr, err := net.ResolveUDPAddr("udp", addr.String())
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", uaddr)
	if err != nil {
		return nil, err
	}
	u := &udpListener{s: s, conn: conn, peers: make(map[string]*udpConn), offers: make(map[uint32]*udpOffer), wake: make(chan struct{}, 1)}
	s.wg.Add(2)
	go u.readLoop()
	go u.timerLoop()
	return u, nil
}

func (u *udpListener) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closed = true
	u.wakeTimer()
	u.conn.Close()
	for _, c := range u.peers {
		c.Close()
	}
}

// Call after changing listener state. A buffered token covers registration
// between the idle check and select without starting a polling goroutine.
func (u *udpListener) wakeTimer() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (u *udpListener) timerLoop() {
	defer u.s.wg.Done()
	var ticker *time.Ticker
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	for {
		u.mu.Lock()
		if u.closed {
			u.mu.Unlock()
			return
		}
		active := len(u.peers) != 0 || len(u.offers) != 0
		u.mu.Unlock()
		if active && ticker == nil {
			ticker = time.NewTicker(50 * time.Millisecond)
		}
		if !active && ticker != nil {
			ticker.Stop()
			ticker = nil
		}
		var ticks <-chan time.Time
		if ticker != nil {
			ticks = ticker.C
		}
		select {
		case <-u.wake:
			continue
		case now := <-ticks:
			u.mu.Lock()
			if u.closed {
				u.mu.Unlock()
				return
			}
			for _, c := range u.peers {
				c.tick(now)
			}
			for id, offer := range u.offers {
				select {
				case <-offer.client.done:
					delete(u.offers, id)
				default:
					if now.After(offer.expires) {
						delete(u.offers, id)
					}
				}
			}
			u.mu.Unlock()
		}
	}
}

func remoteIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP
	case *net.UDPAddr:
		return a.IP
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return nil
	}
	return net.ParseIP(host)
}

func (u *udpListener) readLoop() {
	defer u.s.wg.Done()
	var buffer [65536]byte
	for {
		n, addr, err := u.conn.ReadFromUDP(buffer[:])
		if err != nil {
			return
		}
		p := buffer[:n]
		u.s.mu.Lock()
		if !u.s.allowedSubnets.Allows(addr.String()) {
			u.s.mu.Unlock()
			continue
		}
		u.mu.Lock()
		peer := u.peers[addr.String()]
		if peer == nil && !u.closed && len(u.peers) < 16 {
			d, err := parseUDPPacket(p)
			allowed := false
			if err == nil && d.flags&udpSYN != 0 && d.flags&udpACK == 0 && n <= udpMTU {
				for _, offer := range u.offers {
					if time.Now().Before(offer.expires) && remoteIP(offer.client.conn.RemoteAddr()).Equal(addr.IP) {
						select {
						case <-offer.client.done:
						default:
							allowed = true
						}
					}
				}
			}
			if allowed {
				peer = newUDPConn(u.conn.LocalAddr(), addr, d, func(p []byte) error { n, err := u.conn.WriteToUDP(p, addr); netstats.Add(n); return err })
				u.peers[addr.String()] = peer
				u.wakeTimer()
				u.s.wg.Add(1)
				go u.serve(peer)
			}
		}
		u.mu.Unlock()
		u.s.mu.Unlock()
		if peer != nil {
			peer.input(p)
		}
	}
}

func readTunnel(r io.Reader) (byte, []byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	if h[3] < 4 {
		return 0, nil, errProtocol
	}
	// Unknown extension subheaders are length-delimited and can be skipped.
	if _, err := io.CopyN(io.Discard, r, int64(h[3]-4)); err != nil {
		return 0, nil, err
	}
	p := make([]byte, int(le.Uint16(h[1:])))
	_, err := io.ReadFull(r, p)
	return h[0] & 15, p, err
}

func writeTunnel(w io.Writer, action byte, p []byte) error {
	if len(p) > 65535 {
		return errProtocol
	}
	var packet []byte
	if len(p) <= vcChunk {
		storage := udpTunnelWrites.Get().(*[vcChunk + 4]byte)
		defer udpTunnelWrites.Put(storage)
		packet = storage[:4+len(p)]
	} else {
		packet = make([]byte, 4+len(p))
	}
	packet[0], packet[3] = action, 4
	le.PutUint16(packet[1:], uint16(len(p)))
	copy(packet[4:], p)
	// One TLS write avoids a separate record/datagram for the four-byte header.
	for len(packet) > 0 {
		n, err := w.Write(packet)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		packet = packet[n:]
	}
	return nil
}

func (u *udpListener) serve(raw *udpConn) {
	defer u.s.wg.Done()
	defer func() { raw.Close(); u.mu.Lock(); delete(u.peers, raw.RemoteAddr().String()); u.mu.Unlock() }()
	raw.SetDeadline(time.Now().Add(10 * time.Second))
	var selected *tls.Certificate
	secure := tls.Server(raw, nlaTLSConfig(u.s.cfg.TLSConfig, &selected))
	if err := secure.Handshake(); err != nil {
		return
	}
	action, p, err := readTunnel(secure)
	if err != nil || action != 0 || len(p) != 24 {
		return
	}
	u.mu.Lock()
	offer := u.offers[le.Uint32(p)]
	if offer == nil || time.Now().After(offer.expires) ||
		!remoteIP(offer.client.conn.RemoteAddr()).Equal(remoteIP(raw.RemoteAddr())) ||
		subtle.ConstantTimeCompare(offer.cookie[:], p[8:]) != 1 {
		u.mu.Unlock()
		return
	}
	delete(u.offers, offer.id) // Cookies are single-use.
	u.mu.Unlock()
	c := offer.client
	if c.tlsCertificate != nil && (selected == nil || len(selected.Certificate) == 0 ||
		!bytes.Equal(c.tlsCertificate.Certificate[0], selected.Certificate[0])) {
		return // Both transports must terminate at the certificate accepted on TCP.
	}
	c.udpMu.Lock()
	select {
	case <-c.done:
		c.udpMu.Unlock()
		return
	default:
	}
	if c.udp != offer || offer.conn != nil {
		c.udpMu.Unlock()
		return
	}
	offer.conn, offer.tls = raw, secure
	c.udpMu.Unlock()
	if err := writeTunnel(secure, 1, u32(0)); err != nil {
		return
	}
	defer func() {
		c.udpMu.Lock()
		switched := offer.switched
		c.udpMu.Unlock()
		// After Soft-Sync, replaying opaque fragments on TCP would corrupt the
		// channel. End the session so a reconnect can select a working path.
		if switched {
			logging.Infof("rdp: %s: switched UDP tunnel ended; closing connection", c.conn.RemoteAddr())
			c.conn.Close()
		}
	}()
	raw.SetDeadline(time.Time{})
	readyTimer := time.NewTimer(15 * time.Second)
	defer readyTimer.Stop()
	select {
	case <-offer.readReady:
	case <-c.done:
		return
	case <-raw.done:
		return
	case <-readyTimer.C:
		return
	}
	for {
		action, p, err := readTunnel(secure)
		if err != nil {
			return
		}
		if action != 2 || len(p) > vcChunk {
			return
		}
		if len(p) == 0 {
			continue
		}
		// Only graphics moved to this tunnel; display control stays on TCP.
		ch, _, err := dvcInteger(p[1:], p[0]&3)
		if err != nil || ch != gfxChannel || (p[0]>>4 != 2 && p[0]>>4 != 3 && p[0]>>4 != 6 && p[0]>>4 != 7) {
			return
		}
		c.dvcReadMu.Lock()
		err = c.handleDVC(p)
		c.dvcReadMu.Unlock()
		if err != nil {
			return
		}
	}
}

func (c *client) initiateUDP() error {
	if c.data.multitransport != reliableUDPFlags || c.s.udp == nil {
		return nil
	}
	offer := &udpOffer{client: c, expires: time.Now().Add(15 * time.Second), readReady: make(chan struct{})}
	if _, err := rand.Read(offer.cookie[:]); err != nil {
		return err
	}
	u := c.s.udp
	u.mu.Lock()
	for {
		var id [4]byte
		if _, err := rand.Read(id[:]); err != nil {
			u.mu.Unlock()
			return err
		}
		offer.id = le.Uint32(id[:])
		if _, exists := u.offers[offer.id]; !exists {
			break
		}
	}
	c.udpMu.Lock()
	c.udp = offer
	c.udpMu.Unlock()
	u.offers[offer.id] = offer
	u.wakeTimer()
	u.mu.Unlock()
	return c.sendMCS(c.data.message, join(u16(2), u16(0), u32(offer.id), u16(1), u16(0), offer.cookie[:]))
}

// Called by the main protocol reader. Switching waits until the graphics
// channel exists and the client has confirmed successful tunnel creation.
func (c *client) handleTransportResponse(p []byte) error {
	if len(p) != 12 || le.Uint16(p) != 4 {
		return errProtocol
	}
	c.udpMu.Lock()
	offer := c.udp
	if offer == nil || le.Uint32(p[4:]) != offer.id || offer.response {
		c.udpMu.Unlock()
		return errProtocol
	}
	offer.response = true
	if le.Uint32(p[8:]) != 0 {
		c.udpMu.Unlock()
		logging.Infof("rdp: UDP unavailable; retaining TCP graphics")
		return nil
	}
	if offer.tls == nil {
		c.udpMu.Unlock()
		return errProtocol
	}
	offer.accepted = true
	c.udpMu.Unlock()
	return c.trySwitchUDP()
}

func (c *client) trySwitchUDP() error {
	if !c.gfxOpen || !c.ready {
		return nil
	}
	c.graphicsSendMu.Lock()
	defer c.graphicsSendMu.Unlock()
	c.udpMu.Lock()
	defer c.udpMu.Unlock()
	offer := c.udp
	if offer == nil || !offer.accepted || offer.switched {
		return nil
	}
	select {
	case <-offer.conn.done:
		return nil
	default:
	}
	// MS-RDPEDYC 2.2.5.1: Length excludes the command and pad bytes.
	p := join([]byte{0x80, 0}, u32(18), u16(3), u16(1), u32(1), u16(1), u32(gfxChannel))
	if err := c.sendStaticVC(c.data.dvc, p); err != nil {
		return err
	}
	offer.switched = true
	logging.Infof("rdp: graphics transport switched to TLS over reliable UDP")
	return nil
}

func (c *client) handleSoftSyncResponse(p []byte) error {
	if len(p) != 10 || p[0] != 0x90 || p[1] != 0 || le.Uint32(p[2:]) != 1 || le.Uint32(p[6:]) != 1 {
		return errProtocol
	}
	c.udpMu.Lock()
	defer c.udpMu.Unlock()
	if c.udp == nil || !c.udp.switched {
		return errProtocol
	}
	select {
	case <-c.udp.readReady:
		return errProtocol
	default:
		close(c.udp.readReady)
	}
	return nil
}

// Caller holds graphicsSendMu for the entire DVC message, including fragments.
func (c *client) graphicsUDP() *tls.Conn {
	c.udpMu.Lock()
	defer c.udpMu.Unlock()
	if c.udp != nil && c.udp.switched {
		return c.udp.tls
	}
	return nil
}

func (c *client) closeUDP() {
	c.udpMu.Lock()
	defer c.udpMu.Unlock()
	if c.udp != nil && c.udp.conn != nil {
		c.udp.conn.Close()
	}
}

func (c *client) sendGraphicsUDP(parts [][]byte, ready func(), conn *tls.Conn) error {
	started := time.Now()
	stats := graphicsTransportStats{messages: 1}
	defer func() {
		stats.pack = max(0, time.Since(started)-stats.write)
		c.graphicsTransportMu.Lock()
		s := &c.graphicsTransport
		s.messages += stats.messages
		s.fragments += stats.fragments
		s.writes += stats.writes
		s.bytes += stats.bytes
		s.pack += stats.pack
		s.write += stats.write
		s.packMax = max(s.packMax, stats.pack)
		s.writeMax = max(s.writeMax, stats.writeMax)
		c.graphicsTransportMu.Unlock()
	}()
	segments, remaining := graphicsSegmentReaderParts(parts)
	var buf [vcChunk]byte
	first := remaining > vcChunk-2
	for remaining > 0 {
		header := 2
		buf[0], buf[1] = 0x30, gfxChannel
		if first {
			header = 6
			buf[0] = 0x28
			le.PutUint32(buf[2:], uint32(remaining))
			first = false
		}
		n := min(remaining, len(buf)-header)
		if _, err := io.ReadFull(segments, buf[header:header+n]); err != nil {
			return err
		}
		if remaining == n && ready != nil {
			ready()
		}
		writing := time.Now()
		err := writeTunnel(conn, 2, buf[:header+n])
		elapsed := time.Since(writing)
		stats.write += elapsed
		stats.writeMax = max(stats.writeMax, elapsed)
		stats.writes++
		stats.fragments++
		stats.bytes += uint64(4 + header + n)
		if err != nil {
			return err
		}
		remaining -= n
	}
	return nil
}
