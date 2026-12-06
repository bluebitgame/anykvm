//go:build windows

package rdp

import (
	"bytes"
	"testing"
	"time"
)

func TestAVCMetadataDescribesPrediction(t *testing.T) {
	for _, tc := range []struct {
		nal, want byte
		id        uint32
	}{
		{0x65, 22, 1}, {0x41, 22 | 0x80, 2}, {0x65, 22, 20},
	} {
		data := []byte{0, 0, 0, 1, tc.nal, 0x80}
		parts := graphicsAVCFrameParts(data, 1440, 900, tc.id, time.Time{}, true, true)
		if got := parts[1][8+17+12]; got != tc.want {
			t.Fatalf("NAL=%x frame=%d qpVal=%x want=%x", tc.nal, tc.id, got, tc.want)
		}
		if !bytes.Equal(parts[2], data) {
			t.Fatal("metadata changed hardware-coded slice")
		}
	}
}

func TestAVCAlignedDecodeSurfaceCropsBeforeEndFrame(t *testing.T) {
	data := []byte{0, 0, 1, 0x65, 0x80}
	parts := graphicsAVCFrameParts(data, 1440, 900, 7, time.Time{}, true, true)
	if len(parts) != 5 || !bytes.Equal(parts[2], data) {
		t.Fatal("changed hardware payload")
	}
	b := parts[1][8:]
	if le.Uint16(b) != avcRenderSurface || le.Uint16(b[9:]) != 1440 || le.Uint16(b[11:]) != 912 {
		t.Fatal("decode rectangle is not aligned")
	}
	meta := b[17:]
	if le.Uint16(meta[8:]) != 1440 || le.Uint16(meta[10:]) != 900 {
		t.Fatal("region mask exposes padding")
	}
	copyPDU := parts[3]
	b = copyPDU[8:]
	if le.Uint16(copyPDU) != 5 || len(b) != 18 || le.Uint16(b) != avcRenderSurface || le.Uint16(b[2:]) != 1 || le.Uint16(b[8:]) != 1440 || le.Uint16(b[10:]) != 900 || le.Uint16(b[12:]) != 1 {
		t.Fatal("invalid visible-region surface copy")
	}
	if le.Uint16(parts[4]) != 0xc || le.Uint32(parts[4][8:]) != 7 {
		t.Fatal("copy did not precede frame completion")
	}
}

func TestAVCDecodeSurfaceLifecycle(t *testing.T) {
	conn := &dvcRecordingConn{}
	c := channelTestClient()
	c.conn = conn
	c.codec = codecAVC420
	c.legacyQSV.Store(true)
	if err := c.ensureGraphicsSize(1440, 900); err != nil {
		t.Fatal(err)
	}
	if !c.avcRender {
		t.Fatal("missing aligned decode surface")
	}
	if err := c.ensureGraphicsSize(1920, 1088); err != nil {
		t.Fatal(err)
	}
	if c.avcRender {
		t.Fatal("aligned geometry retained auxiliary surface")
	}
}

func TestLegacyQSVSameSizeDisplayPreservesGraphics(t *testing.T) {
	conn := &dvcRecordingConn{}
	c := channelTestClient()
	c.conn, c.codec = conn, codecAVC420
	c.s.active = c
	c.legacyQSV.Store(true)
	if err := c.ensureGraphicsSize(1440, 900); err != nil {
		t.Fatal(err)
	}
	conn.data.Reset()
	if err := c.handleDisplayLayout(testDisplayLayout(1440, 900)); err != nil {
		t.Fatal(err)
	}
	if err := c.ensureGraphicsSize(1440, 900); err != nil {
		t.Fatal(err)
	}
	if c.reset.Load() || conn.data.Len() != 0 {
		t.Fatal("unchanged layout discarded the active decoder state")
	}
}

func TestSourceCopiesVisibleAVCRegion(t *testing.T) {
	s := &sourceSession{surfaces: map[uint16]*sourceSurface{
		1:                {w: 2, h: 2, pixels: make([]byte, 16)},
		avcRenderSurface: {w: 16, h: 16, pixels: bytes.Repeat([]byte{77}, 16*16*4)},
	}}
	copy(s.surfaces[avcRenderSurface].pixels[:8], []byte{1, 2, 3, 255, 4, 5, 6, 255})
	copy(s.surfaces[avcRenderSurface].pixels[64:72], []byte{7, 8, 9, 255, 10, 11, 12, 255})
	p := gfxPDU(5, join(u16(avcRenderSurface), u16(1), u16(0), u16(0), u16(2), u16(2), u16(1), u16(0), u16(0)))
	if err := s.handleSourceGFX(p); err != nil {
		t.Fatal(err)
	}
	if !s.dirty || !bytes.Equal(s.surfaces[1].pixels, []byte{1, 2, 3, 255, 4, 5, 6, 255, 7, 8, 9, 255, 10, 11, 12, 255}) {
		t.Fatal("surface copy included padding or lost pixels")
	}
}
