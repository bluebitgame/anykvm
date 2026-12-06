package desktopipc

import (
	"reflect"
	"testing"
)

func TestCaptureHelperHasNoInputClipboardOrAudioRPC(t *testing.T) {
	typeOf := reflect.TypeOf(NewCaptureWorker())
	allowed := map[string]bool{"Video": true, "CloseVideo": true, "Keyframe": true, "ReleaseVideoSurface": true, "Close": true}
	for i := 0; i < typeOf.NumMethod(); i++ {
		if !allowed[typeOf.Method(i).Name] {
			t.Fatalf("capture helper exposes %s", typeOf.Method(i).Name)
		}
	}
	var reply VideoReply
	if err := NewCaptureWorker().Video(VideoOptions{Source: "screen:0", Backend: "dxgi"}, &reply); err == nil {
		t.Fatal("capture helper accepted DXGI")
	}
	if err := NewCaptureWorker().Video(VideoOptions{Source: "screen:virtual", Backend: "wgc"}, &reply); err == nil {
		t.Fatal("capture helper accepted virtual display")
	}
}
