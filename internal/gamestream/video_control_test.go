//go:build cgo

package gamestream

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func TestVideoEncodingUncontrolledSourcePreservesPictureRate(t *testing.T) {
	x, peer, cancel, _ := passiveVideoSession(t)
	x.options.FPS, x.options.Bitrate = 1, 100
	x.server.cfg.SourceRateUncontrolled = func() bool { return true }
	epoch := time.Now().Add(-time.Second)
	frame := func(n int) bridge.Frame {
		nal := byte(0x41)
		if n == 0 {
			nal = 0x65
		}
		return bridge.Frame{Format: capture.FormatH264, Width: 1920, Height: 1080, CapturedAt: epoch.Add(time.Duration(n) * time.Second / 60), Data: []byte{0, 0, 0, 1, nal, 0xab, byte(n)}}
	}
	done := make(chan error, 1)
	go func() { _, err := x.streamEncodedVideo(frame(0), &videoPacketizer{}, epoch); done <- err }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	seen := uint32(0)
	started := time.Now()
	peer.SetReadDeadline(started.Add(750 * time.Millisecond))
	buf := make([]byte, 2048)
	for seen < 3 {
		n, _, err := peer.ReadFromUDP(buf)
		if err != nil {
			t.Fatal("source rate inherited the client's 1 FPS preference", err)
		}
		if n < 40 {
			continue
		}
		index := binary.LittleEndian.Uint32(buf[20:])
		if index <= seen {
			continue
		}
		if index != seen+1 {
			t.Fatal("reference picture dropped", index, seen)
		}
		seen = index
		if seen < 3 {
			x.server.PushFrame(frame(int(seen)))
		}
	}
}
