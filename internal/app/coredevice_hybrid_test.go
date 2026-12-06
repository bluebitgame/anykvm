package app

import (
	"testing"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/coredevice"
)

func TestCoreDeviceHybridConfigAndBackend(t *testing.T) {
	m := TargetConfig{Name: "hybrid", Video: VideoConfig{Source: "ios-usb:iPhone"}, HID: HIDConfig{Device: "coredevice:test-phone"}}
	if err := validateCoreDeviceMachine(m); err != nil {
		t.Fatal(err)
	}
	d, android := newCaptureSession(m)
	hybrid, ok := d.(*coredevice.Hybrid)
	if !ok || android != nil {
		t.Fatal("hybrid not selected")
	}
	if _, ok := d.(bridge.HIDSender); !ok {
		t.Fatal("hybrid missing input")
	}
	p, ok := d.(capture.AudioProvider)
	if !ok {
		t.Fatal("hybrid missing audio delegation")
	}
	var wantAudio capture.AudioDevice
	if source, ok := hybrid.Device.(capture.AudioProvider); ok {
		wantAudio = source.AudioDevice()
	}
	if (p.AudioDevice() != nil) != (wantAudio != nil) {
		t.Fatal("hybrid changed the platform capture backend's audio availability")
	}
	for _, bad := range []TargetConfig{
		{Video: VideoConfig{Source: "camera"}, HID: HIDConfig{Device: "coredevice"}},
		{Video: VideoConfig{Source: "ios-usb"}, HID: HIDConfig{Device: "coredevice:"}},
		{Video: VideoConfig{Source: "coredevice"}, HID: HIDConfig{Device: "coredevice"}},
	} {
		if err := validateCoreDeviceMachine(bad); err == nil {
			t.Fatal("invalid combination accepted", bad)
		}
	}
}
