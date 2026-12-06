package jpegcodec

import (
	"image"

	"anykvm/internal/gpuconv"
)

// DesktopWindow is absolute foreground geometry paired with one image. It is
// retained when queues replace images; window displacements are never merged.
type DesktopWindow struct {
	ID     uint64
	Bounds image.Rectangle
}

// DesktopCopy predicts one destination rectangle from the preceding retained
// image. Consumers must apply residual updates against the predicted result.
type DesktopCopy struct {
	Source, Destination image.Rectangle
}

// AlignDesktopCopyToTiles retains only complete destination tiles. Shift the
// source by the same inset to preserve displacement; source coordinates need
// not align to the destination grid. Call after output scaling and rotation.
func AlignDesktopCopyToTiles(c *DesktopCopy) *DesktopCopy {
	if c == nil || c.Source.Empty() || c.Source.Size() != c.Destination.Size() || c.Destination.Min.X < 0 || c.Destination.Min.Y < 0 {
		return nil
	}
	d := c.Destination
	d.Min.X, d.Min.Y = (d.Min.X+63)/64*64, (d.Min.Y+63)/64*64
	d.Max.X, d.Max.Y = d.Max.X/64*64, d.Max.Y/64*64
	if d.Empty() {
		return nil
	}
	source := image.Rectangle{Min: c.Source.Min.Add(d.Min.Sub(c.Destination.Min))}
	source.Max = source.Min.Add(d.Size())
	return &DesktopCopy{Source: source, Destination: d}
}

// DesktopCopyState belongs to an individual consumer's image baseline.
type DesktopCopyState struct {
	stream, sequence uint64
	width, height    int
	window           DesktopWindow
	valid            bool
}

func (s *DesktopCopyState) Commit(d *DesktopDamage) {
	// Repeated leases refer to the same captured image and may omit geometry.
	if s.valid && d != nil && d.Stream == s.stream && d.Sequence == s.sequence && d.SourceWidth == s.width && d.SourceHeight == s.height {
		return
	}
	*s = DesktopCopyState{}
	if d != nil && d.Stream != 0 && d.Sequence != 0 && d.Window != nil &&
		d.Window.ID != 0 && !d.Window.Bounds.Empty() {
		s.stream, s.sequence = d.Stream, d.Sequence
		s.width, s.height = d.SourceWidth, d.SourceHeight
		s.window, s.valid = *d.Window, true
	}
}

func (s DesktopCopyState) Copy(d *DesktopDamage, width, height int, force bool) *DesktopCopy {
	if force || !s.valid || d == nil || d.Window == nil || d.Window.ID == 0 ||
		d.Stream != s.stream || d.Sequence <= s.sequence ||
		width != s.width || height != s.height ||
		d.SourceWidth != width || d.SourceHeight != height ||
		d.Window.ID != s.window.ID || d.Window.Bounds.Size() != s.window.Bounds.Size() {
		return nil
	}
	delta := d.Window.Bounds.Min.Sub(s.window.Bounds.Min)
	if delta == (image.Point{}) {
		return nil
	}
	canvas := image.Rect(0, 0, width, height)
	source := s.window.Bounds.Intersect(canvas).Intersect(canvas.Sub(delta))
	if source.Empty() {
		return nil
	}
	return &DesktopCopy{Source: source, Destination: source.Add(delta)}
}

func (s DesktopCopyState) Candidates(d *DesktopDamage, width, height int, force bool) []gpuconv.SurfaceMove {
	c := AlignDesktopCopyToTiles(s.Copy(d, width, height, force))
	if c == nil {
		return nil
	}
	return []gpuconv.SurfaceMove{{SourceX: c.Source.Min.X, SourceY: c.Source.Min.Y,
		DestinationX: c.Destination.Min.X, DestinationY: c.Destination.Min.Y,
		Width: c.Source.Dx(), Height: c.Source.Dy()}}
}

func (s DesktopCopyState) Prepare(d *DesktopDamage, force bool) *DesktopDamage {
	if d == nil {
		return nil
	}
	out := *d
	out.Copy, out.CopyPrevious = s.Copy(d, d.SourceWidth, d.SourceHeight, force), s.sequence
	return &out
}

// MapDesktopWindow preserves identity and exact integer geometry through fitting.
// Keep unclipped bounds: clipping must not make a resize look like a movement.
func MapDesktopWindow(d *DesktopDamage, width, height, rotation int, fit image.Rectangle) *DesktopWindow {
	if d == nil || d.Window == nil || d.Window.ID == 0 || d.Window.Bounds.Empty() ||
		d.SourceWidth < 1 || d.SourceHeight < 1 || width < 1 || height < 1 ||
		fit.Empty() || !fit.In(image.Rect(0, 0, width, height)) {
		return nil
	}
	sw, sh := d.SourceWidth, d.SourceHeight
	r := d.Window.Bounds
	switch rotation {
	case 0:
	case 90:
		r = image.Rect(sh-r.Max.Y, r.Min.X, sh-r.Min.Y, r.Max.X)
		sw, sh = sh, sw
	case 180:
		r = image.Rect(sw-r.Max.X, sh-r.Max.Y, sw-r.Min.X, sh-r.Min.Y)
	case 270:
		r = image.Rect(r.Min.Y, sw-r.Max.X, r.Max.Y, sw-r.Min.X)
		sw, sh = sh, sw
	default:
		return nil
	}
	scale := func(v, numerator, denominator int) (int, bool) {
		if v < -1<<24 || v > 1<<24 {
			return 0, false
		}
		n := int64(v) * int64(numerator)
		return int(n / int64(denominator)), n%int64(denominator) == 0
	}
	x0, a := scale(r.Min.X, fit.Dx(), sw)
	x1, b := scale(r.Max.X, fit.Dx(), sw)
	y0, c := scale(r.Min.Y, fit.Dy(), sh)
	y1, e := scale(r.Max.Y, fit.Dy(), sh)
	if !a || !b || !c || !e {
		return nil
	}
	out := *d.Window
	out.Bounds = image.Rect(x0, y0, x1, y1).Add(fit.Min)
	return &out
}

func MapDesktopCopy(d *DesktopDamage, width, height, rotation int, fit image.Rectangle) *DesktopCopy {
	if d == nil || d.Copy == nil {
		return nil
	}
	a, b := *d, *d
	a.Window = &DesktopWindow{ID: 1, Bounds: d.Copy.Source}
	b.Window = &DesktopWindow{ID: 1, Bounds: d.Copy.Destination}
	source, dest := MapDesktopWindow(&a, width, height, rotation, fit), MapDesktopWindow(&b, width, height, rotation, fit)
	if source == nil || dest == nil || source.Bounds.Size() != dest.Bounds.Size() {
		return nil
	}
	return AlignDesktopCopyToTiles(&DesktopCopy{Source: source.Bounds, Destination: dest.Bounds})
}
