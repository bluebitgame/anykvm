//go:build cgo

package audioenc

import (
	"anykvm/internal/opuscodec"
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"runtime"
	"testing"
)

func TestNativeOpusMatchesOriginalEncoder(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_SYSTEM_OPUS") == "" || runtime.GOOS != "windows" {
		t.Skip("requires installed Windows Opus DLL")
	}
	for _, duration := range []int{5, 10, 20} {
		current, err := New(Options{PacketDuration: duration})
		if err != nil {
			t.Fatal(err)
		}
		original, err := opuscodec.NewEncoder(duration)
		if err != nil {
			current.Close()
			t.Fatal(err)
		}
		decoder, err := opuscodec.NewDecoder()
		if err != nil {
			current.Close()
			original.Close()
			t.Fatal(err)
		}
		var energy [2]int64
		for frame := 0; frame < 40; frame++ {
			pcm := make([]byte, duration*48*4)
			for sample := 0; sample < duration*48; sample++ {
				for ch := 0; ch < 2; ch++ {
					value := int16(15000 * math.Sin(float64(frame*duration*48+sample)*2*math.Pi*float64(440+ch*227)/48000))
					binary.LittleEndian.PutUint16(pcm[sample*4+ch*2:], uint16(value))
				}
			}
			a, err := current.Encode(pcm)
			if err != nil {
				t.Fatal(err)
			}
			b, err := original.Encode(pcm)
			if err != nil {
				t.Fatal(err)
			}
			if len(a) != duration*16 || !bytes.Equal(a, b) || opuscodec.Samples(a) != duration*48 {
				t.Fatal("C migration changed native 48 kHz Opus packet")
			}
			decoded, err := decoder.Decode(a)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < len(decoded); i += 4 {
				for ch := 0; ch < 2; ch++ {
					v := int64(int16(binary.LittleEndian.Uint16(decoded[i+ch*2:])))
					energy[ch] += v * v
				}
			}
		}
		if energy[0] == 0 || energy[1] == 0 {
			t.Fatal("native encoder produced silent decoded channel")
		}
		if _, err := current.Encode([]byte{1, 2, 3}); err == nil {
			t.Fatal("accepted partial PCM packet")
		}
		current.Close()
		current.Close()
		original.Close()
		decoder.Close()
		if _, err := current.Encode(make([]byte, duration*48*4)); err == nil {
			t.Fatal("encoded after Close")
		}
		t.Logf("packet_ms=%d native_backend=%s exact_original_packets=40 stereo_energy=%v", duration, current.Name(), energy)
	}
}

func TestInvalidPacketDuration(t *testing.T) {
	for _, duration := range []int{-1, 0, 1, 15, 40} {
		if _, err := New(Options{PacketDuration: duration}); err == nil {
			t.Fatalf("accepted packet duration %d", duration)
		}
	}
}
