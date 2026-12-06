package capture

import (
	"fmt"
	"golang.org/x/sys/windows"
	"runtime"
	"unsafe"
)

var effectsSPI = windows.NewLazySystemDLL("user32.dll").NewProc("SystemParametersInfoW")

// SPIF_SENDCHANGE broadcasts the temporary session change; deliberately omit
// SPIF_UPDATEINIFILE so the user's persisted preferences remain unchanged.
//
//go:uintptrescapes
func effectSPI(action, ui uint32, pv uintptr, write bool) error {
	flags := uintptr(0)
	if write {
		flags = 2
	}
	ok, _, err := effectsSPI.Call(uintptr(action), uintptr(ui), pv, flags)
	if ok == 0 {
		return fmt.Errorf("SystemParametersInfoW(0x%x): %v", action, err)
	}
	return nil
}
func newDesktopEffects() []desktopEffect {
	var result []desktopEffect
	result = append(result, newTransparencyEffect(desktopUserHive(), transparencyPreferencePath, notifyTransparencyChanged))
	add := func(name string, get, set uint32, target uint32, clearType bool) {
		result = append(result, desktopEffect{name: name, clearType: clearType, target: target,
			get: func() (uint32, error) {
				var v uint32
				err := effectSPI(get, 0, uintptr(unsafe.Pointer(&v)), false)
				runtime.KeepAlive(&v)
				return v, err
			},
			set: func(v uint32) error { return effectSPI(set, 0, uintptr(v), true) },
		})
	}
	// FE_FONTSMOOTHINGSTANDARD retains grayscale antialiasing. Never turn on
	// smoothing when the user had disabled it; only change its type.
	add("ClearType", 0x200a, 0x200b, 1, true)
	add("client area animation", 0x1042, 0x1043, 0, false)
	add("menu animation", 0x1002, 0x1003, 0, false)
	add("combo box animation", 0x1004, 0x1005, 0, false)
	add("list box smooth scrolling", 0x1006, 0x1007, 0, false)
	add("menu fade", 0x1012, 0x1013, 0, false)
	add("selection fade", 0x1014, 0x1015, 0, false)
	add("tooltip animation", 0x1016, 0x1017, 0, false)
	add("tooltip fade", 0x1018, 0x1019, 0, false)
	add("system drop shadow", 0x1024, 0x1025, 0, false)
	type animationInfo struct {
		Size       uint32
		MinAnimate int32
	}
	result = append(result, desktopEffect{name: "window animation", target: 0,
		get: func() (uint32, error) {
			v := animationInfo{Size: 8}
			err := effectSPI(0x48, 8, uintptr(unsafe.Pointer(&v)), false)
			runtime.KeepAlive(&v)
			return uint32(v.MinAnimate), err
		},
		set: func(value uint32) error {
			v := animationInfo{8, int32(value)}
			err := effectSPI(0x49, 8, uintptr(unsafe.Pointer(&v)), true)
			runtime.KeepAlive(&v)
			return err
		},
	})
	return result
}
