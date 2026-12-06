package gamestream

import (
	"image"
	"image/color"
	"strings"
)

// Reuse the embedded bitmap fonts when native font rendering is unavailable.
func drawBitmapCoverTitle(img *image.RGBA, title string, bounds image.Rectangle) {
	font := coverFonts()[len(coverFonts())-1]
	scale := 3
	wrap := func(columns int) [][]rune {
		var lines [][]rune
		var line []rune
		for _, word := range strings.Fields(title) {
			runes := []rune(word)
			if len(line) > 0 && len(line)+1+len(runes) > columns {
				lines, line = append(lines, line), nil
			}
			if len(line) > 0 {
				line = append(line, ' ')
			}
			for _, r := range runes {
				if len(line) == columns {
					lines, line = append(lines, line), nil
				}
				line = append(line, r)
			}
		}
		if len(line) > 0 {
			lines = append(lines, line)
		}
		return lines
	}
	lines := wrap(max(1, bounds.Dx()/(font.width*scale)))
	for scale > 1 && len(lines)*(font.height+4)*scale > bounds.Dy() {
		scale--
		lines = wrap(max(1, bounds.Dx()/(font.width*scale)))
	}
	lineHeight := (font.height + 4) * scale
	if limit := bounds.Dy() / lineHeight; len(lines) > limit {
		lines = lines[:limit]
		if limit > 0 && len(lines[limit-1]) >= 3 {
			copy(lines[limit-1][len(lines[limit-1])-3:], []rune("..."))
		}
	}
	y := bounds.Min.Y + (bounds.Dy()-len(lines)*lineHeight)/2
	for _, line := range lines {
		x := bounds.Min.X + (bounds.Dx()-len(line)*font.width*scale)/2
		for _, r := range line {
			glyph, ok := font.glyphs[r]
			if !ok {
				glyph = font.glyphs['?']
			}
			for gy, bits := range glyph {
				for gx := 0; gx < font.width; gx++ {
					if bits&(1<<gx) == 0 {
						continue
					}
					for dy := 0; dy < scale; dy++ {
						for dx := 0; dx < scale; dx++ {
							img.SetRGBA(x+gx*scale+dx, y+gy*scale+dy, color.RGBA{238, 238, 236, 255})
						}
					}
				}
			}
			x += font.width * scale
		}
		y += lineHeight
	}
}
