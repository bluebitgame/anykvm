//go:build cgo

package rdp

import (
	"bytes"
	"testing"
)

func clearTestComposite(flags, seq byte, residual, bands, sub []byte) []byte {
	return join([]byte{flags, seq}, u32(uint32(len(residual))), u32(uint32(len(bands))), u32(uint32(len(sub))), residual, bands, sub)
}
func clearTestDecoder(t testing.TB) *sourceClearDecoder {
	t.Helper()
	d, err := newSourceClearDecoder()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	return d
}
func clearTestOpaque(p []byte) []byte {
	r := bytes.Clone(p)
	for i := 3; i < len(r); i += 4 {
		r[i] = 255
	}
	return r
}

func TestSourceClearCodecRoundTrip(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {31, 33}, {67, 65}, {256, 256}} {
		e, d := newClearEncoder(), clearTestDecoder(t)
		for _, pattern := range []string{"solid", "gradient", "edge", "checker", "noise"} {
			p := progressivePixels(size[0], size[1], pattern)
			for repeat := 0; repeat < 3; repeat++ {
				wire := e.encode(p, size[0], size[1])
				out, err := d.decode(wire, size[0], size[1])
				if err != nil || !bytes.Equal(out, clearTestOpaque(p)) {
					t.Fatalf("%v/%s/%d: %v", size, pattern, repeat, err)
				}
			}
		}
	}
	// Sequencing wraps independently of the cache-reset flag.
	e, d := newClearEncoder(), clearTestDecoder(t)
	for i := 0; i < 260; i++ {
		p := []byte{byte(i), byte(i >> 8), 33, 255}
		out, err := d.decode(e.encode(p, 1, 1), 1, 1)
		if err != nil || !bytes.Equal(out, p) {
			t.Fatal(i, err, out)
		}
	}
}
func TestSourceClearCodecLayerAndCacheVectors(t *testing.T) {
	d := clearTestDecoder(t)
	// Residual base; short-bar miss, full-bar hit; then raw overwrite.
	band := join(u16(1), u16(2), u16(0), u16(2), []byte{10, 20, 30}, u16(0x0201), []byte{40, 50, 60}, u16(0x8000))
	sub := join(u16(0), u16(2), u16(1), u16(1), u32(3), []byte{0, 70, 80, 90})
	wire := clearTestComposite(4, 0, []byte{1, 2, 3, 9}, band, sub)
	out, err := d.decode(wire, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[int][]byte{0: {1, 2, 3, 255}, 1: {10, 20, 30, 255}, 4: {40, 50, 60, 255}, 5: {40, 50, 60, 255}, 6: {70, 80, 90, 255}}
	for i, want := range checks {
		if !bytes.Equal(out[i*4:i*4+4], want) {
			t.Fatalf("layer pixel %d: %v want %v", i, out[i*4:i*4+4], want)
		}
	}
	band = join(u16(0), u16(0), u16(0), u16(2), []byte{11, 22, 33}, u16(0x4000), []byte{0})
	out, err = d.decode(clearTestComposite(0, 1, nil, band, nil), 1, 3)
	if err != nil || !bytes.Equal(out, []byte{40, 50, 60, 255, 11, 22, 33, 255, 11, 22, 33, 255}) {
		t.Fatal("short bar cache", err, out)
	}
	// Cursor reset keeps previous bar contents addressable.
	band = join(u16(0), u16(0), u16(0), u16(2), []byte{0, 0, 0}, u16(0x8000))
	out, err = d.decode(clearTestComposite(4, 2, nil, band, nil), 1, 3)
	if err != nil || out[4] != 40 {
		t.Fatal("reset invalidated cached bar", err, out)
	}
}
func TestSourceClearCodecRLEXAndNSCodec(t *testing.T) {
	d := clearTestDecoder(t)
	rlex := []byte{3, 1, 2, 3, 11, 12, 13, 21, 22, 23, 10, 3}
	sub := join(u16(0), u16(0), u16(6), u16(1), u32(uint32(len(rlex))), []byte{2}, rlex)
	out, err := d.decode(clearTestComposite(0, 0, nil, nil, sub), 6, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := join(bytes.Repeat([]byte{1, 2, 3, 255}, 4), []byte{11, 12, 13, 255, 21, 22, 23, 255})
	if !bytes.Equal(out, want) {
		t.Fatal("RLEX run/suite", out, want)
	}
	// Independently constructed NSCodec gray plane: runs plus four raw tails.
	nscPlane := func(v byte) []byte { return []byte{v, v, 250, v, v, v, v} }
	nsc := join(u32(7), u32(7), u32(7), u32(0), []byte{1, 0, 0, 0}, nscPlane(80), nscPlane(0), nscPlane(0))
	sub = join(u16(0), u16(0), u16(16), u16(16), u32(uint32(len(nsc))), []byte{1}, nsc)
	out, err = d.decode(clearTestComposite(0, 1, nil, nil, sub), 16, 16)
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{80, 80, 80, 255}, 256)) {
		t.Fatal("NSCodec plane RLE", err)
	}
	// Color and odd subsampled geometry independently verify channel order,
	// padded luma/chroma strides and repeated edge samples.
	plane := func(v byte, n int) []byte { return []byte{v, v, byte(n - 6), v, v, v, v} }
	nsc = join(u32(7), u32(7), u32(7), u32(0), []byte{1, 1, 0, 0}, plane(60, 72), plane(40, 24), plane(0, 24))
	sub = join(u16(0), u16(0), u16(17), u16(3), u32(uint32(len(nsc))), []byte{1}, nsc)
	out, err = d.decode(clearTestComposite(0, 2, nil, nil, sub), 17, 3)
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{20, 60, 100, 255}, 51)) {
		t.Fatal("NSCodec color/subsample", err, out)
	}
	// Long runs may cover the end of the plane, without four literal tails.
	long := func(v byte) []byte { return join([]byte{v, v, 255}, u32(256)) }
	nsc = join(u32(7), u32(7), u32(7), u32(0), []byte{1, 0, 0, 0}, long(80), long(0), long(0))
	sub = join(u16(0), u16(0), u16(16), u16(16), u32(uint32(len(nsc))), []byte{1}, nsc)
	out, err = d.decode(clearTestComposite(0, 3, nil, nil, sub), 16, 16)
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{80, 80, 80, 255}, 256)) {
		t.Fatal("NSCodec terminal long run", err)
	}
	// Windows also emits short counts using the extended-run representation.
	extended := func(v byte) []byte { return join([]byte{v, v, 255}, u32(254), []byte{v, v}) }
	nsc = join(u32(9), u32(9), u32(9), u32(0), []byte{1, 0, 0, 0}, extended(80), extended(0), extended(0))
	sub = join(u16(0), u16(0), u16(16), u16(16), u32(uint32(len(nsc))), []byte{1}, nsc)
	out, err = d.decode(clearTestComposite(0, 4, nil, nil, sub), 16, 16)
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{80, 80, 80, 255}, 256)) {
		t.Fatal("NSCodec bounded extended short count", err)
	}
}

