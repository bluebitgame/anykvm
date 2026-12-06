package gamestream

import (
	"context"
	"net"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/netstats"
	"anykvm/internal/videoclock"
)

// Frame scheduling is separate from source timestamps and packet burst pacing.
// The production path uses real time; tests can drive frame deadlines explicitly.
type videoFrameSchedule interface {
	Now() time.Time
	Wait(context.Context, time.Time) error
}

type wallVideoFrameSchedule struct{}

func (wallVideoFrameSchedule) Now() time.Time { return time.Now() }
func (wallVideoFrameSchedule) Wait(ctx context.Context, due time.Time) error {
	return waitVideoPacing(ctx, due)
}

// Retain the local adapter for existing senders; timing policy is shared with RDP.
type sourceFramePacer struct {
	fps   int
	clock videoclock.Pacer
}

func (p *sourceFramePacer) reserveFrame(frame bridge.Frame, now time.Time) time.Time {
	if frame.CaptureScalesOutput || frame.VirtualDesktop {
		// Native desktop encoding is live and backpressured. Cap catch-up
		// without anchoring later sends to an old startup picture. Source
		// QPC still determines RTP timestamps independently of this wait.
		return p.reserve(time.Time{}, now)
	}
	return p.reservePlayback(frame.PresentationPTS, frame.CapturedAt, now)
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
	mbps         int
	bitrateKbps  int
	uncontrolled bool // Preserve a passive source; explicit mbps still applies.
	next         time.Time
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
	if p.uncontrolled && p.mbps == 0 {
		return 0
	}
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

func (p *videoPacer) send(ctx context.Context, conn mediaSocket, peer *net.UDPAddr, packets [][]byte) error {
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
