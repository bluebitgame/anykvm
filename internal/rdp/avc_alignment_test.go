//go:build windows

package rdp

import (
	"bytes"
	"encoding/hex"
	"os"
	"testing"
)

func TestAVCAlignmentPreservesHardwareSlices(t *testing.T) {
	// HD3000 Quick Sync SPS for 1440x900, coded as 1440x912 with bottom crop.
	sps, _ := hex.DecodeString("2742002895a01681cfe7c044000003000400000300f38100002dc6c00002dc6c6f7be0ed0e1950")
	aligned, err := avcAlignedSPS(sps)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sps, aligned) {
		t.Fatal("SPS crop was not removed")
	}
	second, err := avcAlignedSPS(aligned)
	if err != nil || !bytes.Equal(second, aligned) {
		t.Fatal("aligned SPS is not stable", err)
	}
	slice := []byte{0x65, 1, 2, 3, 4, 5}
	data := join([]byte{0, 0, 0, 1}, sps, []byte{0, 0, 1}, slice)
	result, err := alignAVCAccessUnit(data)
	if err != nil {
		t.Fatal(err)
	}
	var nals [][]byte
	for n := range annexNALs(result) {
		nals = append(nals, n)
	}
	if len(nals) != 2 || !bytes.Equal(nals[0], aligned) || !bytes.Equal(nals[1], slice) {
		t.Fatal("hardware slice was modified")
	}
}
func TestAVCAlignmentNativeStream(t *testing.T) {
	path := os.Getenv("ANYKVM_TEST_AVC_ALIGNMENT_STREAM")
	if path == "" {
		t.Skip("requires a captured native AVC stream")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := alignAVCAccessUnit(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".aligned.h264", out, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestAVCAlignmentRejectsTruncatedSPS(t *testing.T) {
	for _, p := range [][]byte{nil, {0x67}, {0x67, 66, 0, 31, 0x80}} {
		if _, err := avcAlignedSPS(p); err == nil {
			t.Fatal("accepted truncated SPS")
		}
	}
}
