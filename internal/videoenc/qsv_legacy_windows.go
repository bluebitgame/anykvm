//go:build windows && cgo

package videoenc

/*
#include "vendor_windows.h"
*/
import "C"

import "fmt"

func legacyQSVInteropProbe() (string, error) {
	var report [2048]C.char
	result := C.bk_qsv_legacy_interop_probe(&report[0], C.size_t(len(report)))
	text := C.GoString(&report[0])
	if result < 0 {
		return text, fmt.Errorf("%s", text)
	}
	return text, nil
}
