package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
)

type progressiveTileMotionState struct{ jpegcodec.TileMotionState }

func (s *progressiveTileMotionState) commit(d *jpegcodec.DesktopDamage) { s.Commit(d) }
func (s *progressiveTileMotionState) candidates(d *jpegcodec.DesktopDamage, w, h int, force bool) []gpuconv.SurfaceMove {
	return s.Candidates(d, w, h, force)
}
