package capture

// Bound native encoder work independently of protocol buffering. HEVC may
// retain two inputs before producing output, so it needs a larger budget than
// low-latency H.264 to keep the asynchronous pipeline moving.
func screenEncoderFrameLimit(codec string) int {
	if codec == "hevc" {
		return 4
	}
	return 2
}
