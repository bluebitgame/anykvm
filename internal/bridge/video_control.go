package bridge

import (
	"anykvm/internal/capture"
	"fmt"
)

func (b *Bridge) GameStreamSourceRateUncontrolled() bool {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	if source, ok := b.activeDevice().(interface{ EncodedVideoRateUncontrolled() bool }); ok {
		return source.EncodedVideoRateUncontrolled()
	}
	return false
}

// ApplyRDPVideoEncoding changes only the controlling session. Native capture
// settings are applied before reopening, outside the RDP protocol reader.
func (b *Bridge) ApplyRDPVideoEncoding(request capture.VideoEncodingPolicy) (capture.VideoEncodingPolicy, error) {
	reset := request == (capture.VideoEncodingPolicy{})
	if !reset {
		if err := request.Validate(); err != nil {
			return capture.VideoEncodingPolicy{}, err
		}
	}
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	b.sessionMu.Lock()
	active := b.activeProto == "rdp"
	b.sessionMu.Unlock()
	if !active {
		return capture.VideoEncodingPolicy{}, fmt.Errorf("RDP no longer controls capture")
	}
	if _, ok := b.activeDevice().(capture.VideoBitrateConfigurer); !ok {
		return capture.VideoEncodingPolicy{}, capture.ErrVideoEncodingUnsupported
	}
	// Remote senders and capture cards can ignore local encoder preferences.
	// Advertise success only for a desktop encoder whose open parameters we own.
	if _, ok := b.activeDevice().(capture.DesktopConfigurer); !ok {
		return capture.VideoEncodingPolicy{}, capture.ErrVideoEncodingUnsupported
	}
	effective := request
	if m := b.activeMachine(); m != nil && m.FPS > 0 {
		effective.FPS = min(effective.FPS, m.FPS)
	}
	if b.rdpBitrate > 0 {
		effective.Bitrate = min(effective.Bitrate, b.rdpBitrate)
	}
	previous := b.rdpVideo
	if reset && previous == nil || !reset && previous != nil && *previous == effective {
		return effective, nil
	}
	b.stopCaptureLocked()
	if reset {
		b.rdpVideo = nil
	} else {
		b.rdpVideo = &effective
	}
	if err := b.tryStartCaptureLocked(false); err != nil {
		b.stopCaptureLocked()
		b.rdpVideo = previous
		if restore := b.tryStartCaptureLocked(false); restore != nil {
			return capture.VideoEncodingPolicy{}, fmt.Errorf("apply video encoding: %v; restore: %w", err, restore)
		}
		return capture.VideoEncodingPolicy{}, err
	}
	return effective, nil
}
