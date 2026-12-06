// launcher starts the sibling console executable without allocating a console.
package main

import (
	_ "anykvm/internal/windowsappicon"

	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func main() {
	if err := launch(); err != nil {
		message, _ := syscall.UTF16PtrFromString(fmt.Sprintf("Unable to start AnyKVM:\n%v", err))
		title, _ := syscall.UTF16PtrFromString("AnyKVM")
		syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0,
			uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), 0x10)
		os.Exit(1)
	}
}

func launch() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	command := exec.Command(filepath.Join(filepath.Dir(self), "anykvm.exe"), os.Args[1:]...)
	command.Dir = filepath.Dir(self)
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000, HideWindow: true} // CREATE_NO_WINDOW
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}
