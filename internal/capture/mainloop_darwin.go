//go:build darwin

package capture

/*
#cgo LDFLAGS: -framework Foundation
#include "mainloop_darwin.h"
void bk_mainloop_appkit_run(void);
*/
import "C"

import (
	"runtime"

	"anykvm/internal/threadqos"
)

// RunWithMainLoop runs a CLI server on a worker while the original OS main
// thread processes AppKit and display notifications. The caller must pin the
// main goroutine to that thread during init, before Go's scheduler can move it.
func RunWithMainLoop(fn func()) {
	runWithMainLoop(fn, false)
}

// RunWithAppKitLoop dispatches native menu events for the desktop shell.
func RunWithAppKitLoop(fn func()) {
	runWithMainLoop(fn, true)
}

func runWithMainLoop(fn func(), appkit bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()
	if C.bk_mainloop_prepare() == 0 {
		panic("macOS event loop requires the OS main thread")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer C.bk_mainloop_stop()
		defer shutdownDeferredClipboardFiles()
		fn()
	}()
	if appkit {
		C.bk_mainloop_appkit_run()
	} else {
		C.bk_mainloop_run()
	}
	<-done
}
