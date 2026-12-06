//go:build windows && cgo && !ffmpeg

package videoenc

import (
	"bytes"
	"os"
	"strconv"
	"testing"
)

func TestLegacyQSVDesktopLowDelayStartup(t *testing.T) {
	value := os.Getenv("ANYKVM_TEST_QSV_DESKTOP_LUID")
	if value == "" {
		t.Skip("set the explicit Intel desktop adapter LUID for this startup probe")
	}
	luid, err := strconv.ParseUint(value, 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	e, err := openWindowsVendor(Options{Width: 1440, Height: 900, FPS: 30, Bitrate: 4000, Codec: "h264",
		WindowsAdapter: WindowsAdapter{Set: true, LUID: luid, VendorID: 0x8086}}, "h264_qsv")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	t.Log("Desktop GPU low-delay startup probe passed:", e.Name())
}

func TestLegacyQSVRDPEncoderParameters(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_QSV_RDP") != "1" {
		t.Skip("requires the legacy Intel hardware")
	}
	for _, rdp := range []bool{false, true, false} {
		e, err := openWindowsVendor(Options{Width: 1440, Height: 900, FPS: 30, Bitrate: 12000, Codec: "h264", LegacyQSVRDP: rdp}, "h264_qsv")
		if err != nil {
			t.Fatal(err)
		}
		if e.Name() != "h264_qsv_native_compat" {
			e.Close()
			t.Fatal("test requires native compatibility encoder")
		}
		header := bytes.Clone(e.(*vendorEncoder).header)
		e.Close()
		t.Logf("RDP=%t hardware parameters=%x", rdp, header)
		found := false
		for _, nal := range bytes.Split(header, []byte{0, 0, 0, 1}) {
			if len(nal) >= 4 && nal[0]&31 == 7 {
				found = true
				if rdp && (nal[1] != 66 || nal[2]&0x40 == 0) {
					t.Fatalf("driver did not emit constrained Baseline: %x", nal)
				}
				if !rdp && nal[2] != 0 {
					t.Fatalf("RDP options leaked into default encoder: %x", nal)
				}
			}
		}
		if !found {
			t.Fatal("missing hardware SPS")
		}
	}
}
