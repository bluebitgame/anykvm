package rdp

// Relay paths retain geometry; local composition owns independent pixel snapshots.
type sourceCacheEntry struct {
	width, height int
	pixels        []byte
}

func (s *sourceSession) sourceCacheCommand(kind uint16, b []byte) error {
	switch kind {
	case 6: // SURFACE_TO_CACHE: surfaceId, cacheKey, cacheSlot, rectSrc.
		if !s.inFrame || len(b) != 20 || !sourceRectFits(b[12:], s.surfaces[le.Uint16(b)]) {
			return errProtocol
		}
		if s.graphicsCache == nil {
			s.graphicsCache = make(map[uint16]sourceCacheEntry)
		}
		slot := le.Uint16(b[10:])
		entry := sourceCacheEntry{
			width:  int(le.Uint16(b[16:])) - int(le.Uint16(b[12:])),
			height: int(le.Uint16(b[18:])) - int(le.Uint16(b[14:])),
		}
		if s.graphicsOptions == nil && !s.webRemoteFX {
			n := entry.width * entry.height * 4
			old := s.graphicsCache[slot]
			oldBytes := len(old.pixels)
			if s.gpu != nil {
				oldBytes = old.width * old.height * 4
			}
			if n > 16<<20-s.graphicsCacheBytes+oldBytes || len(s.graphicsCache) >= 4096 && old.width == 0 {
				return errProtocol
			}
			if s.gpu != nil {
				id := uint32(slot) + 0x10000
				if err := s.gpu.Surface(id, entry.width, entry.height); err != nil {
					return err
				}
				if err := s.gpu.Store(uint32(le.Uint16(b)), id, int(le.Uint16(b[12:])), int(le.Uint16(b[14:])), entry.width, entry.height); err != nil {
					return err
				}
				s.graphicsCacheBytes += n - oldBytes
				s.graphicsCache[slot] = entry
				return nil
			}
			entry.pixels = make([]byte, n)
			sf := s.surfaces[le.Uint16(b)]
			x, y := int(le.Uint16(b[12:])), int(le.Uint16(b[14:]))
			for row := 0; row < entry.height; row++ {
				copy(entry.pixels[row*entry.width*4:(row+1)*entry.width*4], sf.pixels[((y+row)*sf.w+x)*4:((y+row)*sf.w+x+entry.width)*4])
			}
			s.graphicsCacheBytes += n - len(old.pixels)
		}
		s.graphicsCache[slot] = entry
	case 7: // CACHE_TO_SURFACE: cacheSlot, surfaceId, destPtsCount, destPts.
		if !s.inFrame || len(b) < 6 || len(b) != 6+int(le.Uint16(b[4:]))*4 {
			return errProtocol
		}
		entry, ok := s.graphicsCache[le.Uint16(b)]
		surface := s.surfaces[le.Uint16(b[2:])]
		if !ok || surface == nil {
			return errProtocol
		}
		for p := b[6:]; len(p) > 0; p = p[4:] {
			if int(le.Uint16(p))+entry.width > surface.w || int(le.Uint16(p[2:]))+entry.height > surface.h {
				return errProtocol
			}
			if s.graphicsOptions == nil && !s.webRemoteFX {
				if s.gpu != nil {
					if err := s.gpu.Copy(uint32(le.Uint16(b))+0x10000, uint32(le.Uint16(b[2:])), 0, 0, entry.width, entry.height, int(le.Uint16(p)), int(le.Uint16(p[2:]))); err != nil {
						return err
					}
					s.dirty = true
					continue
				}
				if len(entry.pixels) != entry.width*entry.height*4 {
					return errProtocol
				}
				x, y := int(le.Uint16(p)), int(le.Uint16(p[2:]))
				for row := 0; row < entry.height; row++ {
					copy(surface.pixels[((y+row)*surface.w+x)*4:((y+row)*surface.w+x+entry.width)*4], entry.pixels[row*entry.width*4:(row+1)*entry.width*4])
				}
				// Copy affects displayed pixels, not Progressive difference/sign history.
				s.dirty = true
			}
		}
	case 8: // EVICT_CACHE_ENTRY may occur outside a logical frame.
		if len(b) != 2 {
			return errProtocol
		}
		slot := le.Uint16(b)
		if _, ok := s.graphicsCache[slot]; !ok {
			return errProtocol
		}
		if s.gpu != nil {
			entry := s.graphicsCache[slot]
			s.graphicsCacheBytes -= entry.width * entry.height * 4
			s.gpu.Delete(uint32(slot) + 0x10000)
		} else {
			s.graphicsCacheBytes -= len(s.graphicsCache[slot].pixels)
		}
		delete(s.graphicsCache, slot)
	}
	return nil
}
