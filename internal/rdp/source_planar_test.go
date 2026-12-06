//go:build cgo

package rdp

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativePlanarDecoderVectors(t *testing.T) {
	cc := strings.Fields(os.Getenv("CC"))
	if len(cc) == 0 {
		cc = []string{"cc"}
	}
	binary := filepath.Join(t.TempDir(), "source-planar")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	args := append(append([]string{}, cc[1:]...), "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "testdata/source_planar.c", "-o", binary)
	if out, err := exec.Command(cc[0], args...).CombinedOutput(); err != nil {
		t.Fatalf("compile Planar: %v\n%s", err, out)
	}
	if out, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("Planar vectors: %v\n%s", err, out)
	}
}

func TestSourcePlanarConsumesEncoderRawAndRLE(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {3, 5}, {64, 64}, {67, 65}} {
		w, h := size[0], size[1]
		planes := make([]byte, w*h+2*((w+1)/2)*((h+1)/2))
		for i := range planes {
			planes[i] = 100
		}
		var encoder planarEncoder
		raw := appendRawPlanar(nil, planes)
		rle := encoder.appendPlanes(nil, planes, w, h)
		if w >= 64 && RLEEnabled() && rle[0]&0x10 == 0 {
			t.Fatal("fixture did not exercise RLE")
		}
		a, err := decodeSourcePlanar(raw, w, h)
		if err != nil {
			t.Fatal(err)
		}
		b, err := decodeSourcePlanar(rle, w, h)
		if err != nil || !bytes.Equal(a, b) {
			t.Fatal("raw/RLE pixel mismatch", err)
		}
		// Also consume the actual BGRA encoder, including clipped odd edges.
		pixels := progressivePixels(w, h, "gradient")
		wire := encoder.encodeRect(pixels, w, h, bitmapRect{w: w, h: h}, progressiveBGRA)
		got, err := decodeSourcePlanar(wire, w, h)
		if err != nil {
			t.Fatal(err)
		}
		want := planarPixels(decodePlanar420(t, wire, w, h), w, h)
		if !bytes.Equal(got, want) {
			t.Fatal("encoder color conversion mismatch")
		}
	}
}

func TestSourcePlanarRectanglePlacementAlphaAndFailure(t *testing.T) {
	for _, format := range []byte{0x20, 0x21} {
		sf := &sourceSurface{w: 4, h: 3, pixels: bytes.Repeat([]byte{0xa5}, 4*3*4)}
		s := &sourceSession{inFrame: true, surfaces: map[uint16]*sourceSurface{1: sf}}
		payload := []byte{0, 0x44, 0x11, 0x22, 0x33, 0}
		wire := join(u16(1), u16(int(codecPlanar)), []byte{format}, u16(3), u16(2), u16(4), u16(3), u32(uint32(len(payload))), payload)
		if err := s.sourceBitmapUpdate(wire); err != nil {
			t.Fatal(err)
		}
		alpha := byte(0x44)
		if format == 0x20 {
			alpha = 255
		}
		if !bytes.Equal(sf.pixels[44:], []byte{0x33, 0x22, 0x11, alpha}) || !bytes.Equal(sf.pixels[:44], bytes.Repeat([]byte{0xa5}, 44)) {
			t.Fatal("Planar update escaped its rectangle or lost alpha")
		}
		before := bytes.Clone(sf.pixels)
		s.dirty = false
		bad := bytes.Clone(wire)
		bad[17] = 0xff
		if err := s.sourceBitmapUpdate(bad); err == nil || s.dirty || !bytes.Equal(before, sf.pixels) {
			t.Fatal("invalid Planar update published partial pixels")
		}
		bad = bytes.Clone(wire)
		le.PutUint16(bad[9:], 5)
		if err := s.sourceBitmapUpdate(bad); err == nil || !bytes.Equal(before, sf.pixels) {
			t.Fatal("out-of-surface rectangle accepted")
		}
	}
}
