//go:build windows && cgo

package gpuconv

import "embed"

// Go does not track C #include dependencies with .inc extensions. Including
// their content in the package inputs prevents stale native objects after an
// implementation-only edit. This filesystem is never used at runtime.
//go:embed *.inc
var nativeIncludeDependencies embed.FS
