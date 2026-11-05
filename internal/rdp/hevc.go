package rdp

import (
	"bytes"
	"fmt"
	"time"

	"anykvm/internal/h26x"
)

// normalizeHEVC preserves every NAL boundary while converting Annex-B start
// codes to four bytes. MF_NALU_LENGTH_INFORMATION counts those bytes too.
// A native index may supply the same boundaries, subject to the RDP size limit.
func normalizeHEVC(data []byte, info *h26x.AccessUnit) ([]byte, *h26x.AccessUnit, error) {
	if len(data) == 0 || len(data) > maxMessage {
		return nil, nil, fmt.Errorf("invalid HEVC access unit size")
	}
	if info.Matches(data, h26x.HEVC) {
		return data, info, nil
	}

	var nals [][]byte
	size := 0
	canonical := true
	start := -1
	appendNAL := func(end int) error {
		if len(nals) >= h26x.MaxNALs {
			return fmt.Errorf("HEVC NAL table exceeds %d entries", h26x.MaxNALs)
		}
		nal := data[start:end]
		size += 4 + len(nal)
		if size > maxMessage {
			return fmt.Errorf("normalized HEVC access unit exceeds size limit")
		}
		nals = append(nals, nal)
		return nil
	}
	for i := 0; i+3 <= len(data); {
		n := 0
		if bytes.HasPrefix(data[i:], []byte{0, 0, 0, 1}) {
			n = 4
		} else if bytes.HasPrefix(data[i:], []byte{0, 0, 1}) {
			n = 3
		}
		if n == 0 {
			i++
			continue
		}
		if start >= 0 {
			if err := appendNAL(i); err != nil {
				return nil, nil, err
			}
		} else if i != 0 {
			return nil, nil, fmt.Errorf("HEVC access unit has leading data")
		}
		if n != 4 {
			canonical = false
		}
		start = i + n
		i += n
	}
	if start < 0 {
		return nil, nil, fmt.Errorf("HEVC access unit is not Annex-B")
	}
	if err := appendNAL(len(data)); err != nil {
		return nil, nil, err
	}
	normalized := data
	if !canonical {
		normalized = make([]byte, 0, size)
	}
	sizes := make([]uint32, len(nals))
	for i, nal := range nals {
		sizes[i] = uint32(4 + len(nal))
		if !canonical {
			normalized = append(normalized, 0, 0, 0, 1)
			normalized = append(normalized, nal...)
		}
	}
	info = h26x.FromLengths(h26x.HEVC, normalized, sizes)
	if info == nil {
		return nil, nil, fmt.Errorf("invalid HEVC NAL header")
	}
	return normalized, info, nil
}

// graphicsHEVCFrame takes one complete access unit, as supplied by capture or videoenc.
func graphicsHEVCFrame(data []byte, w, h int, id uint32, timestamp time.Time, attributes bool, codecs ...displayCodec) ([]byte, error) {
	parts, err := graphicsHEVCFrameParts(data, w, h, id, timestamp, attributes, nil, codecs...)
	if err != nil {
		return nil, err
	}
	return join(parts...), nil
}

func graphicsHEVCFrameParts(data []byte, w, h int, id uint32, timestamp time.Time, attributes bool, info *h26x.AccessUnit, codecs ...displayCodec) ([][]byte, error) {
	if w < 2 || h < 2 || w > 8192 || h > 8192 || w&1 != 0 || h&1 != 0 {
		return nil, fmt.Errorf("invalid HEVC surface dimensions")
	}
	normalized, info, err := normalizeHEVC(data, info)
	if err != nil {
		return nil, err
	}
	rect := join(u16(0), u16(0), u16(w), u16(h))
	payload := join(u32(1), rect, []byte{22, 100}, u32(uint32(4*info.Count())))
	for i := range info.Count() {
		payload = append(payload, u32(info.Size(i))...)
	}
	if attributes {
		flag := byte(0)
		if info.IDR() {
			flag = 1
		}
		payload = append(payload, flag)
	}
	codec := codecHEVC420
	if len(codecs) > 0 {
		codec = codecs[0]
	}
	if codec != codecHEVC420 && codec != codecHEVC444 {
		return nil, fmt.Errorf("invalid HEVC codec")
	}
	wire := join(u16(1), u16(int(codec)), []byte{0x20}, rect, u32(uint32(len(payload)+len(normalized))), payload)
	header := gfxPDU(1, wire)
	le.PutUint32(header[4:], uint32(len(header)+len(normalized)))
	packet := [][]byte{graphicsStartFrame(id, timestamp), header, normalized, gfxPDU(0xc, u32(id))}
	if len(packet[0])+len(header)+len(normalized)+len(packet[3]) > maxMessage {
		return nil, fmt.Errorf("HEVC graphics message too large")
	}
	return packet, nil
}
