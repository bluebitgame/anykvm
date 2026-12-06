package windowstray

import (
	"encoding/binary"
	"math"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// Draw our own display.2-style mark rather than shipping an Apple system asset.
// The 32-bit DIB includes premultiplied alpha and a DWORD-aligned AND mask.
func displayIconDIB(size int, light bool) []byte {
	stride := ((size + 31) / 32) * 4
	dib := make([]byte, 40+size*size*4+stride*size)
	for offset, value := range map[int]uint32{0: 40, 4: uint32(size), 8: uint32(size * 2)} {
		binary.LittleEndian.PutUint32(dib[offset:], value)
	}
	binary.LittleEndian.PutUint16(dib[12:], 1)
	binary.LittleEndian.PutUint16(dib[14:], 32)
	box := func(x, y, left, top, right, bottom float64) bool {
		return x >= left && x <= right && y >= top && y <= bottom
	}
	frame := func(x, y, left, top, right, bottom float64) bool {
		return box(x, y, left, top, right, bottom) && !box(x, y, left+1.5, top+1.5, right-1.5, bottom-1.5)
	}
	mark := func(x, y float64) bool {
		front := box(x, y, 1, 7, 17, 19)
		rear := frame(x, y, 7, 2, 23, 14) || box(x, y, 18, 14, 19.5, 17) || box(x, y, 17, 16, 22, 17.5)
		return (!front && rear) || frame(x, y, 1, 7, 17, 19) || box(x, y, 8.25, 19, 9.75, 22) || box(x, y, 5, 21, 13, 22.5)
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			coverage := 0
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					if mark((float64(x)+(float64(sx)+.5)/4)*24/float64(size), (float64(y)+(float64(sy)+.5)/4)*24/float64(size)) {
						coverage++
					}
				}
			}
			alpha := byte(math.Round(float64(coverage) * 255 / 16))
			p := 40 + ((size-1-y)*size+x)*4
			if !light {
				dib[p], dib[p+1], dib[p+2] = alpha, alpha, alpha
			}
			dib[p+3] = alpha
			if alpha == 0 {
				dib[40+size*size*4+(size-1-y)*stride+x/8] |= 0x80 >> (x % 8)
			}
		}
	}
	return dib
}

func newDisplayIcon() (uintptr, error) {
	size, _, _ := proc("user32.dll", "GetSystemMetrics").Call(49) // SM_CXSMICON
	// Query Explorer's DPI rather than making the capture process DPI-aware.
	taskbar, _, _ := proc("user32.dll", "FindWindowW").Call(uintptr(unsafe.Pointer(text("Shell_TrayWnd"))), 0)
	if taskbar != 0 {
		dpi, _, _ := proc("user32.dll", "GetDpiForWindow").Call(taskbar)
		if dpi != 0 {
			size, _, _ = proc("user32.dll", "GetSystemMetricsForDpi").Call(49, dpi)
		}
	}
	if size < 16 || size > 256 {
		size = 16
	}
	light := false
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err == nil {
		value, _, queryErr := key.GetIntegerValue("SystemUsesLightTheme")
		light = queryErr == nil && value != 0
		key.Close()
	}
	dib := displayIconDIB(int(size), light)
	icon, _, err := proc("user32.dll", "CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)), 1, 0x30000, size, size, 0)
	if icon == 0 {
		return 0, callError("CreateIconFromResourceEx", err)
	}
	return icon, nil
}

func (m *application) refreshIcon() {
	icon, err := newDisplayIcon()
	if err != nil {
		return
	}
	updated := m.notify
	updated.icon = icon
	ok, _, _ := proc("shell32.dll", "Shell_NotifyIconW").Call(1, uintptr(unsafe.Pointer(&updated))) // NIM_MODIFY
	if ok == 0 {
		proc("user32.dll", "DestroyIcon").Call(icon)
		return
	}
	previous := m.icon
	m.icon, m.notify.icon = icon, icon
	proc("user32.dll", "DestroyIcon").Call(previous)
}
