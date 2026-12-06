package rdp

// Independent Progressive decoder. Wire layouts and lifting equations are
// inverted from our encoder; persistent state follows MS-RDPEGFX 3.3.8.2.
import (
	"anykvm/internal/gpuconv"
	"fmt"
	"image"
)

const sourceProgressiveLimit = 128 << 20

// These pointer-free layouts are shared with the C/WASM tile implementation.
type pgReference struct {
	Coefficients   [3 * 4096]int32
	Valid, Reduced uint32
}
type pgHistory struct {
	Sign           [3 * 4096]int8
	Bits           [3 * 10]uint8
	Padding        [2]byte
	Valid, Reduced uint32
}
type pgContext struct {
	Frame bool
}
type sourceProgressive struct {
	Refs     map[uint32]*pgReference
	History  map[uint32]*pgHistory
	Contexts map[uint32]*pgContext
	Budget   *int
	owned    int
}

func (p *sourceProgressive) reserve(n int) error {
	if n > sourceProgressiveLimit-*p.Budget {
		return fmt.Errorf("Progressive state limit exceeded")
	}
	*p.Budget += n
	p.owned += n
	return nil
}
func (p *sourceProgressive) close() {
	*p.Budget -= p.owned
	p.owned = 0
	p.Refs = nil
	p.History = nil
	p.Contexts = nil
}
func (p *sourceProgressive) deleteContext(id uint32) {
	delete(p.Contexts, id)
	// Tile sign/precision state can be shared by multiple codec contexts
	// (3.3.1.2). Keep it and diff references until the surface is destroyed.
}

// Odd reduced bands mirror their last high coefficient. The 64-pixel level
// instead appends a zero high and discards the extrapolated 65th sample.

func (s *sourceSession) sourceProgressiveUpdate(b []byte) error {
	if len(b) < 13 || !s.inFrame || le.Uint16(b[2:]) != uint16(codecProgressive) || (b[8] != 0x20 && b[8] != 0x21) || int(le.Uint32(b[9:])) != len(b)-13 {
		return errProtocol
	}
	sf := s.surfaces[le.Uint16(b)]
	if sf == nil || !validSourceSize(sf.w, sf.h) {
		return errProtocol
	}
	if err := s.enableSourceGPU(); err != nil {
		return err
	}
	if s.gpu == nil && !validFXSurface(sf) {
		return errProtocol
	}
	if sf.progressive == nil {
		sf.progressive = &sourceProgressive{Refs: make(map[uint32]*pgReference), History: make(map[uint32]*pgHistory), Contexts: make(map[uint32]*pgContext), Budget: &s.progressiveBytes}
	}
	p := sf.progressive
	id := le.Uint32(b[4:])
	ctx := p.Contexts[id]
	if ctx == nil {
		if len(p.Contexts) >= 64 {
			return fmt.Errorf("Progressive context limit exceeded")
		}
		ctx = &pgContext{}
		p.Contexts[id] = ctx
	}
	for data := b[13:]; len(data) > 0; {
		if len(data) < 6 {
			return errProtocol
		}
		n := int(le.Uint32(data[2:]))
		if n < 6 || n > len(data) {
			return errProtocol
		}
		block := data[:n]
		data = data[n:]
		switch le.Uint16(block) {
		case 0xccc0:
			if n != 12 || le.Uint32(block[6:]) != 0xcaccacca || le.Uint16(block[10:]) != 0x100 {
				return errProtocol
			}
		case 0xccc1:
			if n != 12 {
				return errProtocol
			}
			ctx.Frame = true
		case 0xccc2:
			if n != 6 {
				return errProtocol
			}
			ctx.Frame = false
		case 0xccc3:
			if n != 10 || le.Uint16(block[7:]) != 64 {
				return errProtocol
			}
			s.progressiveDiff = block[9]&1 != 0
		case 0xccc4:
			if !ctx.Frame {
				continue
			}
			if n < 18 || block[6] != 64 {
				return errProtocol
			}
			count, quant, extra := int(le.Uint16(block[7:])), int(block[9]), int(block[10])
			tiles := int(le.Uint16(block[12:]))
			start := 18 + count*8
			end := start + quant*5 + extra*16
			if count == 0 || quant > 7 || end > n || int(le.Uint32(block[14:])) != n-end {
				return errProtocol
			}
			base, prog := block[start:start+quant*5], block[start+quant*5:end]
			offset := end
			for i := 0; i < tiles; i++ {
				if n-offset < 14 {
					return errProtocol
				}
				size := int(le.Uint32(block[offset+2:]))
				if size < 14 || size > n-offset {
					return errProtocol
				}
				tile := block[offset : offset+size]
				offset += size
				x, y := int(le.Uint16(tile[9:])), int(le.Uint16(tile[11:]))
				if x*64 >= sf.w || y*64 >= sf.h {
					return errProtocol
				}
				key := uint32(y)<<16 | uint32(x)
				ref := p.Refs[key]
				if ref == nil {
					if err := p.reserve(49160); err != nil {
						return err
					}
					ref = &pgReference{}
					p.Refs[key] = ref
				}
				history := p.History[key]
				if history == nil {
					if err := p.reserve(12328); err != nil {
						return err
					}
					history = &pgHistory{}
					p.History[key] = history
				}
				err := pgDecodeTile(ref, history, tile, base, prog, block[11]&1 != 0, s.progressiveDiff)
				if err != nil {
					return fmt.Errorf("Progressive tile kind=%#04x bytes=%d surface=%d context=%d x=%d y=%d parameter=%#02x reduced=%t diff=%t: %w", le.Uint16(tile), len(tile), le.Uint16(b), id, x, y, tile[13], block[11]&1 != 0, s.progressiveDiff, err)
				}
			}
			if offset != n {
				return errProtocol
			}
			work := 0
			for i := 0; i < count; i++ {
				r := block[18+i*8:]
				x, y, w, h := int(le.Uint16(r)), int(le.Uint16(r[2:])), int(le.Uint16(r[4:])), int(le.Uint16(r[6:]))
				if w == 0 || h == 0 || x+w > sf.w || y+h > sf.h {
					return errProtocol
				}
				clip := image.Rect(x, y, x+w, y+h)
				for ty := y / 64; ty <= (y+h-1)/64; ty++ {
					for tx := x / 64; tx <= (x+w-1)/64; tx++ {
						work++
						if work > 16384 {
							return fmt.Errorf("Progressive clipping work limit exceeded")
						}
						ref := p.Refs[uint32(ty)<<16|uint32(tx)]
						if ref == nil || ref.Valid == 0 {
							return fmt.Errorf("Progressive region has no tile reference")
						}
						r := clip.Intersect(image.Rect(tx*64, ty*64, tx*64+64, ty*64+64))
						if s.gpu != nil {
							if err := s.gpu.Upload32(uint32(le.Uint16(b)), func(target gpuconv.RemoteFXTiles) error { return pgUploadTile(target, ref, tx*64, ty*64, r) }); err != nil {
								return err
							}
						} else {
							pgPaintTile(sf, ref, tx*64, ty*64, r)
						}
					}
				}
			}
			s.dirty = true
		default:
			return fmt.Errorf("unsupported Progressive block %#x", le.Uint16(block))
		}
	}
	s.remoteFXFrame = true
	s.recordSourceCodec(uint16(codecProgressive), sf.w, sf.h, len(b)-13)
	return nil
}
