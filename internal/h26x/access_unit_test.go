package h26x

import (
	"bytes"
	"slices"
	"testing"
)

func TestAccessUnitBoundariesAndIdentity(t *testing.T) {
	for _, codec := range []Codec{H264, HEVC} {
		data := []byte{0, 0, 0, 1, 0x65, 1, 0, 0, 0, 1, 0x41, 1}
		if codec == HEVC {
			data[4], data[10] = 19<<1, 1<<1
		}
		table := []NAL{{0, 6}, {6, 6}}
		info := New(codec, data, table)
		if info == nil || !info.Matches(data, codec) || !info.IDR() || info.Count() != 2 {
			t.Fatal("valid native access unit rejected")
		}
		table[0].Size = 1
		if info.Size(0) != 6 {
			t.Fatal("borrowed native table was not copied")
		}
		if info.Matches(bytes.Clone(data), codec) || info.Matches(data[1:], codec) || info.Matches(data, 3-codec) {
			t.Fatal("metadata accepted a different byte view or codec")
		}
		nals := slices.Collect(info.NALs())
		if len(nals) != 2 || !bytes.Equal(nals[0], data[4:6]) || !bytes.Equal(nals[1], data[10:]) {
			t.Fatal("indexed payload boundaries differ")
		}
		prefix := []byte{0, 0, 0, 1, 0x67, 1}
		if codec == HEVC {
			prefix[4] = 32 << 1
		}
		prefixed := append(bytes.Clone(prefix), data...)
		joined := info.Prepend(prefixed, 6)
		if joined == nil || !joined.Matches(prefixed, codec) || joined.Count() != 3 || !joined.IDR() {
			t.Fatal("parameter-set prefix invalidated indexed output")
		}
		if info.Prepend(prefixed, 5) != nil || FromLengths(codec, data, []uint32{6, 5}) != nil {
			t.Fatal("incomplete table accepted")
		}
	}
}

func TestAccessUnitRejectsInvalidMetadata(t *testing.T) {
	data := []byte{0, 0, 0, 1, 0x26, 1}
	for _, table := range [][]NAL{nil, {{0, 0}}, {{1, 5}}, {{0, 7}}, {{0, 4}}, {{0, 6}, {0, 6}}, {{0, ^uint32(0)}}} {
		if New(HEVC, data, table) != nil {
			t.Fatalf("invalid table accepted: %v", table)
		}
	}
	for _, data := range [][]byte{{0, 0, 0, 1, 0xa6, 1}, {0, 0, 0, 1, 0x26, 9}, {0, 0, 0, 1, 0x26, 0}, {0, 0, 1, 1, 0x26, 1}} {
		if New(HEVC, data, []NAL{{0, 6}}) != nil {
			t.Fatal("invalid HEVC header/start code accepted")
		}
	}
	if New(0, data, []NAL{{0, 6}}) != nil || New(H264, nil, nil) != nil {
		t.Fatal("invalid codec/empty unit accepted")
	}
	if (*AccessUnit)(nil).Matches(data, HEVC) {
		t.Fatal("nil metadata matched")
	}
}

func TestAccessUnitRecoveryPolicy(t *testing.T) {
	for _, kind := range []byte{1, 16, 19, 20, 21} {
		for _, headers := range []bool{false, true} {
			data := []byte{0, 0, 0, 1, kind << 1, 1}
			if headers {
				data = append([]byte{0, 0, 0, 1, 32 << 1, 1, 0, 0, 0, 1, 33 << 1, 1, 0, 0, 0, 1, 34 << 1, 1}, data...)
			}
			sizes := make([]uint32, len(data)/6)
			for i := range sizes {
				sizes[i] = 6
			}
			info := FromLengths(HEVC, data, sizes)
			if info == nil || info.IDR() != (kind == 19 || kind == 20) || info.Recovery() != (headers && kind >= 16 && kind <= 21) {
				t.Fatalf("IDR/IRAP recovery policy changed: kind=%d headers=%v", kind, headers)
			}
		}
	}
}
