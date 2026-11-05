// Package h26x describes immutable, canonical Annex-B output from native encoders.
package h26x

import (
	"bytes"
	"iter"
	"slices"
)

// MaxNALs bounds the number of entries in an access unit index.
const MaxNALs = 512

type Codec uint8

const (
	H264 Codec = iota + 1
	HEVC
)

// NAL includes its four-byte start code. Native producers use the same layout.
type NAL struct {
	Offset, Size uint32
}

// AccessUnit borrows immutable encoded bytes. Its lifetime is the owning buffer's.
// The table is copied so native metadata never outlives its lease.
type AccessUnit struct {
	data     []byte
	table    []NAL
	codec    Codec
	idr      bool
	recovery bool
}

// New validates native boundaries in O(NAL count), without scanning payloads.
// Unavailable or incompatible metadata returns nil and requires normal parsing.
func New(codec Codec, data []byte, table []NAL) *AccessUnit {
	a := indexed(codec, data, table)
	if a != nil {
		a.table = slices.Clone(table)
	}
	return a
}

// indexed takes ownership of table on success.
func indexed(codec Codec, data []byte, table []NAL) *AccessUnit {
	if (codec != H264 && codec != HEVC) || len(data) == 0 || len(data) > 32<<20 || len(table) == 0 || len(table) > MaxNALs {
		return nil
	}
	var end uint64
	idr := false
	var parameters uint8
	irap := false
	for _, n := range table {
		if uint64(n.Offset) != end || n.Size < 5 {
			return nil
		}
		end += uint64(n.Size)
		start := int(n.Offset)
		if end > uint64(len(data)) || !bytes.Equal(data[start:start+4], []byte{0, 0, 0, 1}) {
			return nil
		}
		header := data[n.Offset+4 : end]
		if codec == HEVC {
			if len(header) < 2 || header[0]&0x81 != 0 || header[1]&0xf8 != 0 || header[1]&7 == 0 {
				return nil
			}
			kind := header[0] >> 1 & 63
			idr = idr || kind == 19 || kind == 20
			irap = irap || kind >= 16 && kind <= 21
			if kind >= 32 && kind <= 34 {
				parameters |= 1 << (kind - 32)
			}
		} else {
			idr = idr || header[0]&31 == 5
		}
	}
	if end != uint64(len(data)) {
		return nil
	}
	return &AccessUnit{data: data, table: table, codec: codec, idr: idr,
		recovery: codec == H264 && idr || codec == HEVC && irap && parameters == 7}
}

// FromLengths reuses an already validated normalizer's complete NAL table.
func FromLengths(codec Codec, data []byte, sizes []uint32) *AccessUnit {
	if len(sizes) == 0 || len(sizes) > MaxNALs {
		return nil
	}
	table := make([]NAL, len(sizes))
	var offset uint64
	for i, size := range sizes {
		if offset > uint64(len(data)) {
			return nil
		}
		table[i] = NAL{uint32(offset), size}
		offset += uint64(size)
	}
	return indexed(codec, data, table)
}

// Prepend indexes a caller-built parameter-set prefix without rescanning the AU.
func (a *AccessUnit) Prepend(data []byte, sizes ...uint32) *AccessUnit {
	if a == nil || len(sizes)+len(a.table) > MaxNALs {
		return nil
	}
	table := make([]NAL, 0, len(sizes)+len(a.table))
	var offset uint64
	for _, size := range sizes {
		if offset > uint64(len(data)) {
			return nil
		}
		table = append(table, NAL{uint32(offset), size})
		offset += uint64(size)
	}
	if offset+uint64(len(a.data)) != uint64(len(data)) {
		return nil
	}
	for _, n := range a.table {
		table = append(table, NAL{uint32(offset) + n.Offset, n.Size})
	}
	return indexed(a.codec, data, table)
}

// Matches binds metadata to the exact immutable view, never merely its size.
func (a *AccessUnit) Matches(data []byte, codec Codec) bool {
	return a != nil && a.codec == codec && len(data) == len(a.data) && len(data) != 0 && &data[0] == &a.data[0]
}

func (a *AccessUnit) Count() int        { return len(a.table) }
func (a *AccessUnit) Size(i int) uint32 { return a.table[i].Size }
func (a *AccessUnit) IDR() bool         { return a.idr }
func (a *AccessUnit) Recovery() bool    { return a.recovery }
func (a *AccessUnit) NALs() iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for _, n := range a.table {
			if !yield(a.data[n.Offset+4 : uint64(n.Offset)+uint64(n.Size)]) {
				return
			}
		}
	}
}
