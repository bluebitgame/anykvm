//go:build darwin && cgo

package h26x

import (
	"testing"
	"unsafe"
)

func TestNativeIndexImportAndFallback(t *testing.T) {
	for _, codec := range []string{"h264", "hevc"} {
		data := []byte{0, 0, 0, 1, 0x65, 1}
		kind := H264
		if codec == "hevc" {
			data[4], kind = 19<<1, HEVC
		}
		table := []NAL{{Offset: 0, Size: 6}}
		pointer := unsafe.Pointer(unsafe.SliceData(table))
		info := FromNative(codec, data, pointer, 1)
		if !info.Matches(data, kind) || !info.IDR() {
			t.Fatalf("native %s metadata was not imported", codec)
		}
		if FromNative("av1", data, pointer, 1) != nil {
			t.Fatal("non-H26x output received a native H26x index")
		}
		for _, count := range []uint64{0, MaxNALs + 1, ^uint64(0)} {
			if FromNative(codec, data, pointer, count) != nil {
				t.Fatalf("invalid native count accepted: %d", count)
			}
		}
		if FromNative(codec, data, nil, 1) != nil {
			t.Fatal("absent native metadata did not select fallback")
		}
		table[0].Size = 0
		if info.Size(0) != 6 {
			t.Fatal("native import retained the mutable producer table")
		}
		if FromNative(codec, data, pointer, 1) != nil {
			t.Fatal("invalid native metadata did not select fallback")
		}
	}
}
