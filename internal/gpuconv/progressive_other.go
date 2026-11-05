//go:build (!linux && !windows && !darwin) || !cgo

package gpuconv

type ProgressiveCompute struct{}

func NewProgressiveCompute(string, ProgressiveShaders) (*ProgressiveCompute, error) {
	return nil, ErrUnavailable
}
func (*ProgressiveCompute) RunTiles([]byte, []uint32) ([]byte, []uint32, error) {
	return nil, nil, ErrUnavailable
}
func (*ProgressiveCompute) Close()                                {}
func (*ProgressiveCompute) ConfigureSurface(string, []byte) error { return ErrUnavailable }
func (*ProgressiveCompute) PrepareSurface(*Surface, int, int, bool) ([]uint32, bool, error) {
	return nil, false, ErrUnavailable
}
func (*ProgressiveCompute) CommitSurface() error { return ErrUnavailable }

func (*ProgressiveCompute) SubmitSurfaceFrame(*Surface, int, int, bool, []SurfaceMove, ProgressiveFrameOptions) (ProgressiveFrameResult, error) {
	return nil, ErrUnavailable
}
