//go:build windows && cgo

package hid

/*
#cgo LDFLAGS: -luser32
#include <windows.h>
#include <wchar.h>
static int anykvm_input_key(unsigned short scan, int up) {
 INPUT input = {0}; input.type = INPUT_KEYBOARD;
 if(scan == 0x200) {
  input.ki.wVk = VK_PAUSE; input.ki.dwFlags = up ? KEYEVENTF_KEYUP : 0;
  return SendInput(1, &input, sizeof(input)) == 1;
 }
 input.ki.wScan = scan & 0xff;
 input.ki.dwFlags = KEYEVENTF_SCANCODE | (scan & 0x100 ? KEYEVENTF_EXTENDEDKEY : 0) | (up ? KEYEVENTF_KEYUP : 0);
 return SendInput(1, &input, sizeof(input)) == 1;
}
static int anykvm_input_text(unsigned short unit) {
 INPUT input[2] = {0};
 input[0].type = input[1].type = INPUT_KEYBOARD;
 input[0].ki.wScan = input[1].ki.wScan = unit;
 input[0].ki.dwFlags = KEYEVENTF_UNICODE;
 input[1].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
 return SendInput(2, input, sizeof(INPUT)) == 2;
}
static int anykvm_input_mouse(int x, int y, DWORD flags, int data) {
 INPUT input = {0}; input.type = INPUT_MOUSE;
 input.mi.dx = x; input.mi.dy = y; input.mi.dwFlags = flags; input.mi.mouseData = data;
 return SendInput(1, &input, sizeof(input)) == 1;
}
typedef struct {
 unsigned int id;
 int valid, left, top, width, height, x, y, w, h;
} anykvm_input_geometry;
static int anykvm_input_display_mouse(unsigned int id, int x, int y, anykvm_input_geometry *g) {
 WCHAR name[CCHDEVICENAME];
 swprintf(name, CCHDEVICENAME, L"\\\\.\\DISPLAY%u", id);
 typedef DPI_AWARENESS_CONTEXT (WINAPI *set_thread_dpi_fn)(DPI_AWARENESS_CONTEXT);
 set_thread_dpi_fn set_thread_dpi = (set_thread_dpi_fn)GetProcAddress(GetModuleHandleW(L"user32.dll"), "SetThreadDpiAwarenessContext");
 DPI_AWARENESS_CONTEXT previous = set_thread_dpi ? set_thread_dpi(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2) : NULL;
 int left = GetSystemMetrics(SM_XVIRTUALSCREEN), top = GetSystemMetrics(SM_YVIRTUALSCREEN);
 int width = GetSystemMetrics(SM_CXVIRTUALSCREEN), height = GetSystemMetrics(SM_CYVIRTUALSCREEN);
 // Virtual desktop configuration invalidates this cache through SetDisplayID,
 // including same-ID resize. Global bounds detect monitor/topology changes.
 if (!g->valid || g->id != id || g->left != left || g->top != top || g->width != width || g->height != height) {
  DEVMODEW mode = {0}; mode.dmSize = sizeof(mode); g->valid = 0;
  if (!EnumDisplaySettingsExW(name, ENUM_CURRENT_SETTINGS, &mode, 0) ||
      width < 2 || height < 2 || !mode.dmPelsWidth || !mode.dmPelsHeight) {
   if (previous) set_thread_dpi(previous);
   return 0;
  }
  *g = (anykvm_input_geometry){id,1,left,top,width,height,mode.dmPosition.x,mode.dmPosition.y,mode.dmPelsWidth,mode.dmPelsHeight};
 }
 if (previous) set_thread_dpi(previous);
 int px = g->x + (int)((long long)x * (g->w - 1) / 32767);
 int py = g->y + (int)((long long)y * (g->h - 1) / 32767);
 return anykvm_input_mouse((int)((long long)(px - left) * 65535 / (width - 1)),
   (int)((long long)(py - top) * 65535 / (height - 1)),
   MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK, 0);
}
*/
import "C"
import (
	"fmt"
	"sync"
	"unicode/utf16"
)

type localWindowsHID struct {
	mu        sync.Mutex
	keys      map[uint8]bool
	buttons   map[int]bool
	closed    bool
	displayID uint32
	geometry  C.anykvm_input_geometry
	pointer   windowsPointer
}

