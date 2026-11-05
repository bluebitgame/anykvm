//go:build darwin && cgo

package videoenc

/*
#include "native.h"
*/
import "C"

func platformSupportsCodec(codec string) bool {
	return codec == "hevc" && C.bk_encoder_supports_hevc() != 0
}

func platformSupports444(codec string) bool {
	if codec == "h264" {
		return C.bk_encoder_supports_h264444() != 0
	}
	return codec == "hevc" && C.bk_encoder_supports_hevc444() != 0
}
