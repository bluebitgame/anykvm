package desktopipc

import (
	"fmt"
	"golang.org/x/sys/windows"
)

func duplicateVideoHandle(pid uint32, raw uintptr) (uintptr, func(), error) {
	process, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, pid)
	if err != nil {
		return 0, nil, fmt.Errorf("open supervised GPU producer: %w", err)
	}
	defer windows.CloseHandle(process)
	var copied windows.Handle
	err = windows.DuplicateHandle(process, windows.Handle(raw), windows.CurrentProcess(), &copied, 0, false, windows.DUPLICATE_SAME_ACCESS)
	if err != nil {
		return 0, nil, fmt.Errorf("duplicate GPU snapshot NT handle: %w", err)
	}
	return uintptr(copied), func() { windows.CloseHandle(copied) }, nil
}
