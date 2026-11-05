package videoenc

import "sync/atomic"

// Inverted storage preserves the enabled default before application setup.
var lowLatencyEncodingDisabled atomic.Bool

// SetLowLatencyEncoding controls encoder latency tuning on every platform.
// Existing sessions retain their mode; per-stream disable options still apply.
func SetLowLatencyEncoding(enabled bool) {
	lowLatencyEncodingDisabled.Store(!enabled)
}

func LowLatencyEncodingEnabled() bool {
	return !lowLatencyEncodingDisabled.Load()
}

func (o Options) lowLatencyEnabled() bool {
	return LowLatencyEncodingEnabled() && !o.DisableLowLatencyRateControl
}
