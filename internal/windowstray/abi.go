//go:build windows

package windowstray

// Win64 layouts shared by amd64/arm64. Hidden top-level windows receive
// TaskbarCreated broadcasts, unlike message-only windows.
type windowClass struct {
	size, style                        uint32
	procedure                          uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	smallIcon                          uintptr
}
type point struct{ x, y int32 }
type message struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	position       point
	private        uint32
}
type notifyIcon struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	guid                [16]byte
	balloonIcon         uintptr
}
