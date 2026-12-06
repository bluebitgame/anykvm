//go:build darwin && cgo

package desktop

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices -framework ServiceManagement
#include <stdlib.h>
void anykvm_tray_start(const char *, const char *);
void anykvm_tray_stop(void);
void anykvm_tray_login_state(int);
int anykvm_desktop_permissions(void);
int anykvm_login_status(void);
char *anykvm_login_set(int);
*/
import "C"

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"howett.net/plist"
)

const loginLabel = "com.anykvm.desktop"

func DefaultTray(executable string) bool { return BundleRoot(executable) != "" }
func DefaultConfig(executable string) (string, error) {
	if BundleRoot(executable) == "" {
		return "", nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "AnyKVM")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

func loginPath() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", loginLabel+".plist"), err
}

func loginDefinition(o Options) ([]byte, error) {
	return plist.Marshal(map[string]any{
		"Label":                  loginLabel,
		"ProgramArguments":       append([]string{o.Executable}, o.Arguments()...),
		"WorkingDirectory":       filepath.Dir(o.Config),
		"RunAtLoad":              true,
		"LimitLoadToSessionType": "Aqua",
		"StandardOutPath":        o.LogPath,
		"StandardErrorPath":      o.LogPath,
	}, plist.XMLFormat)
}

func LoginStatus() (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	if BundleRoot(exe) != "" {
		status := C.anykvm_login_status()
		if status < 0 {
			return false, errors.New("Open at Login requires macOS 13 or later")
		}
		return status == 1, nil
	}
	return agentStatus()
}

func agentStatus() (bool, error) {
	path, err := loginPath()
	if err != nil {
		return false, err
	}
	_, err = os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Save only the next-login definition. Never bootstrap a second server or
// supervise/restart a server that the user explicitly quits.
func SetLogin(enabled bool, o Options) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if BundleRoot(exe) == "" {
		return setAgent(enabled, o)
	}
	return updateAppLogin(enabled)
}

func updateAppLogin(enabled bool) error {
	var want C.int
	if enabled {
		want = 1
	}
	message := C.anykvm_login_set(want)
	if message != nil {
		defer C.free(unsafe.Pointer(message))
		return errors.New(C.GoString(message))
	}
	return nil
}

func setAgent(enabled bool, o Options) error {
	path, err := loginPath()
	if err != nil {
		return err
	}
	if !enabled {
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := loginDefinition(o)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".anykvm-desktop-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var trayOptions Options
var trayQuit func()

//export anykvmDesktopAction
func anykvmDesktopAction(action C.int) {
	if action == 0 {
		trayQuit()
		return
	}
	enabled, err := LoginStatus()
	if action == 1 && err == nil {
		err = SetLogin(!enabled, trayOptions)
		enabled = !enabled
	}
	if err != nil {
		log.Printf("desktop startup: %v", err)
		return
	}
	state := 0
	if enabled {
		state = 1
	}
	C.anykvm_tray_login_state(C.int(state))
}

// Run is called on the original main thread; the application's existing
// AppKit/SDL event loop continues to own that thread.
func Run(o Options, run func(<-chan struct{})) error {
	stop := make(chan struct{})
	var once sync.Once
	trayQuit = func() { once.Do(func() { close(stop) }) }
	trayOptions = o
	u, p := C.CString(o.URL), C.CString(o.LogPath)
	defer C.free(unsafe.Pointer(u))
	defer C.free(unsafe.Pointer(p))
	C.anykvm_tray_start(u, p)
	defer C.anykvm_tray_stop()
	if BundleRoot(o.Executable) != "" {
		// Complete the UI before starting capture workers: a modal permission
		// dialog must not strand native display work queued in the default loop.
		state := int(C.anykvm_desktop_permissions())
		log.Printf("AnyKVM: macOS permissions screen_recording=%t accessibility=%t", state&1 != 0, state&2 != 0)
	}
	run(stop)
	return nil
}
