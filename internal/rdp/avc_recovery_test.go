//go:build windows

package rdp

import (
	"bytes"
	"slices"
	"testing"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func TestH264RecoveryPreservesAccessUnitBoundary(t *testing.T) {
	sps := []byte{0x67, 66, 0, 31, 0x80}
	pps := []byte{0x68, 0xce}
	aud, idr := []byte{9, 0x10}, []byte{0x65, 0x80}
	encode := func(nals ...[]byte) (data []byte) {
		for _, nal := range nals {
			data = append(data, 0, 0, 0, 1)
			data = append(data, nal...)
		}
		return
	}
	for _, complete := range []bool{true, false} {
		v := videoPipeline{waiting: true, sps: sps, pps: pps, direct: true}
		input := encode(aud, idr)
		if complete {
			input = encode(aud, sps, pps, idr)
		}
		out, _, _, err := v.frame(bridge.Frame{Encoder: "h264_qsv_native_compat", Format: capture.FormatH264, Width: 64, Height: 48, Data: input}, 1000, 30)
		v.close()
		if err != nil {
			t.Fatal(err)
		}
		var types []byte
		for nal := range annexNALs(out) {
			types = append(types, nal[0]&31)
			if nal[0]&31 == 5 && !bytes.Equal(nal, idr) {
				t.Fatal("modified hardware slice")
			}
		}
		if !slices.Equal(types, []byte{9, 7, 8, 5}) {
			t.Fatalf("complete=%t: invalid access-unit order %v", complete, types)
		}
		if complete && !bytes.Equal(out, input) {
			t.Fatal("complete hardware access unit changed")
		}
	}
}
