package opuscodec

import (
	"encoding/binary"
	"math"
	"os"
	"testing"
)

func TestSystemOpusStereoRoundTrip(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_SYSTEM_OPUS") == "" {
		t.Skip("opt-in native Opus check")
	}
	for _, ms := range []int{5, 10, 20} {
		e, err := NewEncoder(ms)
		if err != nil {
			t.Fatal(err)
		}
		d, err := NewDecoder()
		if err != nil {
			e.Close()
			t.Fatal(err)
		}
		var energy [2]int64
		for frame := 0; frame < 20; frame++ {
			pcm := make([]byte, ms*48*4)
			for i := 0; i < ms*48; i++ {
				for ch := 0; ch < 2; ch++ {
					v := int16(12000 * math.Sin(float64(frame*ms*48+i)*float64(440+ch*220)*2*math.Pi/48000))
					binary.LittleEndian.PutUint16(pcm[i*4+ch*2:], uint16(v))
				}
			}
			p, err := e.Encode(pcm)
			if err != nil {
				t.Fatal(err)
			}
			if Samples(p) != ms*48 {
				t.Fatalf("duration mismatch ms=%d toc=%x", ms, p)
			}
			out, err := d.Decode(p)
			if err != nil || len(out) != len(pcm) {
				t.Fatalf("decode ms=%d bytes=%d err=%v", ms, len(out), err)
			}
			for i := 0; i < len(out)/2; i++ {
				v := int64(int16(binary.LittleEndian.Uint16(out[i*2:])))
				energy[i%2] += v * v
			}
		}
		e.Close()
		d.Close()
		d.Close()
		if energy[0] == 0 || energy[1] == 0 {
			t.Fatal("silent stereo output")
		}
		t.Logf("packet_ms=%d stereo_samples=%d energy=%v", ms, ms*48*20, energy)
	}
}
