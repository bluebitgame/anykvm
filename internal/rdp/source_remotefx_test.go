package rdp

import "testing"

func TestSourceRemoteFXEntropyRoundTrip(t *testing.T) {
	coeff := make([]int32, 4096)
	for i := 0; i < len(coeff)-50; i += 7 {
		coeff[i] = int32(i%33) - 16
	}
	got := make([]int16, len(coeff))
	if err := decodeFXEntropy(encodeRLGR1(coeff), 1, got); err != nil {
		t.Fatal(err)
	}
	for i, v := range got {
		if int32(v) != coeff[i] {
			t.Fatalf("coefficient %d = %d, want %d", i, v, coeff[i])
		}
	}
}

func TestSourceRemoteFXClippedTile(t *testing.T) {
	zeros := encodeRLGR1(make([]int32, 4096))
	tile := join(u16(0xcac3), u32(uint32(19+3*len(zeros))), []byte{0, 0, 0}, u16(0), u16(0), u16(len(zeros)), u16(len(zeros)), u16(len(zeros)), zeros, zeros, zeros)
	block := join(u16(0xccc7), u32(uint32(27+len(tile))), []byte{1, 0}, u16(0xcac2), u16(0), u16(1<<10), []byte{1, 64}, u16(1), u32(uint32(len(tile))), []byte{0x66, 0x66, 0x66, 0x66, 0x66}, tile)
	region := join(u16(0xccc6), u32(23), []byte{1, 0, 1}, u16(1), u16(1), u16(0), u16(1), u16(1), u16(0xcac1), u16(1))
	wire := join(u16(0), u16(3), []byte{0x20}, u16(1), u16(1), u16(4), u16(3), u32(uint32(len(block)+len(region))), region, block)
	sf := &sourceSurface{w: 4, h: 3, pixels: make([]byte, 4*4*3)}
	if err := sourceRemoteFX(sf, wire); err != nil {
		t.Fatal(err)
	}
	for i := range sf.pixels {
		var want byte
		if i/4 == 6 {
			want = 128
			if i%4 == 3 {
				want = 255
			}
		}
		if sf.pixels[i] != want {
			t.Fatalf("pixel byte %d = %d, want %d", i, sf.pixels[i], want)
		}
	}
}

func TestSourceUncompressedUpdate(t *testing.T) {
	sf := &sourceSurface{w: 3, h: 2, pixels: make([]byte, 24)}
	s := sourceSession{surfaces: map[uint16]*sourceSurface{1: sf}, inFrame: true}
	p := join(u16(1), u16(0), []byte{0x20}, u16(2), u16(1), u16(3), u16(2), u32(4), []byte{10, 20, 30, 0})
	if err := s.sourceBitmapUpdate(p); err != nil {
		t.Fatal(err)
	}
	if !s.dirty || sf.pixels[20] != 10 || sf.pixels[21] != 20 || sf.pixels[22] != 30 || sf.pixels[23] != 255 {
		t.Fatal("uncompressed update did not paint the target pixel")
	}
	if err := s.sourceBitmapUpdate(p[:len(p)-1]); err == nil {
		t.Fatal("accepted a truncated update")
	}
}