func openLocal() (hidi, error) {
	return &localWindowsHID{keys: make(map[uint8]bool), buttons: make(map[int]bool)}, nil
}
func inputResult(ok C.int) error {
	if ok == 0 {
		return fmt.Errorf("Windows SendInput failed (check target process integrity level)")
	}
	return nil
}
func (d *localWindowsHID) key(code uint8, up bool) error {
	scan := windowsScanCode(code)
	if scan == 0 {
		return fmt.Errorf("unsupported HID key 0x%02x", code)
	}
	release := 0
	if up {
		release = 1
	}
	if err := inputResult(C.anykvm_input_key(C.ushort(scan), C.int(release))); err != nil {
		return err
	}
	if up {
		delete(d.keys, code)
	} else {
		d.keys[code] = true
	}
	return nil
}
func (d *localWindowsHID) KeyDown(code uint8) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("Windows input closed")
	}
	return d.key(code, false)
}
func (d *localWindowsHID) KeyRelease(code uint8) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("Windows input closed")
	}
	return d.key(code, true)
}
func (d *localWindowsHID) SendText(text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("Windows input closed")
	}
	for _, unit := range utf16.Encode([]rune(text)) {
		if err := inputResult(C.anykvm_input_text(C.ushort(unit))); err != nil {
			return err
		}
	}
	return nil
}
func (d *localWindowsHID) KeyUp() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for code := range d.keys {
		if err := d.key(code, true); err != nil {
			return err
		}
	}
	return nil
}
func (d *localWindowsHID) mouse(x, y int, flags uint32, data int) error {
	if d.closed {
		return fmt.Errorf("Windows input closed")
	}
	return inputResult(C.anykvm_input_mouse(C.int(x), C.int(y), C.DWORD(flags), C.int(data)))
}
func (d *localWindowsHID) MouseMove(x, y int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.displayID != 0 {
		if d.closed {
			return fmt.Errorf("Windows input closed")
		}
		return inputResult(C.anykvm_input_display_mouse(C.uint(d.displayID), C.int(min(max(x, 0), 32767)), C.int(min(max(y, 0), 32767)), &d.geometry))
	}
	return d.mouse(min(max(x, 0), 32767)*65535/32767, min(max(y, 0), 32767)*65535/32767, 0x8000|0x4000|1, 0)
}

func (d *localWindowsHID) SetDisplayID(id uint32) {
	d.mu.Lock()
	if d.displayID != id {
		_ = d.resetPointer(CapPointer)
	}
	d.displayID = id
	d.geometry = C.anykvm_input_geometry{}
	d.mu.Unlock()
}
func (d *localWindowsHID) MouseMoveRel(x, y int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.mouse(x, y, 1, 0)
}

var windowsButtonFlags = map[int][2]uint32{1: {2, 4}, 2: {8, 16}, 3: {32, 64}, 4: {0x80, 0x100}, 5: {0x80, 0x100}}

func (d *localWindowsHID) button(button int, down bool) error {
	flags, ok := windowsButtonFlags[button]
	if !ok {
		return fmt.Errorf("unsupported mouse button %d", button)
	}
	index := 1
	if down {
		index = 0
	}
	data := 0
	if button >= 4 {
		data = button - 3
	}
	if err := d.mouse(0, 0, flags[index], data); err != nil {
		return err
	}
	if down {
		d.buttons[button] = true
	} else {
		delete(d.buttons, button)
	}
	return nil
}
func (d *localWindowsHID) MouseButton(button int, down bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.button(button, down)
}
func (d *localWindowsHID) MouseWheel(delta int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.mouse(0, 0, 0x800, delta*120)
}
func (d *localWindowsHID) MouseScroll(x, y int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if y != 0 {
		if err := d.mouse(0, 0, 0x800, y); err != nil {
			return err
		}
	}
	if x != 0 {
		return d.mouse(0, 0, 0x1000, x)
	}
	return nil
}
func (d *localWindowsHID) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	var first error
	first = d.resetPointer(CapPointer)
	for code := range d.keys {
		if err := d.key(code, true); first == nil {
			first = err
		}
	}
	for button := range d.buttons {
		if err := d.button(button, false); first == nil {
			first = err
		}
	}
	d.closed = true
	return first
}
