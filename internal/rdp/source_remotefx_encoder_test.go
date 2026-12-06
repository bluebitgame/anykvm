//go:build cgo

package rdp

import (
	"bytes"
	"testing"
)

func TestSourceRemoteFXNativeEncoderOutput(t *testing.T) {
	modes := sourceFXTestModes(t)
	for _, pattern := range []string{"solid", "gradient", "edge", "checker", "noise"} {
		for _, q := range []int{6, 8, 15} {
			encoder, err := newSerialNativeProgressive("native", q)
			if err != nil {
				t.Fatal(err)
			}
			pixels := progressivePixels(67, 65, pattern)
			codec := encoder.(*cProgressive)
			data, err := codec.encodeTiles(pixels, 67, 65, []bitmapRect{{0, 0, 67, 65}}, progressiveBGRA, 0, false, nil)
			encoder.close()
			if err != nil {
				t.Fatal(err)
			}
			var tiles [][]byte
			for len(data) > 0 {
				if len(data) < 22 || le.Uint16(data) != 0xccc5 {
					t.Fatal("invalid local encoder tile")
				}
				n := int(le.Uint32(data[2:]))
				if n < 22 || n > len(data) {
					t.Fatal("invalid local encoder size")
				}
				// Classic and Progressive SIMPLE share the actual component
				// streams. Replace only the wire header (flags and tail fields).
				tile := join(u16(0xcac3), u32(uint32(n-3)), data[6:13], data[14:20], data[22:n])
				tiles = append(tiles, tile)
				data = data[n:]
			}
			wire := sourceFXTestWire(67, 65, 1, bytes.Repeat([]byte{byte(q | q<<4)}, 5), tiles...)
			want := &sourceSurface{w: 67, h: 65, pixels: make([]byte, 67*65*4)}
			if err := sourceRemoteFXScalar(want, wire); err != nil {
				t.Fatal(err)
			}
			for _, mode := range modes {
				got := &sourceSurface{w: 67, h: 65, pixels: make([]byte, 67*65*4)}
				if err := mode.decode(got, wire); err != nil || !bytes.Equal(got.pixels, want.pixels) {
					t.Fatalf("%s/%s/q%d: %v", mode.name, pattern, q, err)
				}
			}
		}
	}
}
