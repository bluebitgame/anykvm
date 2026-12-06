//go:build !windows

package gamestream

import "image"

func drawMachineCoverTitle(img *image.RGBA, title string, bounds image.Rectangle) {
	drawBitmapCoverTitle(img, title, bounds)
}
