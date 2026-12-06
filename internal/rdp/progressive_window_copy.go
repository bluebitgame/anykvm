package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
)

type progressiveWindowCopyState struct{ jpegcodec.DesktopCopyState }

func (s *progressiveWindowCopyState) commit(d *jpegcodec.DesktopDamage) { s.Commit(d) }
func (s *progressiveWindowCopyState) candidates(d *jpegcodec.DesktopDamage, w, h int, force bool) []gpuconv.SurfaceMove {
	return s.Candidates(d, w, h, force)
}
