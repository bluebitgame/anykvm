package capture

import (
	"fmt"
	"runtime"
)

type ScreenBackendConfigurer interface{ SetScreenBackend(string) error }

// CanUseWGC identifies screen targets that may need a login-user helper.
// Runtime OS, identity and desktop checks decide whether WGC is available.
func CanUseWGC(source, backend string) bool {
	return IsScreenDevice(source) && (backend == "" || backend == "wgc")
}

// PreferWGC defaults all screen output to WGC, independent of the codec.
// Explicit DXGI bypasses WGC; unavailable WGC falls back at capture startup.
func PreferWGC(source, backend, _ string) bool {
	return CanUseWGC(source, backend)
}

func ValidateScreenBackend(source, backend string) error {
	if IsAutoScreenDevice(source) && (runtime.GOOS != "darwin" || backend != "") {
		return fmt.Errorf("screen:auto requires macOS and the default screen backend")
	}
	if backend == "" {
		return nil
	}
	if backend != "dxgi" && backend != "wgc" {
		return fmt.Errorf("video.backend must be dxgi or wgc")
	}
	if !IsScreenDevice(source) || (IsVirtualScreenDevice(source) && backend != "wgc") {
		return fmt.Errorf("video.backend requires a Windows screen; virtual screens support explicit wgc")
	}
	return nil
}

func ConfigureScreenBackend(device Device, backend string) error {
	if backend == "" {
		return nil
	}
	if configurable, ok := device.(ScreenBackendConfigurer); ok {
		return configurable.SetScreenBackend(backend)
	}
	return fmt.Errorf("video.backend is unsupported by this capture device")
}
