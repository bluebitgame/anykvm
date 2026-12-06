package rdp

import (
	"crypto/rand"
	"fmt"
	"net"
	"time"

	"anykvm/internal/logging"
)

// MS-RDPBCGR 2.2.14. The MCS message channel shares the session's TLS stream;
// these PDUs have a Basic Security Header even with Enhanced RDP Security.
const (
	networkRequestFlag   = 0x1000
	networkResponseFlag  = 0x2000
	networkTimeout       = 3 * time.Second
	networkInterval      = 5 * time.Second
	networkWindow        = 500 * time.Millisecond
	networkConnectWindow = time.Second
	networkPayloadSize   = 8192
	networkPayloadCount  = 16 // Up to 128 KiB at connection time; no padding during a session.
)

type networkResponse struct {
	sequence, kind                 uint16
	elapsed, bytes, bandwidth, rtt uint32
	received                       time.Time
}

func parseNetworkResponse(p []byte, now time.Time) (networkResponse, error) {
	var r networkResponse
	if len(p) < 10 || le.Uint16(p) != networkResponseFlag || p[5] != 1 {
		return r, fmt.Errorf("%w: network response header", errProtocol)
	}
	p = p[4:] // flagsHi is reserved and ignored.
	r.sequence, r.kind, r.received = le.Uint16(p[2:]), le.Uint16(p[4:]), now
	want := 14
	if r.kind == 0 {
		want = 6
	}
	if len(p) != want || int(p[0]) != want {
		return r, fmt.Errorf("%w: network response length", errProtocol)
	}
	switch r.kind {
	case 0: // RTT response
	case 3, 0xb: // connect-time / continuous bandwidth results
		r.elapsed, r.bytes = le.Uint32(p[6:]), le.Uint32(p[10:])
	case 0x18: // auto-reconnect may supply previously measured characteristics.
		r.bandwidth, r.rtt = le.Uint32(p[6:]), le.Uint32(p[10:])
	default:
		return r, fmt.Errorf("%w: network response type %#x", errProtocol, r.kind)
	}
	return r, nil
}

func (c *client) handleNetworkResponse(p []byte) error {
	r, err := parseNetworkResponse(p, time.Now())
	if err != nil {
		return err
	}
	// A broken or overactive client must not stall keyboard/graphics processing.
	select {
	case c.networkResponses <- r:
	default:
	}
	return nil
}

func (c *client) finishNetworkActivation() error {
	license := join([]byte{0x80, 0, 0, 0, 0xff, 3, 16, 0}, u32(7), u32(2), u16(4), u16(0))
	if err := c.sendMCS(ioChannel, license); err != nil {
		return err
	}
	if err := c.initiateUDP(); err != nil {
		return err
	}
	c.coreSize.Store(uint64(c.data.width)<<32 | uint64(uint32(c.data.height)))
	return c.sendMCS(ioChannel, demandActiveNamedInput(c.data.width, c.data.height, !c.s.cfg.DisableRelativeMouse && c.data.protocolVersion >= relativeMouseVersion, c.s.cfg.Name, c.s.cfg.OnSessionStartResult != nil && c.s.cfg.GraphicsPassthrough != nil && c.s.cfg.GraphicsPassthrough()))
}

func (c *client) startNetworkDetection(joined bool) error {
	if !joined {
		c.data.multitransport = 0
	}
	if !c.data.netAutoDetect || c.data.message == 0 || !joined {
		return c.finishNetworkActivation()
	}
	c.networkResponses = make(chan networkResponse, 8)
	c.networkReady = make(chan struct{})
	c.s.wg.Add(1)
	go func() {
		defer c.s.wg.Done()
		d := networkDetector{c: c}
		if err := d.run(); err != nil {
			select {
			case <-c.done:
			default:
				logging.Infof("rdp: %s: network detection ended: %v", c.conn.RemoteAddr(), err)
			}
			// Wake the reader. Its normal shutdown path owns session cleanup.
			c.conn.Close()
		}
	}()
	return nil
}

// Only the network worker owns detector state. The protocol reader timestamps
// replies and forwards them through networkResponses without sharing this state.
type networkDetector struct {
	c                              *client
	sequence                       uint16
	baseRTT, averageRTT, bandwidth uint32
	haveRTT, haveBandwidth         bool
	synced                         bool
	statsLogged                    time.Time
	lastRTT, variationRTT          uint32
}

func (d *networkDetector) nextSequence() uint16 {
	d.sequence++
	return d.sequence
}

func (d *networkDetector) send(sequence, kind uint16, body []byte) error {
	_, err := d.sendTimed(sequence, kind, body)
	return err
}

func (d *networkDetector) sendTimed(sequence, kind uint16, body []byte) (time.Time, error) {
	headerLength := 6 + len(body)
	if kind == 2 || kind == 0x2b {
		headerLength = 8 // excludes the random payload, includes payloadLength.
	}
	p := join(u16(networkRequestFlag), u16(0), []byte{byte(headerLength), 0}, u16(int(sequence)), u16(int(kind)), body)
	packet, err := mcsPacket(d.c.data.message, p)
	if err != nil {
		return time.Time{}, err
	}
	d.c.writeMu.Lock()
	defer d.c.writeMu.Unlock()
	// Exclude time waiting for earlier graphics/audio writes from the RTT.
	sent := time.Now()
	return sent, d.c.writeLocked(packet)
}

func (d *networkDetector) sync(r networkResponse) {
	d.baseRTT, d.averageRTT, d.bandwidth = r.rtt, r.rtt, r.bandwidth
	d.haveRTT, d.haveBandwidth, d.synced = true, r.bandwidth > 0, true
}

