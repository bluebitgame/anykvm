package videoenc

import "sync/atomic"

var yuv444EncodingEnabled atomic.Bool

// SetYUV444Encoding enables 4:4:4 negotiation for future sessions where supported.
// Existing sessions retain their negotiated chroma format.
func SetYUV444Encoding(enabled bool) { yuv444EncodingEnabled.Store(enabled) }
func YUV444EncodingEnabled() bool    { return yuv444EncodingEnabled.Load() }
