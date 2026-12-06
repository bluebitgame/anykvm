package rdp

import "encoding/binary"

// Packet assembly shared by native CPU and GPU Progressive encoders.

func progressiveBlock(kind int, body []byte) []byte {
	return join(u16(kind), u32(uint32(6+len(body))), body)
}

func progressiveSimpleWire(rects []bitmapRect, frame uint32, first bool, quantization int, tiles []byte, count int) []byte {
	return progressiveWire(rects, frame, first, quantization, 0, false, tiles, count, false)
}

// Allocate the final packet once; workers and GPU backends already supply tile
// blocks in wire order, so there is no need for intermediate region buffers.
func progressiveWire(rects []bitmapRect, frame uint32, first bool, quantization, bits int, upgrade bool, tiles []byte, count int, layered bool) []byte {
	wire, payload := progressiveWireBuffer(rects, frame, first, quantization, bits, upgrade, len(tiles), count, layered)
	copy(payload, tiles)
	return wire
}

func progressiveWireBuffer(rects []bitmapRect, frame uint32, first bool, quantization, bits int, upgrade bool, tileBytes, count int, layered bool) ([]byte, []byte) {
	return progressiveWireBufferMode(rects, frame, first, quantization, bits, upgrade, tileBytes, count, layered, layered)
}

func progressiveWireBufferMode(rects []bitmapRect, frame uint32, first bool, quantization, bits int, upgrade bool, tileBytes, count int, layered, reduceExtrapolate bool) ([]byte, []byte) {
	header := 12 + 6 + 12 + 8*len(rects) + 5
	if first {
		header += 22
	}
	if layered && (!upgrade || progressiveOfficialPass(bits)) {
		header += 16
	}
	wire := make([]byte, header+tileBytes+6)
	offset := 0
	put8 := func(value int) { wire[offset] = byte(value); offset++ }
	put16 := func(value int) { binary.LittleEndian.PutUint16(wire[offset:], uint16(value)); offset += 2 }
	put32 := func(value uint32) { binary.LittleEndian.PutUint32(wire[offset:], value); offset += 4 }
	block := func(kind, length int) { put16(kind); put32(uint32(length)) }
	if first {
		block(0xccc0, 12)
		put32(0xcaccacca)
		put16(0x100)
		block(0xccc3, 10)
		put8(0)
		put16(64)
		if layered {
			put8(1)
		} else {
			put8(0)
		}
	}
	block(0xccc1, 12)
	put32(frame)
	put16(1)
	block(0xccc4, header-offset+tileBytes)
	put8(64)
	put16(len(rects))
	put8(1)
	if layered && (!upgrade || progressiveOfficialPass(bits)) {
		put8(1)
	} else {
		put8(0)
	}
	if reduceExtrapolate {
		put8(1)
	} else {
		put8(0)
	}
	put16(count)
	put32(uint32(tileBytes))
	for _, r := range rects {
		put16(r.x)
		put16(r.y)
		put16(r.w)
		put16(r.h)
	}
	for range 5 {
		put8(quantization | quantization<<4)
	}
	if layered && progressiveOfficialPass(bits) {
		offset += copy(wire[offset:], progressiveQualityTable(bits))
	} else if layered && !upgrade {
		put8(50)
		for i := 0; i < 15; i++ {
			value := bits | bits<<4
			if i%5 == 0 {
				value &= 0xf0
			} // LL3 keeps its original precision.
			put8(value)
		}
	}
	start := offset
	offset += tileBytes
	block(0xccc2, 6)
	return wire, wire[start : start+tileBytes]
}

// Transform columns then rows, recursively decomposing LL. Each level is
// linearized as HL, LH, HH, followed by the next level (or the final LL).

// RLGR1 switches between a zero-run mode and a signed Golomb-Rice mode.
// Parameters use three fractional bits and are independently adapted after
// each emitted coefficient; the bitstream is MSB first.

const graphicsProgressiveHeaderSize = 21

func graphicsProgressive(data []byte) []byte {
	return appendGraphicsProgressive(nil, data)
}

func graphicsProgressiveHeader(size int) []byte {
	header := make([]byte, graphicsProgressiveHeaderSize)
	binary.LittleEndian.PutUint16(header, 2)
	binary.LittleEndian.PutUint32(header[4:], uint32(len(header)+size))
	binary.LittleEndian.PutUint16(header[8:], 1)
	binary.LittleEndian.PutUint16(header[10:], uint16(codecProgressive))
	binary.LittleEndian.PutUint32(header[12:], 1)
	header[16] = 0x20
	binary.LittleEndian.PutUint32(header[17:], uint32(size))
	return header
}

func appendGraphicsProgressive(dst, data []byte) []byte {
	dst = append(dst, graphicsProgressiveHeader(len(data))...)
	return append(dst, data...)
}
