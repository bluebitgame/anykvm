package bridge

import (
	"testing"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
)

func TestRDPCommandFrameRetainOwnership(t *testing.T) {
	p := []byte{1, 2, 3}
	legacy := Frame{Format: capture.FormatRDPGFX, RDPGFXParts: [][]byte{p}}
	f := legacy.Retain()
	p[0] = 9
	if f.RDPGFXParts[0][0] != 1 {
		t.Fatal("legacy command storage was not copied")
	}
	f.Release()
	if f.RDPGFXParts != nil {
		t.Fatal("released frame retains commands")
	}
	freed := false
	owned := Frame{Format: capture.FormatRDPGFX, RDPGFXParts: [][]byte{p}, Buffer: framebuf.New(nil, func() { freed = true })}
	retained := owned.Retain()
	owned.Release()
	if freed || &retained.RDPGFXParts[0][0] != &p[0] {
		t.Fatal("owned commands were copied or released early")
	}
	retained.Release()
	if !freed {
		t.Fatal("frame owner was not released")
	}
}
