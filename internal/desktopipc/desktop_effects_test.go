package desktopipc

import (
	"anykvm/internal/capture"
	"testing"
)

func TestDesktopEffectsForwardedAtOpen(t *testing.T) {
	original := capture.WindowsDesktopEffects()
	defer capture.SetWindowsDesktopEffects(original.DisableClearType, original.ReduceVisualEffects)
	d := (&Broker{}).Device("screen:virtual")
	for _, v := range []bool{true, false} {
		capture.SetWindowsDesktopEffects(v, !v)
		if err := d.OpenWithFormat(0, 0, 30); err != nil {
			t.Fatal(err)
		}
		if d.options.DesktopEffects != (capture.DesktopEffectsOptions{DisableClearType: v, ReduceVisualEffects: !v}) {
			t.Fatal("desktop worker options did not snapshot current policy")
		}
	}
	// No RPC was issued: capture opens lazily on the first frame request.
	close(d.stop)
	d.stop = nil
}
