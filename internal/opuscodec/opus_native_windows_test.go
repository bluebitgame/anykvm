//go:build windows

package opuscodec

import (
	"os"
	"testing"
)

// Run on Windows with ANYKVM_TEST_OPUS_DLL=1 and ANYKVM_OPUS_LIBDIR set to the DLL directory.
func TestWindowsOpusDLL(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_OPUS_DLL") != "1" {
		t.Skip("set ANYKVM_TEST_OPUS_DLL=1 to exercise the prebuilt DLL")
	}
	api, err := loadWindowsOpus([]string{os.Getenv("ANYKVM_OPUS_LIBDIR")})
	if err != nil {
		t.Fatal(err)
	}
	for _, duration := range []int{5, 10, 20} {
		enc, err := newDLLOpusEncoder(duration, api)
		if err != nil {
			t.Fatal(err)
		}
		for frame := 0; frame < 10; frame++ {
			pcm := make([]byte, 48*duration*4)
			if frame%2 != 0 {
				for i := range pcm {
					pcm[i] = byte(i*13 + frame)
				}
			}
			packet, err := enc.Encode(pcm)
			if err != nil || len(packet) != duration*16 {
				t.Fatalf("duration=%d frame=%d packet=%d err=%v", duration, frame, len(packet), err)
			}
		}
		enc.Close()
	}
}
