package gamestream

import (
	"anykvm/internal/netstats"
	"anykvm/internal/videoclock"
	"context"
	"net"
	"time"
)

// Retain the local adapter for existing senders; timing policy is shared with RDP.
type sourceFramePacer struct {
	fps   int
	clock videoclock.Pacer
}

func (p *sourceFramePacer) reservePlayback(pts int64, captured, now time.Time) time.Time {
	p.clock.FPS = p.fps
	return p.clock.ReservePlayback(pts, captured, now)
}
func (p *sourceFramePacer) reserve(captured, now time.Time) time.Time {
	p.clock.FPS = p.fps
	return p.clock.Reserve(captured, now)
}

// Match Sunshine's separation of encoder bitrate and network burst pacing.
// Automatic pacing uses twice the negotiated video bitrate. One sender owns this
// state across frames and encoder restarts; it must not be shared concurrently.
type videoPacer struct {
	mbps        int
	bitrateKbps int
	next        time.Time
}

func (p *videoPacer) bytesPerSecond() int64 {
	if p.mbps > 0 {
		return int64(p.mbps) * 1000000 / 8
	}
	bitrate := p.bitrateKbps
	if bitrate <= 0 {
		bitrate = 10000 // Same default as ANNOUNCE; live sessions supply their negotiated value.
	}
	return int64(bitrate) * 2 * 1000 / 8
}

func (p *videoPacer) duration(bytes int) time.Duration {
	return time.Duration(int64(bytes) * int64(time.Second) / p.bytesPerSecond())
}

func (p *videoPacer) reserve(now time.Time, bytes int) time.Time {
	start := now
	if p.next.After(start) {
		start = p.next
	}
	p.next = start.Add(p.duration(bytes))
	return start
}

func waitVideoPacing(ctx context.Context, due time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay := time.Until(due); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (p *videoPacer) send(ctx context.Context, conn *net.UDPConn, peer *net.UDPAddr, packets [][]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	total := 0
	for _, packet := range packets {
		total += len(packet) // Includes FEC shards and encryption/header bytes.
	}
	if total == 0 {
		return nil
	}
	start := p.reserve(time.Now(), total)
	sent := 0
	groupLimit := int(p.bytesPerSecond() / 1000)
	for i := 0; i < len(packets); {
		if err := waitVideoPacing(ctx, start.Add(p.duration(sent))); err != nil {
			return err
		}
		groupBytes := 0
		for i < len(packets) {
			packet := packets[i]
			// Allow one oversized datagram, but never add another past the 1 ms budget.
			if groupBytes > 0 && groupBytes+len(packet) > groupLimit {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := conn.WriteToUDP(packet, peer)
			netstats.Add(n)
			if err != nil {
				return err
			}
			sent += len(packet)
			groupBytes += len(packet)
			i++
		}
	}
	return nil
}
