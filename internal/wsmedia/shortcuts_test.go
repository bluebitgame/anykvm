package wsmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type shortcutHID struct {
	fakeHID
	held                             [256]bool
	events                           []string
	menu                             bool
	letterWithControl, letterWithGUI bool
}

func (h *shortcutHID) KeyDown(key uint8) error {
	h.events = append(h.events, fmt.Sprintf("+%02x", key))
	h.held[key] = true
	if key < 0xe0 {
		h.letterWithControl = h.held[0xe0] || h.held[0xe4]
		h.letterWithGUI = h.held[0xe3] || h.held[0xe7]
	}
	return nil
}
func (h *shortcutHID) KeyRelease(key uint8) error {
	h.events = append(h.events, fmt.Sprintf("-%02x", key))
	if (key == 0xe3 || key == 0xe7) && h.held[key] && !h.held[0xe0] && !h.held[0xe4] {
		h.menu = true
	}
	h.held[key] = false
	return nil
}

func browserKey(s *Server, c *wsClient, down bool, code string) {
	packet := append([]byte{msgInputKeyboard, 0}, []byte(code)...)
	if down {
		packet[1] = 1
	}
	s.handleInput(c, packet)
}

func TestBrowserAppleShortcutPolicy(t *testing.T) {
	for _, ua := range []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7) AppleWebKit/605.1.15 Version/18.0 Safari/605.1.15",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0.0.0 Safari/537.36",
		"Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X)",
	} {
		for _, host := range []string{"windows", "linux", "darwin", "unknown"} {
			for _, enabled := range []bool{true, false} {
				want := enabled && (host == "windows" || host == "linux")
				if useBrowserAppleShortcuts(ua, enabled, host) != want {
					t.Fatalf("host=%s enabled=%t UA=%q", host, enabled, ua)
				}
			}
		}
	}
	for _, ua := range []string{"", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "Mozilla/5.0 (X11; Linux x86_64)", "Mozilla/5.0 (Linux; Android 15)"} {
		if useBrowserAppleShortcuts(ua, true, "windows") {
			t.Fatalf("mapped non-Apple UA %q", ua)
		}
	}
}

func TestBrowserAppleShortcutWhitelistAndOrdering(t *testing.T) {
	for _, code := range []string{"KeyC", "KeyX", "KeyV", "KeyA", "KeyZ", "KeyF", "KeyW", "Equal", "Minus"} {
		for _, cmd := range []string{"MetaLeft", "MetaRight"} {
			for _, shift := range []bool{false, true} {
				for _, cmdFirst := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/shift=%t/cmd-first=%t", code, cmd, shift, cmdFirst), func(t *testing.T) {
						h := &shortcutHID{}
						s := &Server{cfg: Config{HID: h}}
						c := &wsClient{shortcuts: &browserAppleShortcuts{}}
						if shift {
							browserKey(s, c, true, "ShiftLeft")
						}
						browserKey(s, c, true, cmd)
						browserKey(s, c, true, code)
						if !h.letterWithControl || h.letterWithGUI {
							t.Fatalf("wrong chord: %v", h.events)
						}
						if h.held[0xe1] != shift {
							t.Fatal("Shift changed during mapped chord")
						}
						n := len(h.events)
						browserKey(s, c, true, code)
						if len(h.events) != n {
							t.Fatal("repeat was injected twice")
						}
						if cmdFirst {
							browserKey(s, c, false, cmd)
						}
						browserKey(s, c, false, code)
						if !cmdFirst {
							browserKey(s, c, false, cmd)
						}
						if shift {
							browserKey(s, c, false, "ShiftLeft")
						}
						if h.menu || h.held != [256]bool{} {
							t.Fatalf("menu or stuck key: %v", h.events)
						}
					})
				}
			}
		}
	}
}

