package windowstray

import (
	"fmt"
	"syscall"
	"unsafe"
)

const loginKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const loginValue = "AnyKVM"

func LoginRegistered() (bool, error) {
	if err := load(); err != nil {
		return false, err
	}
	var key syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, text(loginKey), 0, syscall.KEY_QUERY_VALUE, &key)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer syscall.RegCloseKey(key)
	var kind, size uint32
	err = syscall.RegQueryValueEx(key, text(loginValue), nil, &kind, nil, &size)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return size > 2, nil
}
func SetLogin(enabled bool, command string) error {
	if err := load(); err != nil {
		return err
	}
	var key syscall.Handle
	if !enabled {
		err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, text(loginKey), 0, syscall.KEY_SET_VALUE, &key)
		if err == syscall.ERROR_FILE_NOT_FOUND {
			return nil
		}
		if err != nil {
			return err
		}
		defer syscall.RegCloseKey(key)
		code, _, _ := proc("advapi32.dll", "RegDeleteValueW").Call(uintptr(key), uintptr(unsafe.Pointer(text(loginValue))))
		if code != 0 && code != uintptr(syscall.ERROR_FILE_NOT_FOUND) {
			return syscall.Errno(code)
		}
		return nil
	}
	if command == "" {
		return fmt.Errorf("Login command unavailable")
	}
	code, _, _ := proc("advapi32.dll", "RegCreateKeyExW").Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(text(loginKey))), 0, 0, 0, syscall.KEY_SET_VALUE, 0, uintptr(unsafe.Pointer(&key)), 0)
	if code != 0 {
		return syscall.Errno(code)
	}
	defer syscall.RegCloseKey(key)
	value, err := syscall.UTF16FromString(command)
	if err != nil {
		return err
	}
	code, _, _ = proc("advapi32.dll", "RegSetValueExW").Call(uintptr(key), uintptr(unsafe.Pointer(text(loginValue))), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)*2))
	if code != 0 {
		return syscall.Errno(code)
	}
	return nil
}
