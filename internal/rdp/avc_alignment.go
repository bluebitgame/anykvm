//go:build windows

package rdp

import (
	"bytes"
	"fmt"
)

// MS-RDPEGFX 2.2.4.4 requires macroblock-aligned AVC pictures. The RDP
// rectangle, not SPS frame cropping, selects the visible desktop. Hardware
// encoders already encode padded macroblocks; remove only zero-origin crop
// metadata, without decoding or re-encoding the compressed picture.
func avcAlignedSPS(nal []byte) ([]byte, error) {
	if len(nal) < 5 || nal[0]&31 != 7 {
		return nil, fmt.Errorf("invalid AVC SPS")
	}
	rbsp := make([]byte, 0, len(nal))
	zeros := 0
	for _, b := range nal[1:] {
		if zeros == 2 && b == 3 {
			zeros = 0
			continue
		}
		rbsp = append(rbsp, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	r := bitReader{p: rbsp}
	profile := r.bits(8)
	r.bits(16)
	r.ue()
	if profile == 100 {
		if r.ue() != 1 || r.ue() != 0 || r.ue() != 0 {
			return nil, fmt.Errorf("AVC SPS is not 8-bit 420")
		}
		r.bits(1)
		if r.bits(1) != 0 {
			for i := 0; i < 8; i++ {
				if r.bits(1) == 0 {
					continue
				}
				size := 16
				if i >= 6 {
					size = 64
				}
				last, next := 8, 8
				for j := 0; j < size; j++ {
					if next != 0 {
						code := r.ue()
						delta := int((code + 1) / 2)
						if code%2 == 0 {
							delta = -int(code / 2)
						}
						next = (last + delta + 256) % 256
					}
					if next != 0 {
						last = next
					}
				}
			}
		}
	} else if profile != 66 && profile != 77 {
		return nil, fmt.Errorf("unsupported AVC SPS profile %d", profile)
	}
	r.ue()
	switch order := r.ue(); order {
	case 0:
		r.ue()
	case 1:
		r.bits(1)
		r.ue()
		r.ue()
		count := r.ue()
		if count > 256 {
			return nil, fmt.Errorf("invalid AVC POC cycle")
		}
		for range count {
			r.ue()
		}
	case 2:
	default:
		return nil, fmt.Errorf("invalid AVC POC mode")
	}
	r.ue()
	r.bits(1)
	r.ue()
	r.ue()
	if r.bits(1) == 0 {
		r.bits(1)
	}
	r.bits(1)
	start := r.bit
	crop := r.bits(1)
	if r.failed {
		return nil, fmt.Errorf("truncated AVC SPS")
	}
	if crop == 0 {
		return nal, nil
	}
	left, right, top, bottom := r.ue(), r.ue(), r.ue(), r.ue()
	if r.failed {
		return nil, fmt.Errorf("truncated AVC crop")
	}
	if left != 0 || top != 0 {
		return nil, fmt.Errorf("AVC crop origin must be zero for RDP")
	}
	if right == 0 && bottom == 0 {
		return nal, nil
	}
	end := r.bit
	// Preserve VUI and the rbsp stop bit, then regenerate byte alignment.
	last := len(rbsp)*8 - 1
	bit := func(i int) byte { return (rbsp[i/8] >> uint(7-i%8)) & 1 }
	for last >= end && bit(last) == 0 {
		last--
	}
	if last < end {
		return nil, fmt.Errorf("missing AVC SPS trailing bits")
	}
	var out []byte
	offset := 0
	put := func(b byte) {
		if offset%8 == 0 {
			out = append(out, 0)
		}
		out[offset/8] |= b << uint(7-offset%8)
		offset++
	}
	for i := 0; i < start; i++ {
		put(bit(i))
	}
	put(0)
	for i := end; i <= last; i++ {
		put(bit(i))
	}
	result := []byte{nal[0]}
	zeros = 0
	for _, b := range out {
		if zeros == 2 && b <= 3 {
			result = append(result, 3)
			zeros = 0
		}
		result = append(result, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return result, nil
}

func alignAVCAccessUnit(data []byte) ([]byte, error) {
	// Predicted pictures and already-aligned streams remain zero-copy.
	needsChange := false
	for nal := range annexNALs(data) {
		if nal[0]&31 != 7 {
			continue
		}
		normalized, err := avcAlignedSPS(nal)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(nal, normalized) {
			needsChange = true
			break
		}
	}
	if !needsChange {
		return data, nil
	}
	var result []byte
	changed := false
	for nal := range annexNALs(data) {
		normalized := nal
		if nal[0]&31 == 7 {
			var err error
			normalized, err = avcAlignedSPS(nal)
			if err != nil {
				return nil, err
			}
			changed = changed || !bytes.Equal(nal, normalized)
		}
		result = append(result, 0, 0, 0, 1)
		result = append(result, normalized...)
	}
	if !changed {
		return data, nil
	}
	return result, nil
}
