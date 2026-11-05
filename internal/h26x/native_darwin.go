//go:build darwin && cgo

package h26x

import "unsafe"

// FromNative copies the encoder's boundary table while its packet lease is live.
// Data still borrows the lease. Unindexed packets use the caller's normal parser.
func FromNative(codec string, data []byte, table unsafe.Pointer, count uint64) *AccessUnit {
	if table == nil || count == 0 || count > MaxNALs {
		return nil
	}
	var kind Codec
	switch codec {
	case "h264":
		kind = H264
	case "hevc":
		kind = HEVC
	default:
		return nil
	}
	return New(kind, data, unsafe.Slice((*NAL)(table), int(count)))
}
