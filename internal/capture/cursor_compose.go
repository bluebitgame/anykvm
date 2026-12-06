package capture

// ComposeCursor draws in desktop pixels, respecting clipping and the hotspot.
// The caller owns dst; cursor snapshots and the clean desktop remain immutable.
func ComposeCursor(dst []byte, width, height, x, y int, cursor *CursorState) {
	if cursor == nil || cursor.Width < 1 || cursor.Height < 1 || len(dst) != width*height*4 || len(cursor.Image) != cursor.Width*cursor.Height*4 {
		return
	}
	x -= cursor.HotX
	y -= cursor.HotY
	masked := len(cursor.ANDMask) == cursor.Width*cursor.Height
	for cy := max(0, -y); cy < min(cursor.Height, height-y); cy++ {
		for cx := max(0, -x); cx < min(cursor.Width, width-x); cx++ {
			pixel := cy*cursor.Width + cx
			src, off := pixel*4, ((y+cy)*width+x+cx)*4
			alpha := int(cursor.Image[src+3])
			for channel := 0; channel < 3; channel++ {
				color := int(cursor.Image[src+channel])
				if masked {
					dst[off+channel] = dst[off+channel]&cursor.ANDMask[pixel] ^ byte(color)
				} else {
					if !cursor.Premultiplied {
						color = (color*alpha + 127) / 255
					}
					dst[off+channel] = byte(min(255, color+(int(dst[off+channel])*(255-alpha)+127)/255))
				}
			}
		}
	}
}
