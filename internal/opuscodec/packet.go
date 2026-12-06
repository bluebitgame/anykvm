package opuscodec

// Samples validates the RFC 6716 packet framing and returns samples per channel
// at 48 kHz, or zero. It never decodes audio and accepts at most 120 ms.
func Samples(p []byte) int {
	if len(p) == 0 || len(p) > 65523 {
		return 0
	}
	toc := p[0]
	var frame int
	if toc&0x80 != 0 {
		frame = 120 << ((toc >> 3) & 3)
	} else if toc&0x60 == 0x60 {
		frame = 480 << ((toc >> 3) & 1)
	} else {
		frame = 480 << ((toc >> 3) & 3)
		if frame == 3840 {
			frame = 2880
		}
	}
	p = p[1:]
	count := 1
	size := func() int {
		if len(p) == 0 {
			return -1
		}
		n := int(p[0])
		p = p[1:]
		if n >= 252 {
			if len(p) == 0 {
				return -1
			}
			n += int(p[0]) * 4
			p = p[1:]
		}
		return n
	}
	switch toc & 3 {
	case 0:
		if len(p) > 1275 {
			return 0
		}
	case 1:
		count = 2
		if len(p)%2 != 0 || len(p)/2 > 1275 {
			return 0
		}
	case 2:
		count = 2
		n := size()
		if n < 0 || n > len(p) || len(p)-n > 1275 {
			return 0
		}
	case 3:
		if len(p) == 0 {
			return 0
		}
		flags := p[0]
		count = int(flags & 63)
		p = p[1:]
		if count == 0 || frame*count > 5760 {
			return 0
		}
		if flags&64 != 0 {
			padding := 0
			for {
				if len(p) == 0 {
					return 0
				}
				n := int(p[0])
				p = p[1:]
				if n == 255 {
					padding += 254
				} else {
					padding += n
					break
				}
			}
			if padding > len(p) {
				return 0
			}
			p = p[:len(p)-padding]
		}
		if flags&128 != 0 {
			total := 0
			for i := 1; i < count; i++ {
				n := size()
				if n < 0 {
					return 0
				}
				total += n
			}
			if total > len(p) || len(p)-total > 1275 {
				return 0
			}
		} else if len(p)%count != 0 || len(p)/count > 1275 {
			return 0
		}
	}
	if frame*count > 5760 {
		return 0
	}
	return frame * count
}
