package rdp

func testAlignedAVCSPS(w, h int) []byte {
	p := []byte{0x67, 66, 0, 40}
	offset := 32
	put := func(v uint32, n int) {
		for i := n - 1; i >= 0; i-- {
			if offset%8 == 0 {
				p = append(p, 0)
			}
			p[offset/8] |= byte((v>>uint(i))&1) << uint(7-offset%8)
			offset++
		}
	}
	ue := func(v int) {
		n := 0
		for x := v + 1; x > 1; x >>= 1 {
			n++
		}
		put(0, n)
		put(uint32(v+1), n+1)
	}
	ue(0)
	ue(0)
	ue(0)
	ue(0)
	ue(1)
	put(0, 1)
	ue((w+15)/16 - 1)
	ue((h+15)/16 - 1)
	put(1, 1)
	put(1, 1)
	if w%16 != 0 || h%16 != 0 {
		put(1, 1)
		ue(0)
		ue(((w+15)&^15 - w) / 2)
		ue(0)
		ue(((h+15)&^15 - h) / 2)
	} else {
		put(0, 1)
	}
	put(0, 1)
	put(1, 1)
	return p
}
