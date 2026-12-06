//go:build cgo

package rdp

import (
	"anykvm/internal/capture"
	"bytes"
	"testing"
)

func TestSourceProgressiveHeaderSurvivesEncodingContextDeletion(t *testing.T) {
	encoder, err := newSerialNativeProgressive("native", 6)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.close()
	p, err := encoder.encode(bytes.Repeat([]byte{128, 128, 128, 255}, 64*64), 64, 64, []bitmapRect{{0, 0, 64, 64}}, 0, true, progressiveBGRA)
	if err != nil {
		t.Fatal(err)
	}
	first := bytes.Clone(graphicsProgressive(p)[8:])
	le.PutUint32(first[4:], 1)
	var next []byte
	for data := first[13:]; len(data) > 0; {
		n := int(le.Uint32(data[2:]))
		block := data[:n]
		data = data[n:]
		if le.Uint16(block) == 0xccc3 {
			block[9] = 1
			continue
		}
		copy := bytes.Clone(block)
		if le.Uint16(copy) == 0xccc4 {
			offset := 18 + int(le.Uint16(copy[7:]))*8 + int(copy[9])*5 + int(copy[10])*16
			for i := 0; i < int(le.Uint16(copy[12:])); i++ {
				copy[offset+13] |= 1
				offset += int(le.Uint32(copy[offset+2:]))
			}
		}
		next = append(next, copy...)
	}
	s := &sourceSession{inFrame: true, surfaces: map[uint16]*sourceSurface{1: {w: 64, h: 64, pixels: make([]byte, 64*64*4)}}, frames: make(chan *capture.Frame, 2), done: make(chan struct{})}
	defer func() { s.surfaces[1].progressive.close() }()
	if err := s.sourceProgressiveUpdate(first); err != nil {
		t.Fatal(err)
	}
	s.surfaces[1].progressive.deleteContext(1)
	second := append(bytes.Clone(first[:13]), next...)
	le.PutUint32(second[4:], 2)
	le.PutUint32(second[9:], uint32(len(next)))
	if err := s.sourceProgressiveUpdate(second); err != nil {
		t.Fatalf("difference tile after optional header omission: %v", err)
	}
	if !s.progressiveDiff || len(s.surfaces[1].progressive.Contexts) != 1 {
		t.Fatal("stream parameters or encoding context lifetime changed")
	}
}

func TestProgressiveUpgradeTerminalZeroRun(t *testing.T) {
	// Zero prefixes are complete run segments. The last segment may cover
	// all remaining coefficients without a following nonzero magnitude.
	bits, total, kp := 0, 0, 8
	for total < 4032 {
		total += 1 << uint(kp/8)
		kp = min(80, kp+4)
		bits++
	}
	srl := make([]byte, (bits+7)/8)
	raw := make([]byte, 8) // One bit for each of the 64 LL coefficients.
	header := join(u16(0xccc7), u32(uint32(26+3*(len(srl)+len(raw)))), []byte{0, 0, 0}, u16(0), u16(0), []byte{255})
	for range 3 {
		header = append(header, join(u16(len(srl)), u16(len(raw)))...)
	}
	tile := header
	for range 3 {
		tile = append(tile, srl...)
		tile = append(tile, raw...)
	}
	ref := &pgReference{Valid: 1}
	history := &pgHistory{Valid: 1}
	for i := range history.Bits {
		history.Bits[i] = 7
	}
	if err := pgDecodeTile(ref, history, tile, bytes.Repeat([]byte{0x66}, 5), nil, false, true); err != nil {
		t.Fatal(err)
	}
	for _, v := range ref.Coefficients {
		if v != 0 {
			t.Fatal("zero upgrade changed coefficients")
		}
	}
	for _, v := range history.Bits {
		if v != 6 {
			t.Fatal("upgrade precision was not retained")
		}
	}
}

func TestSourceProgressiveTileHistoryAcrossContexts(t *testing.T) {
	block := func(kind int, body []byte) []byte { return join(u16(kind), u32(uint32(6+len(body))), body) }
	bitmap := func(context uint32, tile, extra []byte) []byte {
		region := join([]byte{64}, u16(1), []byte{1, byte(len(extra) / 16), 0}, u16(1), u32(uint32(len(tile))),
			u16(0), u16(0), u16(64), u16(64), bytes.Repeat([]byte{0x66}, 5), extra, tile)
		data := join(block(0xccc3, join([]byte{0}, u16(64), []byte{1})),
			block(0xccc1, join(u32(1), u16(1))), block(0xccc4, region), block(0xccc2, nil))
		return join(u16(1), u16(9), u32(context), []byte{0x20}, u32(uint32(len(data))), data)
	}
	quality := func(bits byte) []byte { return append([]byte{50}, bytes.Repeat([]byte{bits | bits<<4}, 15)...) }
	// All-zero RLGR data is independent of precision. FIRST starts two bits
	// above target; subsequent contexts each supply one valid upgrade bit.
	first := join(u16(0xccc6), u32(35), []byte{0, 0, 0}, u16(0), u16(0), []byte{0, 0}, u16(4), u16(4), u16(4), u16(0), make([]byte, 12))
	upgrade := func(level byte) []byte {
		srl, raw := make([]byte, 3), make([]byte, 8)
		tile := join(u16(0xccc7), u32(uint32(26+3*(len(srl)+len(raw)))), []byte{0, 0, 0}, u16(0), u16(0), []byte{level})
		for range 3 {
			tile = append(tile, join(u16(len(srl)), u16(len(raw)))...)
		}
		for range 3 {
			tile = append(tile, join(srl, raw)...)
		}
		return tile
	}
	s := &sourceSession{inFrame: true, surfaces: map[uint16]*sourceSurface{1: {w: 64, h: 64, pixels: make([]byte, 64*64*4)}}}
	if err := s.sourceProgressiveUpdate(bitmap(10, first, quality(2))); err != nil {
		t.Fatal(err)
	}
	p := s.surfaces[1].progressive
	defer p.close()
	budget := s.progressiveBytes
	if err := s.sourceProgressiveUpdate(bitmap(20, upgrade(0), quality(1))); err != nil {
		t.Fatalf("upgrade from another context: %v", err)
	}
	p.deleteContext(10)
	if err := s.sourceProgressiveUpdate(bitmap(30, upgrade(255), nil)); err != nil {
		t.Fatalf("upgrade after deleting another owner: %v", err)
	}
	if s.progressiveBytes != budget {
		t.Fatal("codec contexts duplicated tile history storage")
	}
	for _, coefficient := range p.Refs[0].Coefficients {
		if coefficient != 0 {
			t.Fatal("zero upgrades changed tile coefficients")
		}
	}
	p.close()
	if s.progressiveBytes != 0 {
		t.Fatal("surface destruction did not release progressive state")
	}
}
