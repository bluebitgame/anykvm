package rdp

import "sync/atomic"

// Store the disabled state so standalone servers retain the default-on policy.
var rleDisabled atomic.Bool

// SetRLEEnabled controls optional Planar and ClearCodec residual RLE.
// Mandatory entropy coding in other codecs is unaffected.
func SetRLEEnabled(enabled bool) { rleDisabled.Store(!enabled) }
func RLEEnabled() bool           { return !rleDisabled.Load() }
