package rdp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestWebRemoteFXNegotiationAndFallback(t *testing.T) {
	s := &sourceSession{webRemoteFX: true}
	caps := s.sourceGraphicsCapabilities()
	if len(caps) != 1 || caps[0].flags != 2 {
		t.Fatal("browser advertised codecs it cannot decode")
	}
	c := &SourceClient{}
	c.SetWebRemoteFX(true)
	if c.FallbackWebRemoteFX(errors.New("unrelated")) {
		t.Fatal("unrelated failure retried")
	}
	if !c.FallbackWebRemoteFX(fmt.Errorf("wrapped: %w", errWebRemoteFXFallback)) || !c.webFXRejected {
		t.Fatal("missing JPEG fallback")
	}
	if c.FallbackWebRemoteFX(errWebRemoteFXFallback) {
		t.Fatal("repeated fallback loop")
	}
	c.SetWebRemoteFX(false)
	c.SetWebRemoteFX(true)
	if c.webFXRejected {
		t.Fatal("new capability did not reset rejection")
	}
}

func TestWebRemoteFXGeometryValidation(t *testing.T) {
	s := &sourceSession{inFrame: true, surfaces: map[uint16]*sourceSurface{1: {w: 64, h: 64}}}
	wire := sourceFXTestWire(64, 64, 1, bytes.Repeat([]byte{0x66}, 5), sourceFXTestTile(0, 0, sourceFXTestCoeffs("zero", 7), 1))
	le.PutUint16(wire, 1)
	if err := s.browserFXBitmap(wire); err != nil {
		t.Fatal(err)
	}
	le.PutUint16(wire[2:], 11)
	if err := s.browserFXBitmap(wire); !errors.Is(err, errWebRemoteFXFallback) {
		t.Fatal("unsupported bitmap did not request JPEG", err)
	}
}

func TestWebRemoteFXFragmentationAndInvalidProgressive(t *testing.T) {
	s := &sourceSession{webRemoteFX: true, gfxChannelID: 1}
	// DVC DATA_FIRST is transport fragmentation, not GFX WIRE_TO_SURFACE_2.
	if err := s.handleSourceDVC([]byte{0x20, 1, 10, 0xe0}); err != nil {
		t.Fatalf("classic graphics fragment rejected: %v", err)
	}
	if s.dynamic.total != 10 || len(s.dynamic.data) != 1 {
		t.Fatal("graphics fragment was not buffered")
	}
	if err := s.handleSourceGFX(gfxPDU(2, nil)); err == nil {
		t.Fatalf("invalid Progressive update was accepted: %v", err)
	}
}

// Explicit artifact generation for a real browser's integer shader oracle.
func TestWebRemoteFXFixtures(t *testing.T) {
	path := os.Getenv("ANYKVM_REMOTEFX_FIXTURES")
	if path == "" {
		t.Skip("browser fixture export is opt-in")
	}
	type fixture struct {
		Name          string
		Width, Height int
		Wire, RGBA    []byte
	}
	var out []fixture
	epoch := uint64(0)
	for _, mode := range []int{1, 4} {
		for _, pattern := range []string{"zero", "sparse", "dense", "extreme", "desktop", "noise"} {
			for _, q := range []byte{0x11, 0x66, 0xff} {
				wire := sourceFXTestWire(67, 65, mode, bytes.Repeat([]byte{q}, 5), sourceFXTestTile(0, 0, sourceFXTestCoeffs(pattern, 7351), mode), sourceFXTestTile(1, 1, sourceFXTestCoeffs(pattern, 9517), mode))
				le.PutUint16(wire, 1)
				sf := &sourceSurface{w: 67, h: 65, pixels: make([]byte, 67*65*4)}
				if err := sourceRemoteFXScalar(sf, wire); err != nil {
					t.Fatal(err)
				}
				rgba := make([]byte, len(sf.pixels))
				for i := 0; i < len(rgba); i += 4 {
					rgba[i], rgba[i+1], rgba[i+2], rgba[i+3] = sf.pixels[i+2], sf.pixels[i+1], sf.pixels[i], 255
				}
				epoch++
				header := make([]byte, 16)
				le.PutUint64(header, epoch)
				packet := join(header, graphicsReset(67, 65), graphicsStartFrame(1, time.Now()), gfxPDU(1, wire), gfxPDU(0xc, u32(1)))
				out = append(out, fixture{fmt.Sprintf("mode%d-%s-q%x", mode, pattern, q), 67, 65, packet, rgba})
			}
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	t.Logf("exported %d Go pixel-oracle cases", len(out))
}
