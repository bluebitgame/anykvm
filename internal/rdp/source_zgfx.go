package rdp

import (
	"fmt"
	"slices"
)

// ZGFX shares the MS-RDPEGFX token grammar with RDP8 Lite, with a larger
// 2,500,000-byte history and 65,535-byte segments. Functional token values
// follow MS-RDPEGFX 3.1.9.1.2.3; no external codec dependency is used.
const zgfxWindow = 2500000

type zgfxDecoder struct {
	history []byte
	cursor  int
}

var zgfxExtra = []liteToken{{6, 45, 15, 22176, false}, {7, 92, 18, 54944, false}, {7, 93, 20, 317088, false}, {8, 188, 20, 1365664, false}, {8, 189, 21, 2414240, false}}

func (d *zgfxDecoder) record(v byte) {
	d.history[d.cursor] = v
	d.cursor++
	if d.cursor == zgfxWindow {
		d.cursor = 0
	}
}

// A segment is smaller than the dictionary: at most one wrap is needed.
func (d *zgfxDecoder) recordBytes(p []byte) {
	n := copy(d.history[d.cursor:], p)
	d.cursor += n
	if d.cursor == zgfxWindow {
		d.cursor = copy(d.history, p[n:])
	}
}

var zgfxPrefixes = func() (table [256]liteToken) {
	for i := 0; i < 128; i++ {
		table[i] = liteToken{width: 1, extra: 8, literal: true}
	}
	for _, tokens := range [][]liteToken{liteTokens[:], zgfxExtra} {
		for _, t := range tokens {
			for i := t.prefix << uint(8-t.width); i < (t.prefix+1)<<uint(8-t.width); i++ {
				table[i] = t
			}
		}
	}
	return
}()

func zgfxToken(b *liteBits) (liteToken, int, error) {
	available := min(8, b.end-b.pos)
	if available <= 0 {
		return liteToken{}, 0, errProtocol
	}
	prefix, err := b.read(available)
	if err != nil {
		return liteToken{}, 0, err
	}
	t := zgfxPrefixes[prefix<<uint(8-available)]
	if t.width == 0 || t.width > available {
		return liteToken{}, 0, errProtocol
	}
	b.pos -= available - t.width
	v, err := b.read(t.extra)
	return t, t.base + v, err
}

// Copy the initial dictionary pattern before modifying history, then repeat
// from the output. Go's bulk copy handles overlapping matches without a
// dictionary lookup, modulo or append for every output byte.
func (d *zgfxDecoder) appendMatch(out []byte, distance, count int) []byte {
	start := len(out)
	out = slices.Grow(out, count)[:start+count]
	p := out[start:]
	pos := d.cursor - distance
	if pos < 0 {
		pos += zgfxWindow
	}
	seed := min(distance, count)
	n := copy(p[:seed], d.history[pos:])
	copy(p[n:seed], d.history[:seed-n])
	for n = seed; n < count; {
		n += copy(p[n:], p[:n])
	}
	d.recordBytes(p)
	return out
}
func (d *zgfxDecoder) segment(p []byte) ([]byte, error) {
	return d.appendSegment(nil, p)
}

// Multipart segments append directly to their final buffer. A single raw
// segment borrows its immutable packet; the history always owns its bytes.
func (d *zgfxDecoder) appendSegment(out, p []byte) ([]byte, error) {
	if len(p) < 1 || len(p) > 66536 || p[0]&15 != 4 {
		return nil, fmt.Errorf("invalid RDP ZGFX segment")
	}
	if d.history == nil {
		d.history = make([]byte, zgfxWindow)
	}
	compressed := p[0]&0x20 != 0
	p = p[1:]
	start := len(out)
	if !compressed {
		if len(p) > 65535 {
			return nil, errProtocol
		}
		d.recordBytes(p)
		if out == nil {
			return p, nil
		}
		return append(out, p...), nil
	}
	if len(p) == 0 || p[len(p)-1] > 7 {
		return nil, errProtocol
	}
	bits := liteBits{data: p[:len(p)-1], end: (len(p)-1)*8 - int(p[len(p)-1])}
	if bits.end < 0 {
		return nil, errProtocol
	}
	for bits.pos < bits.end {
		token, value, e := zgfxToken(&bits)
		if e != nil {
			return nil, e
		}
		if token.literal {
			if len(out)-start >= 65535 {
				return nil, errProtocol
			}
			out = append(out, byte(value))
			d.record(byte(value))
			continue
		}
		if value == 0 {
			n, e := bits.read(15)
			if e != nil {
				return nil, e
			}
			bits.pos = (bits.pos + 7) &^ 7
			if n > 65535-(len(out)-start) || bits.pos > bits.end || n*8 > bits.end-bits.pos {
				return nil, errProtocol
			}
			run := bits.data[bits.pos/8 : bits.pos/8+n]
			out = append(out, run...)
			d.recordBytes(run)
			bits.pos += n * 8
			continue
		}
		if value > zgfxWindow {
			return nil, errProtocol
		}
		first, e := bits.read(1)
		if e != nil {
			return nil, e
		}
		count := 3
		if first != 0 {
			width := 2
			for {
				v, e := bits.read(1)
				if e != nil {
					return nil, e
				}
				if v == 0 {
					extra, e := bits.read(width)
					if e != nil {
						return nil, e
					}
					count = (1 << width) + extra
					break
				}
				width++
				if width > 15 {
					return nil, errProtocol
				}
			}
		}
		if count > 65535-(len(out)-start) {
			return nil, errProtocol
		}
		out = d.appendMatch(out, value, count)
	}
	return out, nil
}
func (d *zgfxDecoder) decode(p []byte) ([]byte, error) {
	if len(p) < 2 || len(p) > maxMessage+4096 {
		return nil, errProtocol
	}
	if p[0] == 0xe0 {
		return d.segment(p[1:])
	}
	if p[0] != 0xe1 || len(p) < 7 {
		return nil, errProtocol
	}
	count, total := int(le.Uint16(p[1:])), int(le.Uint32(p[3:]))
	if count == 0 || total > maxMessage {
		return nil, errProtocol
	}
	p = p[7:]
	out := make([]byte, 0, total)
	for i := 0; i < count; i++ {
		if len(p) < 4 {
			return nil, errProtocol
		}
		n := int(le.Uint32(p))
		p = p[4:]
		if n < 1 || n > len(p) {
			return nil, errProtocol
		}
		next, e := d.appendSegment(out, p[:n])
		if e != nil {
			return nil, e
		}
		if len(next) > total {
			return nil, errProtocol
		}
		out = next
		p = p[n:]
	}
	if len(p) != 0 || len(out) != total {
		return nil, errProtocol
	}
	return out, nil
}
