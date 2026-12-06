//go:build windows && cgo

package rdp

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"anykvm/internal/capture"
	"golang.org/x/sys/windows"
	"gopkg.in/yaml.v3"
)

// This opt-in test controls a temporary window through the installed service.
// Credentials are read in memory from its existing configuration, never logged.
func TestInstalledWindowsServiceCursor(t *testing.T) {
	configPath := os.Getenv("ANYKVM_SERVICE_CURSOR_CONFIG")
	if configPath == "" {
		t.Skip("requires explicit installed-service test configuration")
	}
	requirePhysicalCursorDesktop(t)
	fixturePath := os.Getenv("ANYKVM_SERVICE_CURSOR_FIXTURE")
	fixture := exec.Command(fixturePath)
	output, err := fixture.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = fixture.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fixture.Process.Kill(); _ = fixture.Wait() }()
	var x, y, sw, sh int
	if _, err = fmt.Fscan(bufio.NewReader(output), &x, &y, &sw, &sh); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		RDP struct{ Addr, Username, Password string }
	}
	if err = yaml.Unmarshal(raw, &config); err != nil {
		t.Fatal("cannot parse service configuration")
	}
	expectedAddr := os.Getenv("ANYKVM_TEST_SERVICE_RDP_ADDR")
	if config.RDP.Addr == "" || (expectedAddr != "" && config.RDP.Addr != expectedAddr) {
		t.Fatal("unexpected service endpoint")
	}
	native := capture.NewCursorCapture()
	if err = native.Open(); err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	getPosition := windows.NewLazySystemDLL("user32.dll").NewProc("GetCursorPos")
	for _, scenario := range []struct {
		name   string
		codecs []uint16
		wgc    bool
	}{
		{"progressive-dxgi", []uint16{uint16(codecProgressive)}, false},
		{"h264-wgc", []uint16{uint16(codecAVC420)}, true},
		{"planar-dxgi", []uint16{uint16(codecPlanar), uint16(codecClear)}, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var baseline [3][]byte
			for _, factor := range []int{1, 2} {
				t.Run(fmt.Sprintf("requested-%dx", factor), func(t *testing.T) {
					conn, err := net.DialTimeout("tcp", config.RDP.Addr, 5*time.Second)
					if err != nil {
						t.Fatal(err)
					}
					s := &sourceSession{conn: conn, timeout: 10 * time.Second,
						opts: SourceOptions{Username: config.RDP.Username, InsecureSkipVerify: true},
						done: make(chan struct{}), finished: make(chan struct{}), ready: make(chan struct{}),
						frames: make(chan *capture.Frame, 2), audio: make(chan *sourceAudioBlock, 5),
						surfaces: make(map[uint16]*sourceSurface), vc: make(map[uint16]*sourceFragments),
						width: sw * factor, height: sh * factor,
						graphicsOptions: &capture.RDPGFXOptions{Codecs: scenario.codecs},
						displayRequest:  capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: sw * factor, Height: sh * factor}},
					}
					defer s.conn.Close()
					_ = s.conn.SetDeadline(time.Now().Add(15 * time.Second))
					if err = s.handshake(config.RDP.Addr, config.RDP.Password, sw*factor, sh*factor, 0); err != nil {
						t.Fatal(err)
					}
					if os.Getenv("ANYKVM_SERVICE_COPY_LONG") == "1" {
						_ = s.conn.SetDeadline(time.Time{})
					}
					pointers := make(chan []byte, 64)
					failure := make(chan error, 1)
					go func() { failure <- readServiceCursorPackets(s, pointers) }()
					defer func() { s.stop(nil); <-s.finished }()
					select {
					case <-s.ready:
					case err := <-failure:
						t.Fatal(err)
					case <-time.After(15 * time.Second):
						t.Fatal("service activation timed out")
					}
					// Wait for actual video geometry before sending input.
					select {
					case frame := <-s.frames:
						if os.Getenv("ANYKVM_SERVICE_COPY_LONG") == "1" && (frame.Width != sw*factor || frame.Height != sh*factor) {
							actualWidth, actualHeight := frame.Width, frame.Height
							frame.Release()
							t.Fatalf("Copy probe requires identity geometry: requested=%dx%d actual=%dx%d", sw*factor, sh*factor, actualWidth, actualHeight)
						}
						frame.Release()
					case err := <-failure:
						t.Fatal(err)
					case <-time.After(15 * time.Second):
						t.Fatal("service did not produce a frame")
					}
					drainDone := make(chan struct{})
					go func() {
						defer close(drainDone)
						for {
							select {
							case frame := <-s.frames:
								frame.Release()
							case <-s.done:
								return
							}
						}
					}()
					defer func() { s.stop(nil); <-drainDone }()
					client := &SourceClient{s: s}
					for i, shape := range []string{"arrow", "text", "resize"} {
						px := x + i*200
						if err := client.MouseMove((px*32767+(sw-1)/2)/(sw-1), (y*32767+(sh-1)/2)/(sh-1)); err != nil {
							t.Fatal(err)
						}
						deadline := time.Now().Add(6 * time.Second)
						var want []byte
						var state *capture.CursorState
						var point struct{ X, Y int32 }
						matched := false
						for time.Now().Before(deadline) {
							time.Sleep(80 * time.Millisecond)
							if ok, _, err := getPosition.Call(uintptr(unsafe.Pointer(&point))); ok == 0 {
								t.Fatalf("cannot read pointer on the active physical desktop: %v", err)
							}
							if int(point.X) < px-3 || int(point.X) > px+3 || int(point.Y) < y-3 || int(point.Y) > y+3 {
								continue
							}
							state, err = native.Capture()
							if err != nil {
								t.Fatal(err)
							}
							want, err = scaledCursorPointer(state, false, 32, 1, 1)
							if err != nil {
								t.Fatal(err)
							}
							for len(pointers) > 0 {
								got := <-pointers
								if bytes.Equal(got[18:], want[18:]) {
									matched = true
									break
								}
							}
							if matched {
								break
							}
						}
						if !matched {
							t.Fatalf("%s cursor did not match native state; pointer=%d,%d target=%d,%d", shape, point.X, point.Y, px, y)
						}
						if factor == 1 {
							baseline[i] = bytes.Clone(want[18:])
						} else if !bytes.Equal(baseline[i], want[18:]) {
							t.Fatalf("2x changed %s shape or hotspot", shape)
						}
						if state.Width == 16 && state.Height == 24 {
							t.Fatal("received fallback arrow")
						}
						name := fmt.Sprintf("service-%dx-%s.pointer", factor, shape)
						if dir := os.Getenv("ANYKVM_SERVICE_CURSOR_OUTPUT"); dir != "" {
							if err := os.WriteFile(filepath.Join(dir, name), want, 0600); err != nil {
								t.Fatal(err)
							}
						}
						t.Logf("%s requested=%dx%d native=%dx%d hotspot=%d,%d input=%d,%d verified", shape, sw*factor, sh*factor, state.Width, state.Height, state.HotX, state.HotY, point.X, point.Y)
					}
					if bytes.Equal(baseline[0], baseline[1]) || bytes.Equal(baseline[1], baseline[2]) {
						t.Fatal("system cursor shapes were not distinct")
					}
					if os.Getenv("ANYKVM_SERVICE_CURSOR_MOVE") == "1" {
						probeServiceWindowMove(t, client, native, pointers, sw, sh, scenario.wgc)
					}
				})
			}
		})
	}
}

