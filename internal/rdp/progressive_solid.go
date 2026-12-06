package rdp

type solidFillRect struct {
	rect  bitmapRect
	color uint32
}

// Keep this geometry equivalent to progressive_solid.h. Only changed SolidFill
// leaves participate; inactive/different-color Tiles always interrupt a region.
func mergeSolidTiles(w, h int, read func(int) (uint32, bool)) []solidFillRect {
	if w < 1 || h < 1 || w > 16384 || h > 16384 {
		return nil
	}
	cols, rows := (w+63)/64, (h+63)/64
	const empty, mixed uint32 = 0x01000000, 0x02000000
	colors := make([]uint32, cols*rows)
	active, left, top, right, bottom := 0, cols, rows, 0, 0
	var common uint32
	uniform := true
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			i := y*cols + x
			color, solid := read(i)
			if !solid {
				colors[i] = empty
				continue
			}
			colors[i] = color & 0xffffff
			if active == 0 {
				common = colors[i]
			} else if common != colors[i] {
				uniform = false
			}
			active++
			left = min(left, x)
			top = min(top, y)
			right = max(right, x+1)
			bottom = max(bottom, y+1)
		}
	}
	if active == 0 {
		return nil
	}
	if uniform && active == (right-left)*(bottom-top) {
		x, y := left*64, top*64
		return []solidFillRect{{bitmapRect{x, y, min(right*64, w) - x, min(bottom*64, h) - y}, common | 0xff000000}}
	}
	rects := make([]solidFillRect, 0, active)
	var visit func(int, int, int, int) uint32
	visit = func(x, y, tw, th int) uint32 {
		begin := len(rects)
		color := empty
		if tw == 1 && th == 1 {
			color = colors[y*cols+x]
			if color > 0xffffff {
				return empty
			}
		} else {
			left, top := tw, th
			if tw > 1 {
				left = tw / 2
			}
			if th > 1 {
				top = th / 2
			}
			color = visit(x, y, left, top)
			if tw > 1 && visit(x+left, y, tw-left, top) != color {
				color = mixed
			}
			if th > 1 && visit(x, y+top, left, th-top) != color {
				color = mixed
			}
			if tw > 1 && th > 1 && visit(x+left, y+top, tw-left, th-top) != color {
				color = mixed
			}
			if color > 0xffffff {
				return color
			}
			rects = rects[:begin]
		}
		px, py := x*64, y*64
		rects = append(rects, solidFillRect{bitmapRect{px, py, min(tw*64, w-px), min(th*64, h-py)}, color | 0xff000000})
		return color
	}
	visit(0, 0, cols, rows)
	if len(rects) < 2 {
		return rects
	}
	runs := make([]solidFillRect, 0, active)
	above := make([]int, cols)
	for i := range above {
		above[i] = -1
	}
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; {
			color := colors[y*cols+x]
			if color > 0xffffff {
				x++
				continue
			}
			color |= 0xff000000
			end := x + 1
			for end < cols {
				next := colors[y*cols+end]
				if next > 0xffffff || next|0xff000000 != color {
					break
				}
				end++
			}
			r := bitmapRect{x * 64, y * 64, min(end*64, w) - x*64, min(64, h-y*64)}
			i := above[x]
			if i >= 0 && runs[i].color == color && runs[i].rect.w == r.w && runs[i].rect.y+runs[i].rect.h == r.y {
				runs[i].rect.h += r.h
			} else {
				above[x] = len(runs)
				runs = append(runs, solidFillRect{r, color})
			}
			x = end
		}
	}
	if len(runs) < len(rects) {
		rects, runs = runs, rects
	}
	if len(rects) < 2 {
		return rects
	}
	scratch := runs[:len(rects)]
	for shift := uint(0); shift < 24; shift += 8 {
		var offsets [256]int
		for _, r := range rects {
			offsets[r.color>>shift&255]++
		}
		total := 0
		for i, n := range offsets {
			offsets[i] = total
			total += n
		}
		for _, r := range rects {
			key := r.color >> shift & 255
			scratch[offsets[key]] = r
			offsets[key]++
		}
		rects, scratch = scratch, rects
	}
	out := rects[:0]
	for _, next := range rects {
		if len(out) > 0 {
			last := &out[len(out)-1]
			if last.color == next.color && last.rect.y == next.rect.y && last.rect.h == next.rect.h && last.rect.x+last.rect.w == next.rect.x {
				last.rect.w += next.rect.w
				continue
			}
		}
		out = append(out, next)
	}
	return out
}
