package bridge

import (
	"anykvm/internal/capture"
	"testing"
)

func TestRDPVideoEncodingTargetLimitsAndSessionReset(t *testing.T) {
	dev := &bitrateDesktopCapture{}
	b := NewBridge([]*MachineSession{{Capture: dev, CapW: 1280, CapH: 720, FPS: 30}}, "alt", 30, 0, 0)
	b.SetRDPBitrate(2500)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err := b.TryStartRDPWithDesktop("h264", capture.DesktopSize{Width: 1280, Height: 720}); err != nil {
		t.Fatal(err)
	}
	dev.waitForRead(t)
	effective, err := b.ApplyRDPVideoEncoding(capture.VideoEncodingPolicy{FPS: 60, Bitrate: 5000})
	if err != nil || effective != (capture.VideoEncodingPolicy{FPS: 30, Bitrate: 2500}) {
		t.Fatal(effective, err)
	}
	dev.waitForRead(t)
	if dev.openedBitrate != 2500 || dev.openFPS != 30 || dev.openedAuto {
		t.Fatal("native target ceiling ignored", dev.openedBitrate, dev.openFPS, dev.openedAuto)
	}
	effective, err = b.ApplyRDPVideoEncoding(capture.VideoEncodingPolicy{FPS: 15, Bitrate: 1100})
	if err != nil || effective != (capture.VideoEncodingPolicy{FPS: 15, Bitrate: 1100}) {
		t.Fatal(effective, err)
	}
	dev.waitForRead(t)
	if dev.openedBitrate != 1100 || dev.openFPS != 15 {
		t.Fatal("downstream budget did not reach capture", dev.openedBitrate, dev.openFPS)
	}
	b.RequestRDPKeyframe()
	dev.waitForRead(t)
	if dev.openedBitrate != 1100 || dev.openFPS != 15 {
		t.Fatal("restart lost session policy")
	}
	b.OnClientDisconnected()
	if err := b.TryStartRDPWithDesktop("h264", capture.DesktopSize{Width: 1280, Height: 720}); err != nil {
		t.Fatal(err)
	}
	dev.waitForRead(t)
	if dev.openedBitrate != 2500 || dev.openFPS != 30 {
		t.Fatal("policy leaked to next session", dev.openedBitrate, dev.openFPS)
	}
	b.OnClientDisconnected()
}
