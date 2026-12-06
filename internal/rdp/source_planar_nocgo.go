//go:build !cgo

package rdp

import "fmt"

func (s *sourceSession) sourcePlanarUpdate(_ []byte, _ *sourceSurface) error {
	return fmt.Errorf("RDP Planar pixel decoding requires native C support")
}
