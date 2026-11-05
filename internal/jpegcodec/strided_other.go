//go:build ffmpeg || !cgo || (!darwin && !linux && !windows)

package jpegcodec

import "anykvm/internal/framebuf"

func encodeBGRAStridedOwned(pixels []byte, width, height, stride, quality int) (*framebuf.Buffer, error) {
	return encodeBGRAOwned(packBGRARows(pixels, width, height, stride), width, height, quality)
}
