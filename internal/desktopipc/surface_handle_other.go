//go:build !windows

package desktopipc

import "fmt"

func duplicateVideoHandle(uint32, uintptr) (uintptr, func(), error) {
	return 0, nil, fmt.Errorf("Windows NT GPU handles are unavailable on this platform")
}
