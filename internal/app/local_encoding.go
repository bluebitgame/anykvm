package app

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/rdp"
	"anykvm/internal/videoenc"
)

func configureLocalEncoding(cfg Config) {
	videoenc.SetQSVOptions(cfg.QSV)
	rdp.SetRLEEnabled(cfg.RDP.RLE)
	gpuconv.SetCPUPreprocessingEnabled(cfg.CPUGPUPreprocessing)
	gpuconv.SetJPEGEncodingEnabled(cfg.GPUJPEGEncoding)
	gpuconv.SetProgressiveEncodingEnabled(cfg.GPUProgressiveEncoding)
	gpuconv.SetProgressiveReduceExtrapolateEnabled(cfg.GPUProgressiveReduceExtrapolate)
	videoenc.SetLowLatencyEncoding(cfg.LowLatencyEncoding)
	videoenc.SetYUV444Encoding(cfg.YUV444)
}

func applyLocalEncoding(previous, next Config) []string {
	var applied []string
	if previous.QSV != next.QSV {
		videoenc.SetQSVOptions(next.QSV)
		applied = append(applied, "QSV quality (new encoder sessions; reconnect to apply)")
	}
	if previous.RDP.RLE != next.RDP.RLE {
		rdp.SetRLEEnabled(next.RDP.RLE)
		applied = append(applied, "RDP RLE")
	}
	if previous.CPUGPUPreprocessing != next.CPUGPUPreprocessing {
		gpuconv.SetCPUPreprocessingEnabled(next.CPUGPUPreprocessing)
		applied = append(applied, "GPU preprocessing (new sessions; reconnect to apply)")
	}
	if previous.YUV444 != next.YUV444 {
		videoenc.SetYUV444Encoding(next.YUV444)
		applied = append(applied, "YUV444 (new sessions; reconnect to apply)")
	}
	if previous.GPUJPEGEncoding != next.GPUJPEGEncoding {
		gpuconv.SetJPEGEncodingEnabled(next.GPUJPEGEncoding)
		applied = append(applied, "GPU JPEG")
	}
	if previous.GPUProgressiveEncoding != next.GPUProgressiveEncoding {
		gpuconv.SetProgressiveEncodingEnabled(next.GPUProgressiveEncoding)
		applied = append(applied, "GPU RemoteFX Progressive (new sessions; reconnect to apply)")
	}

	if previous.GPUProgressiveReduceExtrapolate != next.GPUProgressiveReduceExtrapolate {
		gpuconv.SetProgressiveReduceExtrapolateEnabled(next.GPUProgressiveReduceExtrapolate)
		applied = append(applied, "RemoteFX Reduce-Extrapolate (GPU compute; new sessions; reconnect to apply)")
	}
	if previous.LowLatencyEncoding != next.LowLatencyEncoding {
		videoenc.SetLowLatencyEncoding(next.LowLatencyEncoding)
		applied = append(applied, "Low latency (new encoder sessions; reconnect to apply)")
	}
	return applied
}
