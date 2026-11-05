package capture

import (
	"runtime"
	"strings"
	"testing"
)

func TestVirtualScreenSelection(t *testing.T) {
	if !IsScreenDevice("screen:virtual") || !IsVirtualScreenDevice("screen:virtual") {
		t.Fatal("virtual desktop must use the local screen capture/input path")
	}
	if IsVirtualScreenDevice("screen:0") {
		t.Fatal("physical display selected as a virtual desktop")
	}
	if w, h := ScreenSize("screen:virtual"); w != 1920 || h != 1080 {
		t.Fatalf("virtual desktop discovery size=%dx%d", w, h)
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		err := NewDevice("screen:virtual").Open()
		if err == nil || !strings.Contains(err.Error(), "requires macOS") {
			t.Fatalf("unsupported virtual desktop must fail without capturing screen:0: %v", err)
		}
	}
}
