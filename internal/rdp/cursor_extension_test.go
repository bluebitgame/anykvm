package rdp

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpext"
	"testing"
	"time"
)

type extensionCursorHID struct {
	sourceGamepadHID
	composed bool // protected by gamepadMu
}

func (h *extensionCursorHID) SupportsCursorComposition() bool { return true }
func (h *extensionCursorHID) RequestCursorComposition(enabled bool) error {
	h.gamepadMu.Lock()
	h.composed = enabled
	h.gamepadMu.Unlock()
	return nil
}
func TestExtensionCursorLoopbackAndIndependentFailure(t *testing.T) {
	h := &extensionCursorHID{}
	upstream := pointerRelayUpstream(t, h)
	device, _ := NewSource("rdp://"+upstream.Addr().String(), SourceOptions{Username: "pointer-test", Password: "pointer-password", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
	viewer := device.(*SourceClient)
	viewer.SetHideCursor(false)
	if err := viewer.OpenWithFormat(640, 480, 30); err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	if err := viewer.RequestCursorComposition(true); err != nil {
		t.Fatal(err)
	}
	h.gamepadMu.Lock()
	composed := h.composed
	h.gamepadMu.Unlock()
	if !composed || !viewer.CursorCompositionApplied() {
		t.Fatal("cursor request was not applied")
	}
	// Disable only the gamepad DVC. Cursor requests still complete.
	s := viewer.current()
	if err := s.sendVC(s.dvc, join(sourceDVCHeader(3, gamepadChannel), []byte("invalid"))); err != nil {
		t.Fatal(err)
	}
	if err := viewer.RequestCursorComposition(false); err != nil {
		t.Fatal(err)
	}
	if viewer.CursorCompositionApplied() {
		t.Fatal("cursor release was not acknowledged")
	}
	if err := viewer.RequestCursorComposition(true); err != nil {
		t.Fatal(err)
	}
	if err := viewer.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		h.gamepadMu.Lock()
		composed = h.composed
		h.gamepadMu.Unlock()
		if !composed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cursor override retained after disconnect")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestExtensionCursorFailureDoesNotCloseGamepad(t *testing.T) {
	s := &sourceSession{conn: sourceDiscardConn{}, done: make(chan struct{}), dvcVersion: 2}
	defer close(s.done)
	for _, spec := range []struct {
		id   uint32
		name string
	}{{3, rdpext.GamepadChannelName}, {4, rdpext.CursorChannelName}, {5, rdpext.VideoChannelName}} {
		if err := s.handleSourceDVC(join(sourceDVCHeader(1, spec.id), []byte(spec.name+"\x00"))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.handleSourceDVC(join(sourceDVCHeader(3, 4), []byte("invalid"))); err != nil {
		t.Fatal(err)
	}
	if s.cursorExtension.open || !s.gamepadExtension.open {
		t.Fatal("optional cursor failure crossed channel boundaries")
	}
	if err := s.handleSourceDVC(join(sourceDVCHeader(3, 5), []byte("invalid"))); err != nil {
		t.Fatal(err)
	}
	if s.videoExtension.open || !s.gamepadExtension.open {
		t.Fatal("optional video failure crossed channel boundaries")
	}
	if err := s.handleSourceDVC(join(sourceDVCHeader(3, 3), rdpext.Hello(rdpext.ServerHello, rdpext.Controllers|rdpext.Rumble, 16))); err != nil {
		t.Fatal(err)
	}
	if err := s.sourceExtensionClient(&s.gamepadExtension).SetState(hid.GamepadReport{Index: 15, Connected: true, Buttons: 0xffffffff}); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionNamesArePrivateAndExact(t *testing.T) {
	s := &sourceSession{conn: sourceDiscardConn{}, done: make(chan struct{}), dvcVersion: 2}
	defer close(s.done)
	for _, name := range []string{
		"Microsoft.RdpGamepad", "anykvm.gamepad", "anykvm.cursor", "anykvm.video",
		"GameStream.Gamepad", "gamestream.Cursor", "gamestream.Video",
	} {
		if err := s.handleSourceDVC(join(sourceDVCHeader(1, 30), []byte(name+"\x00"))); err != nil {
			t.Fatal(err)
		}
	}
	if s.gamepadExtension.known || s.cursorExtension.known || s.videoExtension.known {
		t.Fatal("unsupported or differently cased channel accepted")
	}
	for _, channel := range []struct {
		id   uint32
		name string
	}{
		{31, "gamestream.gamepad"}, {32, "gamestream.cursor"}, {33, "gamestream.video"},
	} {
		if err := s.handleSourceDVC(join(sourceDVCHeader(1, channel.id), []byte(channel.name+"\x00"))); err != nil {
			t.Fatal(err)
		}
	}
	if !s.gamepadExtension.known || !s.cursorExtension.known || !s.videoExtension.known {
		t.Fatal("GameStream feature channel not accepted")
	}
}
