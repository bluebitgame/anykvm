package videoenc

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestMediaFoundationRecoveryHeaders(t *testing.T) {
	sps, pps, idr := []byte{0x67, 0x42, 0x80}, []byte{0x68, 0xce}, []byte{0x65, 0x88, 0x84}
	header := []byte{1, 0x42, 0, 0x1f, 0xff, 0xe1, 0, byte(len(sps))}
	header = append(header, sps...)
	header = append(header, 1, 0, byte(len(pps)))
	header = append(header, pps...)
	data := binary.BigEndian.AppendUint32(nil, uint32(len(idr)))
	data = append(data, idr...)
	want := append(append(append([]byte{}, mfStartCode...), sps...), mfStartCode...)
	want = append(append(append(want, pps...), mfStartCode...), idr...)
	got, err := mediaFoundationPacket(data, header, "h264")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("got=%x want=%x error=%v", got, want, err)
	}
	// Length 256 resembles a three-byte Annex-B prefix; honor the AVC record.
	largeIDR := bytes.Repeat([]byte{0x88}, 256)
	largeIDR[0] = 0x65
	large := binary.BigEndian.AppendUint32(nil, uint32(len(largeIDR)))
	got, err = mediaFoundationPacket(append(large, largeIDR...), header, "h264")
	if err != nil || !bytes.HasSuffix(got, largeIDR) {
		t.Fatalf("ambiguous length prefix: %x error=%v", got, err)
	}
	// A driver that already repeats SPS/PPS must not acquire duplicates.
	got, err = mediaFoundationPacket(want, header, "h264")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("duplicated headers: %x error=%v", got, err)
	}
	// Predicted pictures must not receive the cached recovery headers.
	predicted := []byte{0, 0, 1, 0x41, 0x88}
	got, err = mediaFoundationPacket(predicted, header, "h264")
	if err != nil || !bytes.Equal(got, []byte{0, 0, 0, 1, 0x41, 0x88}) {
		t.Fatalf("predicted picture: %x error=%v", got, err)
	}
}

func TestMediaFoundationHEVCRecoveryHeaders(t *testing.T) {
	header := make([]byte, 23)
	header[0], header[21], header[22] = 1, 0xff, 3
	for _, tag := range []byte{32, 33, 34} {
		header = append(header, tag, 0, 1, 0, 3, tag<<1, 1, 0x80)
	}
	got, err := mediaFoundationPacket([]byte{0, 0, 0, 3, 38, 1, 0x80}, header, "hevc")
	if err != nil {
		t.Fatal(err)
	}
	units, err := mediaFoundationUnits(got, 4)
	if err != nil || len(units) != 4 {
		t.Fatalf("units=%x error=%v", units, err)
	}
	for i, tag := range []byte{32, 33, 34, 19} {
		if units[i][0]>>1 != tag {
			t.Fatalf("wrong HEVC recovery order: %x", units)
		}
	}
}

func TestMediaFoundationHEVCRejectsIncompleteRecovery(t *testing.T) {
	for _, missing := range []byte{32, 33, 34} {
		var header []byte
		for _, tag := range []byte{32, 33, 34} {
			if tag != missing {
				header = append(header, 0, 0, 0, 1, tag<<1, 1, 0x80)
			}
		}
		if _, err := mediaFoundationPacket([]byte{0, 0, 1, 38, 1, 0x80}, header, "hevc"); err == nil {
			t.Fatalf("accepted HEVC recovery picture without parameter set %d", missing)
		}
	}
	// Predicted pictures can continue using the decoder's existing parameter sets.
	if _, err := mediaFoundationPacket([]byte{0, 0, 1, 2, 1, 0x80}, nil, "hevc"); err != nil {
		t.Fatalf("rejected predicted HEVC picture: %v", err)
	}
}

