package rdp

import (
	"anykvm/internal/rdp/internal/cref"
	"unsafe"
)

// Test fixtures call the scalar C kernels. Production has no reference codec.
func scalarRun(kind int, args []int, input, output []int32, data []byte) []byte {
	result, ok := cref.Run(kind, args, input, output, data)
	if !ok {
		panic("scalar C reference failed")
	}
	return result
}
func scalarBytes(kind int, args []int, input, output []int32) []byte {
	return scalarRun(kind, args, input, output, make([]byte, 256<<10))
}
func quantizeProgressive(values []int32, q int) { scalarRun(0, []int{q}, values, values, nil) }
func scalarDWT(values []int32, reduced int) []int32 {
	out := make([]int32, 4096)
	scalarRun(1, []int{reduced}, values, out, nil)
	return out
}
func progressiveDWT(values []int32) []int32       { return scalarDWT(values, 0) }
func progressiveReduceDWT(values []int32) []int32 { return scalarDWT(values, 1) }
func scalarLine(values, low, high []int32, reduced int) {
	out := make([]int32, len(low)+len(high))
	scalarRun(2, []int{reduced, len(low)}, values, out, nil)
	copy(low, out)
	copy(high, out[len(low):])
}
func progressiveDWTLine(values, low, high []int32)    { scalarLine(values, low, high, 0) }
func progressiveReduceLine(values, low, high []int32) { scalarLine(values, low, high, 1) }

func progressiveICT(out *[3][4096]int32, pixels []byte, w, h, x, y int, format progressivePixelFormat) {
	scalarRun(3, []int{w, h, x, y, int(format)}, nil, unsafe.Slice(&out[0][0], 12288), pixels)
}
func prepareProgressiveFirst(values []int32, cache []int16, bits, component int) {
	out := make([]int32, 8192)
	scalarRun(4, []int{bits, component}, values, out, nil)
	copy(values, out)
	for i := range cache {
		cache[i] = int16(out[4096+i])
	}
}
func encodeRLGR1(values []int32) []byte { return scalarBytes(5, nil, values, nil) }
func encodeProgressiveSRL(values []int32, bits int) []byte {
	return scalarBytes(6, []int{bits}, values, nil)
}
func referenceProgressiveVariableSRL(values []int32, widths []int) []byte {
	out := make([]int32, len(widths))
	for i, v := range widths {
		out[i] = int32(v)
	}
	return scalarBytes(7, nil, values, out)
}
func scalarUpgrade[T ~int16 | ~int32](values []T, stage, component, legacy int) ([]byte, []byte) {
	in := make([]int32, len(values))
	for i, v := range values {
		in[i] = int32(v)
	}
	out := scalarBytes(8, []int{stage, legacy, component}, in, nil)
	n := int(le.Uint16(out))
	return out[4 : 4+n], out[4+n:]
}
func encodeProgressiveQualityUpgrade[T ~int16 | ~int32](values []T, stage, component int) ([]byte, []byte) {
	return scalarUpgrade(values, stage, component, 0)
}
func referenceProgressiveQualityUpgrade[T ~int16 | ~int32](values []T, stage, component int) ([]byte, []byte) {
	return scalarUpgrade(values, stage, component, 0)
}
func encodeProgressiveUpgradeComponent[T ~int16 | ~int32](values []T, bits int) ([]byte, []byte) {
	return scalarUpgrade(values, bits, 0, 1)
}
func progressiveCoarse(value int32, bits, component, index int) int32 {
	out := make([]int32, 1)
	scalarRun(9, []int{bits, component, index}, []int32{value}, out, nil)
	return out[0]
}

var progressiveSRLSymbols = [2][16]byte{{0, 0, 5, 0, 1}, {19, 23, 14, 0, 6, 7, 3}}

func encodeProgressiveSRLSymbols(symbols []byte, oneBit bool) []byte {
	values := make([]int32, len(symbols))
	for i, v := range symbols {
		values[i] = int32(v)
	}
	mode := 0
	if oneBit {
		mode = 1
	}
	return scalarBytes(10, []int{mode}, values, nil)
}

type rfxBitWriter struct {
	data []byte
	used int
}

