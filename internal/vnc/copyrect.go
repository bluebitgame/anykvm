package vnc

import (
	"bytes"
	"encoding/binary"
	"image"

	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/pixelops"
)

type copyRectangle struct{ source, destination image.Rectangle }

func losslessPixelEncoding(enc int32) bool {
	return enc == encRaw || enc == encHextile || enc == encZlib || enc == encZRLE
}

// copyHints maps the retained foreground rectangle to complete output tiles.
// The CPU/GPU analyzer verifies candidate pixels before transmission.
func (c *client) copyHints(state *jpegcodec.DesktopCopyState, frame *frameData, force bool) []gpuconv.SurfaceMove {
	return state.Candidates(frame.damage, int(frame.width), int(frame.height), force)
}

// planCopies validates Copy proposals against the actual viewer baseline.
func (c *client) planCopies(frame *frameData, full bool, enc int32) []copyRectangle {
	d := frame.damage
	if full || !c.hasEncoding(encCopyRect) || d == nil ||
		d.SourceWidth != int(frame.width) || d.SourceHeight != int(frame.height) {
		return nil
	}
	var hints []copyRectangle
	if d.Window != nil {
		for _, m := range c.copyHints(&c.jpegMotion, frame, full) {
			hints = append(hints, copyRectangle{image.Rect(m.SourceX, m.SourceY, m.SourceX+m.Width, m.SourceY+m.Height), image.Rect(m.DestinationX, m.DestinationY, m.DestinationX+m.Width, m.DestinationY+m.Height)})
		}
	}
	bounds := image.Rect(0, 0, int(frame.width), int(frame.height))
	currentJPEG := frame.jpegRegions
	if frame.format == capture.FormatJPEG && currentJPEG == nil && len(hints) != 0 {
		// Desktop IPC carries encoded bytes, not a process-local JPEG view.
		// The temporary parser is used only while the frame lease is held.
		currentJPEG, _ = jpegcodec.ParseRestartJPEG(frame.data)
	}
	var copies []copyRectangle
	for _, move := range hints {
		src, dst := move.source, move.destination
		if src.Empty() || src.Size() != dst.Size() || !src.In(bounds) || !dst.In(bounds) || src == dst {
			continue
		}
		match := false
		if frame.format == capture.FormatJPEG && currentJPEG != nil && c.jpegPrevious != nil {
			match = currentJPEG.EqualMovedRect(c.jpegPrevious.restart, src, dst)
		} else if frame.format == capture.FormatRaw && c.rawCopySafe && losslessPixelEncoding(enc) &&
			c.prevW == int(frame.width) && c.prevH == int(frame.height) && len(c.prevFrame) == int(frame.width)*int(frame.height)*4 && len(frame.data) == len(c.prevFrame) {
			stride := int(frame.width) * 4
			match = pixelops.EqualBGRBlock(c.prevFrame[src.Min.Y*stride+src.Min.X*4:], frame.data[dst.Min.Y*stride+dst.Min.X*4:], stride, src.Dx(), src.Dy())
		}
		if match {
			copies = append(copies, copyRectangle{src, dst})
		}
	}
	// RFB copies read the live viewer: order dependencies before overwriting sources.
	return independentCopies(copies)
}

func independentCopies(copies []copyRectangle) []copyRectangle {
	unsafe := make([]bool, len(copies))
	for i, a := range copies {
		for j := i + 1; j < len(copies); j++ {
			b := copies[j]
			if a.destination.Overlaps(b.destination) {
				unsafe[i], unsafe[j] = true, true
			}
		}
	}
	// A self-overlap has memmove semantics. Cycles have no safe RFB order and
	// fall back to pixels; dropped candidates are never omitted from encoding.
	blocked := make([]int, len(copies))
	dependents := make([][]int, len(copies))
	for i, a := range copies {
		if unsafe[i] {
			continue
		}
		for j, b := range copies {
			if i != j && !unsafe[j] && a.destination.Overlaps(b.source) {
				blocked[i]++
				dependents[j] = append(dependents[j], i)
			}
		}
	}
	var ready []int
	for i := range copies {
		if !unsafe[i] && blocked[i] == 0 {
			ready = append(ready, i)
		}
	}
	var result []copyRectangle
	for head := 0; head < len(ready); head++ {
		i := ready[head]
		result = append(result, copies[i])
		for _, j := range dependents[i] {
			blocked[j]--
			if blocked[j] == 0 {
				ready = append(ready, j)
			}
		}
	}
	return result
}

func copyPixelBaseline(previous []byte, width int, copies []copyRectangle) []byte {
	out := bytes.Clone(previous)
	for _, move := range copies {
		for y := 0; y < move.source.Dy(); y++ {
			src := ((move.source.Min.Y+y)*width + move.source.Min.X) * 4
			dst := ((move.destination.Min.Y+y)*width + move.destination.Min.X) * 4
			// Always read the original baseline, including self-overlapping moves.
			copy(out[dst:dst+move.source.Dx()*4], previous[src:src+move.source.Dx()*4])
		}
	}
	return out
}

func omitCopyDestinations(rects []rectangle, copies []copyRectangle) []rectangle {
	for _, copy := range copies {
		var next []rectangle
		for _, r := range rects {
			region := image.Rect(r.x, r.y, r.x+r.w, r.y+r.h)
			cut := region.Intersect(copy.destination)
			if cut.Empty() {
				next = append(next, r)
				continue
			}
			for _, p := range []image.Rectangle{
				image.Rect(region.Min.X, region.Min.Y, region.Max.X, cut.Min.Y),
				image.Rect(region.Min.X, cut.Max.Y, region.Max.X, region.Max.Y),
				image.Rect(region.Min.X, cut.Min.Y, cut.Min.X, cut.Max.Y),
				image.Rect(cut.Max.X, cut.Min.Y, region.Max.X, cut.Max.Y),
			} {
				if !p.Empty() {
					next = append(next, rectangle{p.Min.X, p.Min.Y, p.Dx(), p.Dy()})
				}
			}
		}
		rects = next
	}
	return rects
}

func writeCopyRectangle(buf pixelWriter, move copyRectangle) {
	var packet [16]byte
	for i, v := range []int{move.destination.Min.X, move.destination.Min.Y, move.destination.Dx(), move.destination.Dy()} {
		binary.BigEndian.PutUint16(packet[i*2:], uint16(v))
	}
	binary.BigEndian.PutUint32(packet[8:], uint32(encCopyRect))
	binary.BigEndian.PutUint16(packet[12:], uint16(move.source.Min.X))
	binary.BigEndian.PutUint16(packet[14:], uint16(move.source.Min.Y))
	buf.Write(packet[:])
}