func TestBrowserAppleShortcutNativeAndCleanup(t *testing.T) {
	for _, ctrl := range []string{"ControlLeft", "ControlRight"} {
		h := &shortcutHID{}
		s := &Server{cfg: Config{HID: h}}
		c := &wsClient{shortcuts: &browserAppleShortcuts{}}
		browserKey(s, c, true, ctrl)
		browserKey(s, c, true, "KeyC")
		if !h.letterWithControl || h.letterWithGUI {
			t.Fatal("native Control chord changed")
		}
		s.releaseAll(c)
	}
	for _, code := range []string{"KeyS", "KeyO", "KeyP", "KeyN", "KeyT", "KeyR", "Digit0", "KeyQ", "KeyH", "KeyM", "Tab", "Space"} {
		h := &shortcutHID{}
		s := &Server{cfg: Config{HID: h}}
		c := &wsClient{shortcuts: &browserAppleShortcuts{}}
		browserKey(s, c, true, "MetaLeft")
		browserKey(s, c, true, code)
		if h.letterWithControl || !h.letterWithGUI {
			t.Fatalf("changed native %s: %v", code, h.events)
		}
		s.releaseAll(c)
		if h.held != [256]bool{} {
			t.Fatal("native cleanup left keys held")
		}
	}
	for _, extra := range []string{"ControlLeft", "ControlRight", "AltLeft", "AltRight"} {
		h := &shortcutHID{}
		s := &Server{cfg: Config{HID: h}}
		c := &wsClient{shortcuts: &browserAppleShortcuts{}}
		browserKey(s, c, true, extra)
		browserKey(s, c, true, "MetaLeft")
		browserKey(s, c, true, "KeyC")
		if !h.letterWithGUI {
			t.Fatalf("changed mixed %s chord", extra)
		}
		s.releaseAll(c)
		if h.held != [256]bool{} {
			t.Fatal("mixed cleanup left keys held")
		}
	}
	h := &shortcutHID{}
	s := &Server{cfg: Config{HID: h}}
	c := &wsClient{shortcuts: &browserAppleShortcuts{}}
	browserKey(s, c, true, "MetaLeft")
	browserKey(s, c, true, "KeyC")
	browserKey(s, c, false, "KeyC")
	s.handlePointer(c, []byte{msgInputMouseRelative, 0, 0, 0, 0, 0})
	if h.held[0xe3] {
		t.Fatal("mere mouse motion restored consumed Command")
	}
	s.handlePointer(c, []byte{msgInputMouseRelative, 1, 0, 0, 0, 0})
	if !h.held[0xe3] || h.held[0xe0] {
		t.Fatal("pointer failed to restore native Command")
	}
	s.releaseAll(c)
	if h.held != [256]bool{} || c.pressed != nil {
		t.Fatal("disconnect left keys held")
	}
	// A disabled/unidentified connection keeps its native GUI chord.
	h = &shortcutHID{}
	s = &Server{cfg: Config{HID: h}}
	c = &wsClient{}
	browserKey(s, c, true, "MetaLeft")
	browserKey(s, c, true, "KeyC")
	if !h.letterWithGUI || h.letterWithControl {
		t.Fatal("native path was remapped")
	}
}

type faultyShortcutHID struct {
	*shortcutHID
	failDown, failRelease, failGUI bool
}

func (h *faultyShortcutHID) KeyDown(key uint8) error {
	_ = h.shortcutHID.KeyDown(key)
	if h.failDown && key == 0x06 {
		h.failDown = false
		return errors.New("injected key failure")
	}
	return nil
}
func (h *faultyShortcutHID) KeyRelease(key uint8) error {
	if h.failGUI && key == 0xe3 {
		h.failGUI = false
		return errors.New("injected GUI release failure")
	}
	if h.failRelease && key == 0xe0 {
		h.failRelease = false
		return errors.New("injected release failure")
	}
	return h.shortcutHID.KeyRelease(key)
}
func TestBrowserAppleShortcutFailedInjectionCleanup(t *testing.T) {
	h := &faultyShortcutHID{shortcutHID: &shortcutHID{}, failDown: true, failRelease: true}
	s := &Server{cfg: Config{HID: h}}
	c := &wsClient{shortcuts: &browserAppleShortcuts{}}
	browserKey(s, c, true, "MetaLeft")
	browserKey(s, c, true, "KeyC")
	s.releaseAll(c)
	if h.held != [256]bool{} {
		t.Fatal("cleanup retained partially injected/failed-release keys")
	}
}

func TestBrowserAppleShortcutFailedGUIReleaseKeepsControl(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		h := &faultyShortcutHID{shortcutHID: &shortcutHID{}, failGUI: true}
		s := &Server{cfg: Config{HID: h}}
		c := &wsClient{shortcuts: &browserAppleShortcuts{}}
		browserKey(s, c, true, "MetaLeft")
		browserKey(s, c, true, "KeyC")
		if !disconnect {
			browserKey(s, c, false, "KeyC")
			browserKey(s, c, false, "MetaLeft")
		}
		s.releaseAll(c)
		if h.menu || h.held != [256]bool{} {
			t.Fatalf("GUI retry lost Control: %v", h.events)
		}
	}
}

func TestBrowserAppleShortcutConnectionPolicy(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		s := NewServer(Config{DisableAutoShortcutMapping: disabled})
		handler, err := s.Handler()
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(handler)
		for _, ua := range []string{"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7)", "Mozilla/5.0 (Windows NT 10.0)", ""} {
			header := http.Header{"User-Agent": []string{ua}}
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", header)
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, data, err := conn.ReadMessage()
			_ = conn.Close()
			if err != nil || len(data) == 0 || data[0] != msgMetadata {
				t.Fatalf("metadata: %v", err)
			}
			var meta metadata
			if err := json.Unmarshal(data[1:], &meta); err != nil {
				t.Fatal(err)
			}
			want := useBrowserAppleShortcuts(ua, !disabled, runtime.GOOS)
			if meta.AutoShortcutMapping == nil || *meta.AutoShortcutMapping != want {
				t.Fatalf("disabled=%t ua=%q policy mismatch", disabled, ua)
			}
		}
		s.Close()
		server.Close()
	}
}