func (w *rfxBitWriter) bits(value uint32, count int) {
	size := (w.used + count + 7) / 8
	if size > len(w.data) {
		w.data = append(w.data, make([]byte, size-len(w.data))...)
	}
	cref.Bits(w.data, w.used, value, count)
	w.used += count
}
func decodeFXEntropy(data []byte, mode int, out []int16) error {
	values := make([]int32, len(out))
	_, ok := cref.Run(11, []int{mode}, make([]int32, len(out)), values, data)
	if !ok {
		return errProtocol
	}
	for i, v := range values {
		out[i] = int16(v)
	}
	return nil
}
func newScalarProgressiveCodec(q int) nativeProgressiveCodec {
	codec, err := newSerialNativeProgressive("native-scalar", q)
	if err != nil {
		panic(err)
	}
	return codec
}
func referenceProgressiveEncoder(e progressiveEncoder) *progressiveEncoder {
	e.native = &scalarReferenceCodec{e.quantization}
	return &e
}
func encodeProgressive(p []byte, w, h int, r bitmapRect, frame uint32, first bool, q int) []byte {
	return encodeProgressiveRects(p, w, h, []bitmapRect{r}, frame, first, q)
}
func encodeProgressiveRects(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, q int) []byte {
	return encodeProgressiveRectsFormat(p, w, h, r, frame, first, q, progressiveBGRA)
}
func encodeProgressiveRectsFormat(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, q int, f progressivePixelFormat) []byte {
	codec := newScalarProgressiveCodec(q)
	defer codec.close()
	out, err := codec.encode(p, w, h, r, frame, first, f)
	if err != nil {
		panic(err)
	}
	return out
}
func encodeProgressivePass(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, q int, f progressivePixelFormat, bits int, upgrade bool, cache []int16) []byte {
	if bits == 0 && !upgrade {
		return scalarFullPrecisionFirst(p, w, h, r, frame, first, q, f, cache)
	}
	codec := newScalarProgressiveCodec(q)
	defer codec.close()
	out, err := codec.(nativeProgressiveLayered).encodePass(p, w, h, r, frame, first, f, bits, upgrade, cache)
	if err != nil {
		panic(err)
	}
	return out
}

// Legacy FIRST(0) exists only in wire fixtures. All transform, quantization,
// precision preparation and entropy work runs in C; Go assembles the PDU.
func scalarFullPrecisionFirst(p []byte, w, h int, rects []bitmapRect, frame uint32, first bool, q int, f progressivePixelFormat, cache []int16) []byte {
	var tiles []byte
	count := 0
	for _, r := range rects {
		for y := r.y; y < r.y+r.h; y += 64 {
			for x := r.x; x < r.x+r.w; x += 64 {
				var planes [3][4096]int32
				progressiveICT(&planes, p, w, h, x, y, f)
				var components [3][]byte
				base := cache[progressiveTileIndex(w, x, y)*progressiveTileCoefficients:]
				for c := range planes {
					values := progressiveReduceDWT(planes[c][:])
					quantizeProgressive(values, q)
					prepareProgressiveFirst(values, base[c*4096:][:4096], 0, c)
					components[c] = encodeRLGR1(values)
				}
				body := join([]byte{0, 0, 0}, u16(x/64), u16(y/64), []byte{0, 0}, u16(len(components[0])), u16(len(components[1])), u16(len(components[2])), u16(0), components[0], components[1], components[2])
				tiles = append(tiles, progressiveBlock(0xccc6, body)...)
				count++
			}
		}
	}
	return progressiveLayeredWire(rects, frame, first, q, 0, false, tiles, count)
}
func sourceRemoteFXScalar(sf *sourceSurface, wire []byte) error {
	decode, _, err := nativeSourceFXDecoder("native-scalar")
	if err != nil {
		return err
	}
	return decode(sf, wire)
}

func encodeSourceFXRLGR3(values []int32) []byte { return scalarBytes(13, nil, values, nil) }

// Keep fixture constructors resource-free until an encode is requested.
type scalarReferenceCodec struct{ quantization int }

func (*scalarReferenceCodec) name() string { return "C scalar reference" }
func (*scalarReferenceCodec) close()       {}
func (*scalarReferenceCodec) frameTiles()  {}
func (c *scalarReferenceCodec) encode(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, f progressivePixelFormat) ([]byte, error) {
	codec := newScalarProgressiveCodec(c.quantization)
	defer codec.close()
	return codec.encode(p, w, h, r, frame, first, f)
}
func (c *scalarReferenceCodec) encodePass(p []byte, w, h int, r []bitmapRect, frame uint32, first bool, f progressivePixelFormat, bits int, upgrade bool, cache []int16) ([]byte, error) {
	codec := newScalarProgressiveCodec(c.quantization)
	defer codec.close()
	return codec.(nativeProgressiveLayered).encodePass(p, w, h, r, frame, first, f, bits, upgrade, cache)
}