func probeServiceWindowMove(t *testing.T, client *SourceClient, native capture.CursorCapture, pointers <-chan []byte, sw, sh int, wgc bool) {
	t.Helper()
	user32 := windows.NewLazySystemDLL("user32.dll")
	class := windows.StringToUTF16Ptr("AnyKVMCursorFixture")
	hwnd, _, err := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	type rect struct{ left, top, right, bottom int32 }
	var before, after rect
	if ok, _, err := user32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&before))); ok == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(before.left), uintptr(before.top), 0, 0, 0x15)
	move := func(x, y int) {
		if err := client.MouseMove((x*32767+(sw-1)/2)/(sw-1), (y*32767+(sh-1)/2)/(sh-1)); err != nil {
			t.Fatal(err)
		}
	}
	x, y := int(before.left)+100, int(before.top)+15
	move(x, y)
	time.Sleep(150 * time.Millisecond)
	if err := client.MouseButton(1, true); err != nil {
		t.Fatal(err)
	}
	defer client.MouseButton(1, false)
	defer client.MouseButton(1, false)
	hidden := false
	steps := 12
	if os.Getenv("ANYKVM_SERVICE_COPY_LONG") == "1" {
		steps = 350
	}
	for step := 1; step <= steps; step++ {
		if steps > 12 {
			move(x+int(100*(1-math.Cos(float64(step)*math.Pi/45))), y+int(30*(1-math.Cos(float64(step)*math.Pi/75))))
		} else {
			move(x+step*12, y+step*5)
		}
		time.Sleep(100 * time.Millisecond)
		state, err := native.Capture()
		if err != nil {
			t.Fatal(err)
		}
		wire := "unchanged"
		for len(pointers) > 0 {
			p := <-pointers
			if len(p) >= 22 {
				wire = fmt.Sprintf("kind=%d payload=%d", le.Uint16(p[18:]), len(p)-22)
				if len(p) >= 26 && le.Uint16(p[18:]) == 1 && le.Uint32(p[22:]) == 0 {
					hidden = true
				} else if hidden {
					t.Error("independent pointer became visible during native window movement")
				}
			}
		}
		t.Logf("window move step=%d native=%dx%d hotspot=%d,%d wire=%s", step, state.Width, state.Height, state.HotX, state.HotY, wire)
	}
	if wgc && hidden {
		t.Error("WGC hid the independent pointer during native window movement")
	}
	if !wgc && !hidden {
		t.Error("service did not hide the independent pointer during native window movement")
	}
	if err := client.MouseButton(1, false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	restored := wgc && !hidden
	deadline := time.Now().Add(2 * time.Second)
	for !restored && time.Now().Before(deadline) {
		select {
		case p := <-pointers:
			restored = len(p) >= 22 && (le.Uint16(p[18:]) == 6 || le.Uint16(p[18:]) == 8)
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !restored {
		t.Error("service did not restore the independent pointer after native window movement")
	}
	if ok, _, err := user32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&after))); ok == 0 {
		t.Fatal(err)
	}
	if after.left == before.left && after.top == before.top {
		t.Fatal("remote input did not move the fixture window")
	}
	t.Logf("fixture moved (%d,%d)->(%d,%d); hidden=%t restored=%t", before.left, before.top, after.left, after.top, hidden, restored)
}

