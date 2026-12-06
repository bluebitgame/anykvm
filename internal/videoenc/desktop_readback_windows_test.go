//go:build windows && cgo

package videoenc

import "testing"

func TestDesktopVendorRejectsCPUUpload(t *testing.T) {
	// No native pointer: reject before touching the encoder or uploading pixels.
	e := &vendorEncoder{options: Options{WindowsAdapter: WindowsAdapter{Set: true}}}
	if _, err := e.EncodeOwned(nil, false); err == nil {
		t.Fatal("desktop hardware accepted CPU pixel input")
	}
	if AllowsDesktopReadback(e) {
		t.Fatal("hardware encoder allowed desktop readback")
	}
	mf := &mediaFoundationEncoder{options: e.options}
	if _, err := mf.EncodeOwned(nil, false); err == nil {
		t.Fatal("desktop Media Foundation hardware accepted CPU pixel input")
	}
	if AllowsDesktopReadback(mf) {
		t.Fatal("Media Foundation hardware allowed desktop readback")
	}
}