func (d *networkDetector) wait(sequence, kind uint16) (networkResponse, bool, error) {
	timer := time.NewTimer(networkTimeout)
	defer timer.Stop()
	for {
		select {
		case <-d.c.done:
			return networkResponse{}, false, net.ErrClosed
		case <-timer.C:
			// Detection is optional. Missing replies never block activation or input.
			return networkResponse{}, false, nil
		case r := <-d.c.networkResponses:
			if r.sequence != sequence {
				continue // stale, duplicated or unsolicited reply
			}
			if r.kind == 0x18 {
				d.sync(r)
				return r, false, nil
			}
			if r.kind == kind {
				return r, true, nil
			}
		}
	}
}

func (d *networkDetector) measureRTT(connect bool) error {
	sequence, kind := d.nextSequence(), uint16(1)
	if connect {
		kind = 0x1001
	}
	sent, err := d.sendTimed(sequence, kind, nil)
	if err != nil {
		return err
	}
	r, ok, err := d.wait(sequence, 0)
	if err != nil || !ok {
		return err
	}
	// Keep sub-millisecond LAN samples positive at the protocol's millisecond
	// resolution, rather than publishing an apparently unavailable zero.
	sample := uint32(max(1, min(int64(^uint32(0)), r.received.Sub(sent).Milliseconds())))
	if !d.haveRTT {
		d.baseRTT, d.averageRTT = sample, sample
	} else {
		delta := int64(sample) - int64(d.averageRTT)
		if delta < 0 {
			delta = -delta
		}
		d.variationRTT = uint32((3*uint64(d.variationRTT) + uint64(delta)) / 4)
		d.baseRTT = min(d.baseRTT, sample)
		d.averageRTT = uint32((uint64(d.averageRTT)*7 + uint64(sample)) / 8)
	}
	d.lastRTT = sample
	d.haveRTT = true
	return nil
}

func (d *networkDetector) measureBandwidth(connect bool) error {
	sequence, start, stop, response := d.nextSequence(), uint16(0x14), uint16(0x429), uint16(0xb)
	if connect {
		start, stop, response = 0x1014, 0x2b, 3
	}
	var body []byte
	if connect {
		payload := make([]byte, networkPayloadSize)
		if _, err := rand.Read(payload); err != nil {
			return err
		}
		body = join(u16(len(payload)), payload)
	}
	if err := d.send(sequence, start, nil); err != nil {
		return err
	}
	if connect {
		started := time.Now()
		for i := 0; i < networkPayloadCount-1; i++ {
			if i > 0 && time.Since(started) >= networkConnectWindow {
				break // slow links must not send the entire byte budget before activation.
			}
			select {
			case <-d.c.done:
				return net.ErrClosed
			case r := <-d.c.networkResponses:
				if r.sequence == sequence && r.kind == 0x18 {
					d.sync(r)
					return nil
				}
			default:
			}
			if err := d.send(sequence, 2, body); err != nil {
				return err
			}
		}
	} else {
		// Live bandwidth uses real RDP traffic, without synthetic payloads.
		timer := time.NewTimer(networkWindow)
		defer timer.Stop()
		select {
		case <-d.c.done:
			return net.ErrClosed
		case <-timer.C:
		}
	}
	if err := d.send(sequence, stop, body); err != nil {
		return err
	}
	r, ok, err := d.wait(sequence, response)
	if err != nil || !ok {
		return err
	}
	if r.bytes == 0 || (!connect && r.bytes < 4096) {
		return nil // idle windows cannot estimate link capacity; retain the last sample.
	}
	// The client timer has millisecond resolution. A sub-ms transfer is a
	// conservative estimate using one timer tick, rather than division by zero.
	d.bandwidth = uint32(min(uint64(^uint32(0)), uint64(r.bytes)*8/uint64(max(1, r.elapsed))))
	d.haveBandwidth = d.bandwidth > 0
	return nil
}

func (d *networkDetector) publish() error {
	if !d.haveRTT {
		return nil
	}
	// Network PDUs bypass graphics decoding. Only this independent delay spread
	// can justify extra graphics flight without treating decoder backlog as jitter.
	d.c.ackMu.Lock()
	d.c.graphicsFlow.observeNetworkRTT(d.baseRTT, d.averageRTT, d.lastRTT, d.variationRTT, time.Now())
	d.c.ackMu.Unlock()
	kind := uint16(0x840)
	body := u32(d.baseRTT)
	if d.haveBandwidth {
		kind = 0x8c0
		body = append(body, u32(d.bandwidth)...)
	}
	body = append(body, u32(d.averageRTT)...)
	if now := time.Now(); d.statsLogged.IsZero() || now.Sub(d.statsLogged) >= logging.StatsInterval {
		logging.Debugf("rdp: network rtt_ms=%d base_rtt_ms=%d bandwidth_kbps=%d", d.averageRTT, d.baseRTT, d.bandwidth)
		d.statsLogged = now
	}
	return d.send(d.nextSequence(), kind, body)
}

func (d *networkDetector) run() error {
	if err := d.measureRTT(true); err != nil {
		return err
	}
	if !d.synced {
		if err := d.measureBandwidth(true); err != nil {
			return err
		}
	}
	if err := d.publish(); err != nil {
		return err
	}
	if err := d.c.finishNetworkActivation(); err != nil {
		return err
	}
	select {
	case <-d.c.done:
		return nil
	case <-d.c.networkReady:
	}
	ticker := time.NewTicker(networkInterval)
	defer ticker.Stop()
	for i := 0; ; i++ {
		select {
		case <-d.c.done:
			return nil
		case <-ticker.C:
		}
		if err := d.measureRTT(false); err != nil {
			return err
		}
		if i%6 == 0 {
			if err := d.measureBandwidth(false); err != nil {
				return err
			}
		}
		if err := d.publish(); err != nil {
			return err
		}
	}
}
