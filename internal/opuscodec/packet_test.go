package opuscodec

import "testing"

func TestPacketSamplesAndFraming(t *testing.T) {
	for _, tc := range []struct {
		p       []byte
		samples int
	}{
		{[]byte{0x84, 1}, 120}, {[]byte{0x8c, 1}, 240}, {[]byte{0x94, 1}, 480}, {[]byte{0x9c, 1}, 960},
		{[]byte{0x8d, 1, 2}, 480}, {[]byte{0x8e, 1, 1, 2}, 480}, {[]byte{0x8f, 3, 1, 2, 3}, 720},
		{[]byte{0x8f, 0x43, 1, 1, 2, 3, 0}, 720}, {[]byte{0x8f, 0x83, 1, 1, 1, 2, 3}, 720},
		{nil, 0}, {[]byte{0x8d, 1}, 0}, {[]byte{0x8e, 4, 1}, 0}, {[]byte{0x8f}, 0}, {[]byte{0x8f, 0}, 0},
		{[]byte{0x9f, 7}, 0}, {[]byte{0x8f, 0x41}, 0}, {[]byte{0x8f, 0x41, 255}, 0},
	} {
		if got := Samples(tc.p); got != tc.samples {
			t.Fatalf("packet=%x samples=%d want=%d", tc.p, got, tc.samples)
		}
	}
}

func FuzzPacketSamples(f *testing.F) {
	f.Add([]byte{0x8c, 0xff, 0xfe})
	f.Add([]byte{0x8f, 0xc3, 1, 2, 3})
	f.Fuzz(func(t *testing.T, p []byte) {
		n := Samples(p)
		if n < 0 || n > 5760 || n%120 != 0 {
			t.Fatal(n)
		}
	})
}
