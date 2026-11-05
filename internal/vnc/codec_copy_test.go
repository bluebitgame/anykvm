package vnc

import (
	"bytes"
	"testing"
)

func TestZRLERegionMatchesCroppedStream(t *testing.T) {
	const w, h = 139, 137
	pixels := make([]byte, w*h*4)
	for i := range pixels {
		pixels[i] = byte(i*17 + i/31)
	}
	formats := []pixelFormat{defaultPixelFormat(), {bpp: 2, depth: 16, trueColor: true, redMax: 31, greenMax: 63, blueMax: 31, redShift: 11, greenShift: 5}}
	for _, pf := range formats {
		for _, r := range []rectangle{{0, 0, w, h}, {3, 5, 131, 129}, {64, 64, 65, 67}, {138, 136, 1, 1}} {
			cropped := cropBGRA(pixels, w, r)
			if got, want := buildZRLERegion(pixels, w, r, pf), buildZRLETiles(cropped, r.w, r.h, pf); !bytes.Equal(got, want) {
				t.Fatalf("ZRLE stream changed for %+v", r)
			}
			if got, want := pf.convertRect(pixels, w, r), pf.convertFrame(cropped); !bytes.Equal(got, want) {
				t.Fatalf("pixel conversion changed for %+v", r)
			}
		}
	}
}

func TestZlibBorrowedOutputWrittenBeforeReuse(t *testing.T) {
	now, reference := newZlibStream(), newZlibStream()
	defer now.w.Close()
	defer reference.w.Close()
	var output, want bytes.Buffer
	for _, data := range [][]byte{bytes.Repeat([]byte("repeat"), 100), bytes.Repeat([]byte{1, 2, 3, 4}, 10000), {1, 3, 5, 7}} {
		out := now.compress(data)
		if len(out) == 0 || &out[0] != &now.buf.Bytes()[0] {
			t.Fatal("compressed output was copied")
		}
		output.Write(out)
		reference.buf.Reset()
		reference.w.Write(data)
		reference.w.Flush()
		want.Write(reference.buf.Bytes())
	}
	if !bytes.Equal(output.Bytes(), want.Bytes()) {
		t.Fatal("persistent zlib stream changed")
	}
}

// Scalar reference for the former temporary RLE candidate, independent of SIMD
// scanning and destination-buffer rollback in the production encoder.
func legacyZRLETile(pixels []byte, width int, r rectangle, pf pixelFormat) []byte {
	at := func(i int) []byte { return pixels[((r.y+i/r.w)*width+r.x+i%r.w)*4:][:3] }
	var pixel [4]byte
	var encoded bytes.Buffer
	solid := true
	for i := 0; i < r.w*r.h; {
		run := 1
		for i+run < r.w*r.h && bytes.Equal(at(i), at(i+run)) {
			run++
		}
		solid = solid && run == r.w*r.h
		color := at(i)
		n := pf.putCPIXEL(pixel[:], color[2], color[1], color[0])
		encoded.Write(pixel[:n])
		length := run - 1
		for length >= 255 {
			encoded.WriteByte(255)
			length -= 255
		}
		encoded.WriteByte(byte(length))
		i += run
	}
	if solid {
		color := at(0)
		n := pf.putCPIXEL(pixel[:], color[2], color[1], color[0])
		return append([]byte{zrleSubSolid}, pixel[:n]...)
	}
	if encoded.Len() < r.w*r.h*pf.cpixelBytes() {
		return append([]byte{zrleSubRLE}, encoded.Bytes()...)
	}
	out := []byte{zrleSubRaw}
	for i := 0; i < r.w*r.h; i++ {
		color := at(i)
		n := pf.putCPIXEL(pixel[:], color[2], color[1], color[0])
		out = append(out, pixel[:n]...)
	}
	return out
}
func TestZRLEDirectCandidateMatchesLegacy(t *testing.T) {
	const w, h = 139, 137
	formats := []pixelFormat{defaultPixelFormat(), {bpp: 2, depth: 16, trueColor: true, redMax: 31, greenMax: 63, blueMax: 31, redShift: 11, greenShift: 5}}
	for _, pattern := range []string{"noise", "solid", "runs"} {
		pixels := make([]byte, w*h*4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				color := byte(73)
				if pattern == "noise" {
					color = byte(x*17 + y*31)
				} else if pattern == "runs" {
					color = byte((x/16 + y/8) * 47)
				}
				copy(pixels[(y*w+x)*4:], []byte{color, color / 2, 255 - color, byte(x + y)})
			}
		}
		for _, pf := range formats {
			for _, r := range []rectangle{{0, 0, 64, 64}, {3, 5, 61, 63}, {128, 128, 11, 9}, {138, 136, 1, 1}} {
				prefix := []byte("previous tile records")
				var output bytes.Buffer
				output.Write(prefix)
				encodeZRLETile(&output, pixels, w*4, r.x, r.y, r.w, r.h, pf, make([]byte, 4))
				want := append(bytes.Clone(prefix), legacyZRLETile(pixels, w, r, pf)...)
				if !bytes.Equal(output.Bytes(), want) {
					t.Fatalf("%s rect=%+v bpp=%d: ZRLE tile changed", pattern, r, pf.bpp)
				}
			}
		}
	}
}
