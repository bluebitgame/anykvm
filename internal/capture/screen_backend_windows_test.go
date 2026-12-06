//go:build windows && cgo

package capture

import "testing"

func TestDirectWindowsScreenBackendSelection(t *testing.T) {
	d := newWindowsDevice("screen:0").(*windowsDevice)
	if !PreferWGC(d.id, d.backend, d.outputCodec()) {
		t.Fatal("unspecified pixel/JPEG output must prefer WGC")
	}
	d.SetVideoCodec("h264")
	if !PreferWGC(d.id, d.backend, d.outputCodec()) {
		t.Fatal("H.264 must prefer WGC")
	}
	d.SetVideoStreamOptions(&VideoStreamOptions{})
	if d.outputCodec() != "h264" {
		t.Fatal("default stream codec must resolve to H.264")
	}
	d.SetVideoStreamOptions(&VideoStreamOptions{Codec: "hevc"})
	if !PreferWGC(d.id, d.backend, d.outputCodec()) {
		t.Fatal("negotiated HEVC must prefer WGC")
	}
	if err := ConfigureScreenBackend(d, "wgc"); err != nil {
		t.Fatal(err)
	}
	if d.backend != "wgc" {
		t.Fatal("direct launch did not select WGC")
	}
	d.SetHideCursor(true)
	if !d.hideCursor {
		t.Fatal("client cursor policy was lost")
	}
	if err := ConfigureScreenBackend(d, "dxgi"); err != nil || d.backend != "dxgi" {
		t.Fatal("cannot select DXGI", err)
	}
	if PreferWGC(d.id, d.backend, "h264") {
		t.Fatal("explicit DXGI must bypass WGC")
	}
	virtual := newWindowsDevice("screen:virtual").(*windowsDevice)
	if !PreferWGC(virtual.id, virtual.backend, virtual.outputCodec()) {
		t.Fatal("virtual screen must prefer WGC")
	}
	if err := ConfigureScreenBackend(virtual, "wgc"); err != nil {
		t.Fatal("cannot explicitly select WGC for virtual screen", err)
	}
	if err := ConfigureScreenBackend(newWindowsDevice("camera"), "wgc"); err == nil {
		t.Fatal("accepted camera")
	}
}
