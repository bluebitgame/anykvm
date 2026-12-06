package rdp

import (
	"anykvm/internal/capture"
	"bytes"
	"testing"
)

func TestPointer384OnlyClientUsesNegotiatedUpdateType(t *testing.T) {
	for _, size := range []int{16, 32, 48, 96, 97, 384} {
		cs := &capture.CursorState{Width: size, Height: size, Image: make([]byte, size*size*4)}
		p, err := scaledCursorPointer(cs, true, 384, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		if (le.Uint16(p[18:]) == largePointerEnvelope) != (size > 32) {
			t.Fatalf("384-only peer needs a negotiated update for %dx%d", size, size)
		}
	}
}

func TestLocalPointer384TransportAndSmallerClients(t *testing.T) {
	for _, size := range []int{256, 257, 384, 385} {
		for _, limit := range []int{32, 96, 384} {
			for _, alpha := range []bool{false, true} {
				cs := &capture.CursorState{Width: size, Height: size, HotX: size - 1, HotY: size - 1, Image: make([]byte, size*size*4)}
				for y := 0; y < size; y++ {
					for x := 0; x < size; x++ {
						i := (y*size + x) * 4
						copy(cs.Image[i:], []byte{byte(x), byte(y), 17, 255})
					}
				}
				p, err := scaledCursorPointer(cs, alpha, limit, 1, 1)
				if size == 385 {
					if err == nil {
						t.Fatal("oversized cursor accepted")
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				a := p[22:]
				want := min(size, limit)
				bpp := 3
				if alpha {
					bpp = 4
				}
				var xor, and []byte
				if limit == 384 {
					if le.Uint16(p[18:]) != largePointerEnvelope || le.Uint16(a) != uint16(bpp*8) {
						t.Fatal("large cursor used legacy mask lengths")
					}
					a = a[2:]
					xorLen, andLen := int(le.Uint32(a[14:])), int(le.Uint32(a[10:]))
					if xorLen != ((want*bpp+1)&^1)*want || andLen != (((want+7)/8+1)&^1)*want || len(a) != 18+xorLen+andLen {
						t.Fatal("large mask lengths truncated")
					}
					xor, and = a[18:18+xorLen], a[18+xorLen:]
				} else {
					if alpha {
						a = a[2:]
					}
					xorLen, andLen := int(le.Uint16(a[12:])), int(le.Uint16(a[10:]))
					if len(a) != 14+xorLen+andLen {
						t.Fatal("legacy mask lengths changed")
					}
					xor, and = a[14:14+xorLen], a[14+xorLen:]
				}
				if int(le.Uint16(a[6:])) != want || int(le.Uint16(a[8:])) != want || int(le.Uint16(a[2:])) != want-1 || int(le.Uint16(a[4:])) != want-1 {
					t.Fatalf("size=%d limit=%d: dimensions or hotspot incorrect", size, limit)
				}
				if !bytes.Equal(and, make([]byte, len(and))) {
					t.Fatal("opaque mask changed")
				}
				if limit == 384 {
					stride := (want*bpp + 1) &^ 1
					for y := 0; y < want; y++ {
						for x := 0; x < want; x++ {
							if !bytes.Equal(xor[(want-1-y)*stride+x*bpp:][:bpp], cs.Image[(y*size+x)*4:][:bpp]) {
								t.Fatal("large cursor pixel or row order changed")
							}
						}
					}
				}
				conn := &pointerRecordingConn{packets: make(chan []byte, 1)}
				c := &client{conn: conn}
				if err := c.sendPointer(p); err != nil {
					t.Fatal(err)
				}
				wire := <-conn.packets
				if limit == 32 {
					if wire[0] != 3 {
						t.Fatal("legacy pointer lost slow-path support")
					}
					continue
				}
				var joined, fragments []byte
				code := byte(9)
				if alpha {
					code = 11
				}
				if limit == 384 {
					code = 12
				}
				for len(wire) != 0 {
					n := int(wire[1]&127)<<8 | int(wire[2])
					if wire[0] != 0 || n > 16383 || n > len(wire) || n < 6 || wire[3]&15 != code || int(le.Uint16(wire[4:])) != n-6 {
						t.Fatal("invalid pointer fragment")
					}
					joined = append(joined, wire[6:n]...)
					fragments = append(fragments, (wire[3]>>4)&3)
					wire = wire[n:]
				}
				if !bytes.Equal(joined, p[22:]) || fragments[0] != 2 || fragments[len(fragments)-1] != 1 {
					t.Fatal("fragmented pointer did not round trip")
				}
				for _, f := range fragments[1 : len(fragments)-1] {
					if f != 3 {
						t.Fatal("invalid NEXT fragment")
					}
				}
			}
		}
	}
}
