package rdpei

import (
	"bytes"
	"testing"
)

func TestRDPEIPackedSpecificationVectors(t *testing.T) {
	for _, tc := range []struct {
		value int64
		wire  []byte
	}{{-2, []byte{0x22}}, {-0x1a1b1c, []byte{0xba, 0x1b, 0x1c}}} {
		p := packed(nil, tc.value, 4, true)
		if !bytes.Equal(p, tc.wire) {
			t.Fatalf("packed %d=%x", tc.value, p)
		}
		r := reader{p: p}
		if got := r.integer(4, true); got != tc.value || r.err != nil {
			t.Fatal(got, r.err)
		}
	}
	for _, size := range []int{2, 4, 8} {
		for _, value := range []int64{0, 31, 32, 63, 64, 127, 128, 255, 256, 1024, 8191, 16383} {
			for _, sign := range []bool{false, true} {
				p := packed(nil, value, size, sign)
				r := reader{p: p}
				if got := r.integer(size, sign); got != value || r.err != nil {
					t.Fatal(size, value, got, r.err)
				}
			}
		}
	}
}
func TestRDPEIStandardTouchAndPenFrames(t *testing.T) {
	contact := Contact{ID: 7, Fields: 6, X: 100, Y: 200, Flags: 0x19, Orientation: 359, Pressure: 512}
	p := Encode(3, []Frame{{Contacts: []Contact{contact}}})
	want := []byte{3, 0, 21, 0, 0, 0, 0, 1, 1, 0, 7, 6, 0x40, 100, 0x40, 200, 0x19, 0x41, 0x67, 0x42, 0}
	if !bytes.Equal(p, want) {
		t.Fatalf("touch packet=%x want=%x", p, want)
	}
	for _, pen := range []bool{false, true} {
		kind := uint16(3)
		c := contact
		if pen {
			kind = 8
			c = Contact{ID: 0, Fields: 31, X: -128, Y: 4096, Flags: 0x1a, Pressure: 1024, PenFlags: 5, Rotation: 123, TiltX: -45, TiltY: 70}
		}
		p = Encode(kind, []Frame{{Contacts: []Contact{c}}})
		_, body, err := Parse(p)
		if err != nil {
			t.Fatal(err)
		}
		frames, err := Decode(kind, body)
		if err != nil || len(frames) != 1 || frames[0].Contacts[0] != c {
			t.Fatal(frames, err)
		}
		for end := 0; end < len(body); end++ {
			if _, err := Decode(kind, body[:end]); err == nil {
				t.Fatal("truncated RDPEI accepted", end)
			}
		}
		if _, err := Decode(kind, append(body, 0)); err == nil {
			t.Fatal("trailing bytes accepted")
		}
	}
}
