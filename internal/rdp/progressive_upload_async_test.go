//go:build cgo && (darwin || windows || linux)

package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"os"
	"reflect"
	"testing"
)

// Exercise low-level BGRA shader upload ownership on each native API with
// ANYKVM_TEST_RDP_GPU=1. Production frame ownership is covered by native stream
// tests. Hold every result until
// all dependent passes are submitted; overwrite Go input immediately and close
// the encoder before reading results. This catches premature buffer reuse,
// retained Go pointers, and coefficient cache updates in completion order.
func TestProgressiveGPUUploadAsyncLifetime(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 on a native GPU host")
	}
	for _, count := range []int{17, 129} {
		for _, format := range []progressivePixelFormat{progressiveBGRA} {
			actualNative, err := newGPUComputeProgressive("gpu", 6)
			if err != nil {
				t.Fatal(err)
			}
			actual := actualNative.(*gpuProgressiveCodec).compute.(*gpuconv.ProgressiveCompute)
			referenceNative, err := newGPUComputeProgressive("gpu", 6)
			if err != nil {
				actual.Close()
				t.Fatal(err)
			}
			reference := referenceNative.(*gpuProgressiveCodec).compute.(*gpuconv.ProgressiveCompute)
			t.Cleanup(reference.Close)
			t.Cleanup(actual.Close)
			pixels := progressivePixels(64, count*64, "noise")
			tiles := make([]bitmapRect, count)
			for i := range tiles {
				tiles[i] = bitmapRect{0, i * 64, 64, 64}
			}
			input := packProgressiveTiles(nil, pixels, 64, count*64, tiles, format)
			type request struct {
				input  []byte
				meta   []uint32
				result *gpuconv.ProgressiveResult
			}
			var requests []request
			for pass := 0; pass < 4; pass++ {
				m := make([]uint32, max(16, 8+count))
				m[0], m[1], m[2], m[5] = uint32(count), uint32(format), 6, uint32(count)
				m[3], m[4] = 0x100, 1
				data := append([]byte(nil), input...)
				if pass == 1 || pass == 2 {
					m[1] = 0
					m[3], m[4] = uint32(0x100+pass), 2
					data = make([]byte, 4)
				}
				if pass == 3 {
					for i := range data {
						data[i] ^= 85
					}
				}
				for i := 0; i < count; i++ {
					m[8+i] = uint32(count - 1 - i)
				}
				req := request{input: append([]byte(nil), data...), meta: append([]uint32(nil), m...)}
				result, err := actual.SubmitTiles(data, m)
				if err != nil {
					t.Fatal(err)
				}
				req.result = result
				requests = append(requests, req)
				clear(data)
				clear(m)
			}
			actual.Close() // Must drain every job while leaving immutable results usable.
			for pass, req := range requests {
				got, lengths, err := req.result.Wait()
				if err != nil {
					t.Fatal(err)
				}
				want, sizes, err := reference.RunTiles(req.input, req.meta)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) || !reflect.DeepEqual(lengths, sizes) {
					t.Fatalf("async bytes count=%d format=%d pass=%d", count, format, pass)
				}
			}
			reference.Close()
		}
	}
}