func requirePhysicalCursorDesktop(t *testing.T) {
	t.Helper()
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
		t.Fatal(err)
	}
	if session != windows.WTSGetActiveConsoleSessionId() {
		t.Fatal("probe must run in the physical console session, not a separate Windows RDP session")
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	handle, _, err := user32.NewProc("OpenInputDesktop").Call(0, 0, 1)
	if handle == 0 {
		t.Fatalf("cannot inspect physical input desktop: %v", err)
	}
	defer user32.NewProc("CloseDesktop").Call(handle)
	var name [256]uint16
	var size uint32
	ok, _, err := user32.NewProc("GetUserObjectInformationW").Call(handle, 2,
		uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		t.Fatal(err)
	}
	if desktop := windows.UTF16ToString(name[:]); desktop != "Default" {
		t.Fatalf("physical console desktop is %s; the user must unlock it before cursor input tests", desktop)
	}
	t.Logf("physical console session=%d desktop=Default", session)
}

func readServiceCursorPackets(s *sourceSession, pointers chan<- []byte) error {
	defer close(s.finished)
	for {
		p, fast, err := readPacket(s.conn)
		if err != nil {
			return err
		}
		if fast {
			return fmt.Errorf("unexpected fast-path update")
		}
		if len(p) < 10 || p[3] != 0x68 {
			return errProtocol
		}
		ch := be.Uint16(p[6:])
		n, p, err := takePer(p[9:])
		if err != nil || n != len(p) {
			return errProtocol
		}
		if ch == s.channel {
			if len(p) >= 18 && le.Uint16(p[2:])&15 == 7 && p[14] == 27 {
				select {
				case pointers <- bytes.Clone(p):
				default:
				}
			}
			if err = s.handleSourceShare(p); err != nil {
				return err
			}
		} else if ch == s.dvc || ch == s.audioChannel {
			if err = s.handleSourceVC(ch, p); err != nil {
				return err
			}
		}
	}
}
