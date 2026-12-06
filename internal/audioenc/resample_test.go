//go:build cgo

package audioenc

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func testTone(frames int, frequency float64) []byte {
	data := make([]byte, frames*4)
	for i := 0; i < frames; i++ {
		l := int16(20000 * math.Sin(float64(i)*2*math.Pi*frequency/44100))
		r := int16(13000 * math.Sin(float64(i)*2*math.Pi*(frequency+137)/44100))
		binary.LittleEndian.PutUint16(data[i*4:], uint16(l))
		binary.LittleEndian.PutUint16(data[i*4+2:], uint16(r))
	}
	return data
}

func TestResampleToneFidelity(t *testing.T) {
	for _, frequency := range []float64{1000, 5000, 10000, 16000, 20000} {
		var c Stereo44100Converter
		out := c.AppendPCM(nil, testTone(44101, frequency))
		var signal, noise, maxError float64
		for i := 128; i < len(out)/4-128; i++ {
			position := float64(i)/48000 - float64(ResampleDelayFrames)/44100
			want := 20000 * math.Sin(position*2*math.Pi*frequency)
			got := float64(int16(binary.LittleEndian.Uint16(out[i*4:])))
			signal += want * want
			noise += (got - want) * (got - want)
			maxError = math.Max(maxError, math.Abs(got-want))
		}
		snr := 10 * math.Log10(signal/noise)
		t.Logf("tone_hz=%.0f snr_db=%.2f max_error_pcm=%.2f group_delay_ms=%.4f", frequency, snr, maxError, float64(ResampleDelayFrames)*1000/44100)
		minimum := 70.0
		if frequency == 20000 {
			minimum = 35
		}
		if snr < minimum {
			t.Fatalf("tone %.0f Hz fidelity %.2f dB < %.0f dB", frequency, snr, minimum)
		}
	}
}

func TestResampleRDPAndOpusBoundaries(t *testing.T) {
	input := testTone(44100*4+1, 997)
	var whole, split Stereo44100Converter
	want := whole.AppendPCM(nil, input)
	var got, buffer []byte
	for offset := 0; offset < len(input); {
		end := min(offset+32768, len(input))
		for offset < end {
			next := min(offset+3840, end)
			buffer = split.AppendPCM(buffer, input[offset:next])
			offset = next
			for len(buffer) >= 960 {
				got = append(got, buffer[:960]...)
				buffer = buffer[960:]
			}
		}
	}
	got = append(got, buffer...)
	if len(got) != (48000*4+1)*4 || !bytes.Equal(got, want) {
		t.Fatal("wave/chunk/Opus boundaries altered native sample sequence")
	}
}

func TestResampleDCAndLongRunCounts(t *testing.T) {
	var c Stereo44100Converter
	input := make([]byte, 32768)
	for i := 0; i < len(input); i += 4 {
		binary.LittleEndian.PutUint16(input[i:], 32767)
		binary.LittleEndian.PutUint16(input[i+2:], 32768)
	}
	var inFrames, outFrames int64
	for wave := 0; wave < 324; wave++ {
		out := c.AppendPCM(nil, input)
		inFrames += int64(len(input) / 4)
		outFrames += int64(len(out) / 4)
		if want := (inFrames-1)*160/147 + 1; outFrames != want {
			t.Fatalf("drift: output=%d want=%d", outFrames, want)
		}
		for i := 0; i < len(out); i += 4 {
			if binary.LittleEndian.Uint16(out[i:]) != 32767 || binary.LittleEndian.Uint16(out[i+2:]) != 32768 {
				t.Fatal("full-scale DC changed or channels crossed")
			}
		}
	}
	t.Logf("audio_seconds=%.3f output_frames=%d drift_samples=0", float64(inFrames)/44100, outFrames)
}

func TestResampleSaturatesImpulse(t *testing.T) {
	input := make([]byte, 1024*4)
	for i := 100; i < 160; i++ {
		binary.LittleEndian.PutUint16(input[i*4:], 32767)
		binary.LittleEndian.PutUint16(input[i*4+2:], 32768)
	}
	var c Stereo44100Converter
	out := c.AppendPCM(nil, input)
	clipped := 0
	for i := 150; i < 170; i++ {
		// The step's positive/negative overshoot must saturate, never wrap.
		l := int16(binary.LittleEndian.Uint16(out[i*4:]))
		r := int16(binary.LittleEndian.Uint16(out[i*4+2:]))
		if l < 30000 || r > -30000 {
			t.Fatal("FIR overshoot wrapped PCM sign")
		}
		if l == 32767 && r == -32768 {
			clipped++
		}
	}
	if clipped == 0 {
		t.Fatal("did not exercise native saturation")
	}
}
