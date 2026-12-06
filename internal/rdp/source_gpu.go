package rdp

import (
	"fmt"
	"os"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/logging"
)

type sourceFXTileDecoder func([]byte, int, int, gpuconv.RemoteFXTiles) error

// Graphics commands and cursor-only snapshots share gpuMu. The GPU compositor
// lends bounded immutable output textures; it never reads desktop pixels back.
func (s *sourceSession) enableSourceGPU() error {
	if s.gpu != nil || !s.gpuDesired || s.gpuTried {
		return nil
	}
	s.gpuTried = true
	decode, err := nativeSourceFXTileDecoder(os.Getenv("ANYKVM_RDP_REMOTEFX_DECODER"))
	if err != nil {
		logging.Infof("rdp: source stream=%d RemoteFX tile backend unavailable; retaining CPU path: %v", s.streamID, err)
		return nil
	}
	gpu, err := gpuconv.NewRemoteFXComposer()
	if err != nil {
		logging.Infof("rdp: source stream=%d RemoteFX GPU composition unavailable; retaining CPU path: %v", s.streamID, err)
		return nil
	}
	complete := false
	defer func() {
		if !complete {
			gpu.Close()
		}
	}()
	for id, sf := range s.surfaces {
		if err := gpu.Surface(uint32(id), sf.w, sf.h); err != nil {
			return err
		}
		if len(sf.pixels) != 0 {
			if err := gpu.Pixels(uint32(id), 0, 0, sf.w, sf.h, sf.pixels); err != nil {
				return err
			}
		}
	}
	for slot, entry := range s.graphicsCache {
		id := uint32(slot) + 0x10000
		if err := gpu.Surface(id, entry.width, entry.height); err != nil {
			return err
		}
		if err := gpu.Pixels(id, 0, 0, entry.width, entry.height, entry.pixels); err != nil {
			return err
		}
	}
	for _, sf := range s.surfaces {
		sf.pixels = nil
	}
	for slot, entry := range s.graphicsCache {
		entry.pixels = nil
		s.graphicsCache[slot] = entry
	}
	if s.inFrame {
		if err := gpu.BeginFrame(); err != nil {
			return err
		}
	}
	s.gpu, s.gpuDecode = gpu, decode
	complete = true
	logging.Infof("rdp: source stream=%d graphics GPU composition enabled: CPU decode -> native planes/pixels -> GPU desktop/cursor -> shared BGRA encoder input; desktop_readback=false", s.streamID)
	return nil
}

func (s *sourceSession) sourceGPUFrame() (*capture.Frame, error) {
	if s.gpu == nil || !s.mappedOK || s.surfaces[s.mapped] == nil {
		return nil, nil
	}
	var cursor gpuconv.CursorOverlay
	if c := s.cursor; c != nil && !s.sourceExtensionClient(&s.cursorExtension).CursorApplied() {
		c.mu.Lock()
		if c.shape != nil && c.position {
			shape := c.shape
			cursor = gpuconv.CursorOverlay{Image: shape.Image, ANDMask: shape.ANDMask, Width: shape.Width, Height: shape.Height, HotX: shape.HotX, HotY: shape.HotY, X: c.x, Y: c.y, Premultiplied: shape.Premultiplied}
		}
		c.mu.Unlock()
	}
	surface, owner, err := s.gpu.Snapshot(s.done, uint32(s.mapped), s.width, s.height, s.originX, s.originY, cursor)
	if err != nil {
		return nil, fmt.Errorf("RemoteFX GPU snapshot: %w", err)
	}
	s.gpuSequence++
	surface.CaptureStream, surface.CaptureSequence = s.streamID, s.gpuSequence
	return &capture.Frame{Format: capture.FormatSurface, Surface: surface, Buffer: owner, Width: s.width, Height: s.height, SourceWidth: s.width, SourceHeight: s.height, CapturedAt: time.Now()}, nil
}

func (s *sourceSession) sourceCursorFrame() (*capture.Frame, error) {
	s.gpuMu.Lock()
	defer s.gpuMu.Unlock()
	if s.inFrame {
		return nil, nil
	}
	if s.gpu != nil && s.gpuPresented {
		return s.sourceGPUFrame()
	}
	return s.composeCursorFrame(nil), nil
}

func (s *sourceSession) closeSourceGPU() {
	s.gpuMu.Lock()
	defer s.gpuMu.Unlock()
	if s.gpu != nil {
		s.gpu.Close()
		s.gpu = nil
	}
}