func TestNativeHeadersComeFromFirstRealHEVCFrame(t *testing.T) {
	var first []byte
	for _, tag := range []byte{32, 33, 34, 19} {
		first = append(first, 0, 0, 0, 1, tag<<1, 1, 0x80)
	}
	header := mediaFoundationParameterSets(first, "hevc")
	later, err := mediaFoundationPacket([]byte{0, 0, 1, 38, 1, 0x80}, header, "hevc")
	if err != nil || !bytes.Equal(first, later) {
		t.Fatalf("first real parameter sets lost: %x %v", later, err)
	}
	for _, frame := range [][]byte{{0, 0, 1, 2, 1, 0x80}, {0, 0, 1, 64, 1, 0x80}} {
		if len(mediaFoundationParameterSets(frame, "hevc")) != 0 {
			t.Fatal("predicted or partial headers replaced the complete cached sets")
		}
	}
}

func TestMediaFoundationMalformedPackets(t *testing.T) {
	for _, data := range [][]byte{{}, {0, 0}, {0, 0, 0, 0}, {0, 0, 0, 8, 0x65}, {0, 0, 1}, {0, 0, 1, 0, 0, 1, 0x65}} {
		if _, err := mediaFoundationPacket(data, nil, "h264"); err == nil {
			t.Fatalf("accepted malformed packet %x", data)
		}
	}
	for _, header := range [][]byte{{1}, {1, 0, 0, 0, 0xff, 0xe1, 0, 9, 0x67}, make([]byte, 23)} {
		if _, err := mediaFoundationPacket([]byte{0, 0, 1, 0x65}, header, "h264"); err == nil {
			t.Fatalf("accepted malformed header %x", header)
		}
	}
}

func TestNativeWindowsAV1PacketFormat(t *testing.T) {
	// Vendor and MF output must be size-delimited OBUs, never an IVF container
	// or an undelimited AV1 frame. Predicted pictures do not require a sequence.
	for _, data := range [][]byte{nil, []byte("DKIF"), {0x30, 1, 0x10}, {0x32, 4, 0x10}} {
		if _, err := mediaFoundationPacket(data, nil, "av1"); err == nil {
			t.Fatalf("accepted invalid native AV1 output %x", data)
		}
	}
	predicted := []byte{0x32, 1, 0x10}
	if data, err := mediaFoundationPacket(predicted, nil, "av1"); err != nil || !bytes.Equal(data, predicted) {
		t.Fatalf("predicted native AV1 frame: %x error=%v", data, err)
	}
}

func TestNativeVideoNormalizationDoesNotBorrowInput(t *testing.T) {
	for _, tc := range []struct {
		codec string
		input []byte
	}{
		{"h264", []byte{0, 0, 1, 0x41, 0x88}},
		{"hevc", []byte{0, 0, 1, 2, 1, 0x80}},
	} {
		output, err := mediaFoundationPacket(tc.input, nil, tc.codec)
		if err != nil {
			t.Fatal(err)
		}
		expected := bytes.Clone(output)
		clear(tc.input)
		if !bytes.Equal(output, expected) {
			t.Fatalf("%s normalization retained released native input", tc.codec)
		}
	}
}

func TestNativeVideoPacketViewRetainsCanonicalInput(t *testing.T) {
	for _, tc := range []struct {
		codec string
		unit  []byte
	}{
		{"h264", []byte{0x41, 0x88}}, {"hevc", []byte{2, 1, 0x80}},
	} {
		canonical := append(bytes.Clone(mfStartCode), tc.unit...)
		borrowed, err := mediaFoundationPacketView(canonical, nil, tc.codec)
		if err != nil || len(borrowed) != len(canonical) || &borrowed[0] != &canonical[0] {
			t.Fatalf("%s canonical packet was copied: %v", tc.codec, err)
		}
		short := append([]byte{0, 0, 1}, tc.unit...)
		rewritten, err := mediaFoundationPacketView(short, nil, tc.codec)
		if err != nil || !bytes.Equal(rewritten, canonical) {
			t.Fatal("NAL normalization changed", err)
		}
		clear(short)
		if !bytes.Equal(rewritten, canonical) {
			t.Fatal("rewritten packet retained native input")
		}
	}
}
