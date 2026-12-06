package capture

import "time"

// Native clocks are compared in their own domains; only the measured age is
// translated to Go's clock. Unknown acquisition times stay unknown.
func audioCapturedAt(now time.Time, age100ns uint64) time.Time {
	if age100ns == ^uint64(0) || age100ns > uint64((1<<63-1)/100) {
		return time.Time{}
	}
	return now.Add(-time.Duration(age100ns) * 100)
}