func TestSourceClearCodecBarCacheRollover(t *testing.T) {
	d := clearTestDecoder(t)
	const width = 8192
	// Cross both cache capacities without a server-issued cache reset. The
	// protocol cursors wrap independently at 0x4000 and 0x8000 insertions.
	for round := 0; round < 5; round++ {
		band := join(u16(0), u16(width-1), u16(0), u16(0), []byte{0, 0, 0})
		want := make([]byte, 0, width*4)
		for x := 0; x < width; x++ {
			color := []byte{byte(round), byte(x), byte(x >> 8)}
			band = append(band, join(u16(0x0100), color)...)
			want = append(want, append(color, 255)...)
		}
		out, err := d.decode(clearTestComposite(0, byte(round), nil, band, nil), width, 1)
		if err != nil || !bytes.Equal(out, want) {
			t.Fatalf("cache rollover round=%d: %v", round, err)
		}
	}
	// The wrapped slots must contain the most recently inserted short/full bars.
	for i, header := range []uint16{0x4000, 0x8001} {
		encoded := u16(int(header))
		if i == 0 {
			encoded = append(encoded, 0)
		}
		band := join(u16(0), u16(0), u16(0), u16(0), []byte{0, 0, 0}, encoded)
		out, err := d.decode(clearTestComposite(0, byte(5+i), nil, band, nil), 1, 1)
		if err != nil || !bytes.Equal(out, []byte{4, byte(i), 0, 255}) {
			t.Fatalf("wrapped cache hit=%#x: %v pixels=%v", header, err, out)
		}
	}
}
func TestSourceClearCodecMalformed(t *testing.T) {
	wire := clearTestComposite(0, 0, []byte{1, 2, 3, 4}, nil, nil)
	for n := 0; n < len(wire); n++ {
		d, err := newSourceClearDecoder()
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.decode(wire[:n], 2, 2)
		d.close()
		if err == nil {
			t.Fatal("accepted truncated stream", n)
		}
	}
	for _, wire := range [][]byte{
		clearTestComposite(0, 0, []byte{1, 2, 3, 0}, nil, nil),
		clearTestComposite(0, 0, []byte{1, 2, 3, 5}, nil, nil),
		clearTestComposite(8, 0, nil, nil, nil),
		clearTestComposite(0, 1, nil, nil, nil),
		{3, 0, 0, 0},
		{1, 0, 0xa0, 0x0f},
	} {
		d, err := newSourceClearDecoder()
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.decode(wire, 2, 2)
		d.close()
		if err == nil {
			t.Fatalf("accepted invalid stream %x", wire)
		}
	}
}

func FuzzSourceClearCodec(f *testing.F) {
	f.Add(clearTestComposite(0, 0, []byte{1, 2, 3, 4}, nil, nil), uint8(2), uint8(2))
	f.Fuzz(func(t *testing.T, p []byte, w, h uint8) {
		if len(p) > 1<<20 {
			return
		}
		d, err := newSourceClearDecoder()
		if err != nil {
			t.Fatal(err)
		}
		defer d.close()
		out, err := d.decode(p, int(w)+1, int(h)+1)
		if err == nil && len(out) != (int(w)+1)*(int(h)+1)*4 {
			t.Fatal("invalid output size")
		}
	})
}
