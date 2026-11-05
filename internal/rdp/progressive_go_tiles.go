package rdp

import "fmt"

// The portable Go encoder accepts compact tiles and retained original frames.
type goProgressiveTileCodec struct{ quantization int }

func (*goProgressiveTileCodec) frameTiles() {}

func (*goProgressiveTileCodec) name() string { return "Go" }
func (*goProgressiveTileCodec) close()       {}
func (g *goProgressiveTileCodec) encode(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, f progressivePixelFormat) ([]byte, error) {
	return encodeProgressiveRectsFormat(p, w, h, r, frame, first, g.quantization, f), nil
}
func (g *goProgressiveTileCodec) encodePass(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, f progressivePixelFormat, bits int, upgrade bool, cache []int16) ([]byte, error) {
	if bits == 0 {
		return g.encode(p, w, h, r, frame, first, f)
	}
	return encodeProgressivePass(p, w, h, r, frame, first, g.quantization, f, bits, upgrade, cache), nil
}
func (g *goProgressiveTileCodec) encodeTiles(p []byte, w, h int, r []bitmapRect, f progressivePixelFormat, bits int, upgrade bool, cache []int16) ([]byte, error) {
	wire, err := g.encodePass(p, w, h, r, 0, false, f, bits, upgrade, cache)
	if err != nil {
		return nil, err
	}
	header := 12 + 6 + 12 + 8*len(r) + 5
	if bits != 0 && (!upgrade || progressiveOfficialPass(bits)) {
		header += 16
	}
	if len(wire) < header+6 {
		return nil, fmt.Errorf("invalid Go tile wire")
	}
	return wire[header : len(wire)-6], nil
}
