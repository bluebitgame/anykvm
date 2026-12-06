package gamestream

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"anykvm/internal/audioenc"
)

func TestStereo44100ConverterPacketBoundaries(t *testing.T) {
	var input []byte
	for i := 0; i <= 44100; i++ {
		v := int16(i % 16000)
		input = binary.LittleEndian.AppendUint16(input, uint16(v))
		input = binary.LittleEndian.AppendUint16(input, uint16(-v))
	}
	var whole, split stereo44100Converter
	want := whole.appendPCM(nil, input)
	var got []byte
	for len(input) > 0 {
		n := min(len(input), 137*4)
		got = split.appendPCM(got, input[:n])
		input = input[n:]
	}
	if len(got) != 48001*4 || !bytes.Equal(got, want) {
		t.Fatalf("packetization or sample count mismatch: %d bytes", len(got))
	}
	// Check the ramp after the causal FIR's startup transient and group delay.
	for i := 80; i <= 160; i++ {
		left := int16(binary.LittleEndian.Uint16(got[i*4:]))
		right := int16(binary.LittleEndian.Uint16(got[i*4+2:]))
		expected := int16(math.Round(float64(i)*147/160 - audioenc.ResampleDelayFrames))
		if abs := int(left) - int(expected); abs < -1 || abs > 1 || right != -left {
			t.Fatalf("frame %d: left=%d right=%d", i, left, right)
		}
	}
}
