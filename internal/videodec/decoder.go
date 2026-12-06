// Package videodec shares native H.264 decoding across network sources.
package videodec

import (
	"iter"
	"slices"

	"anykvm/internal/avmedia"
)

type Decoder interface {
	Decode([]byte) (*avmedia.Frame, error)
	Close()
}

func NewH264() (Decoder, error) {
	if d, err := newSystemVideoDecoder(); err == nil {
		return d, nil
	}
	d, err := avmedia.NewDecoder("h264")
	if err != nil {
		return nil, err
	}
	return d, nil
}

// SplitNALs accepts three-byte and four-byte Annex-B start codes.
func SplitNALs(data []byte) [][]byte {
	return slices.Collect(AnnexBNALs(data))
}

// AnnexBNALs yields NAL units as slices of data and stops when the caller does.
func AnnexBNALs(data []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		start := -1
		for i := 0; i+2 < len(data); i++ {
			if data[i] != 0 || data[i+1] != 0 {
				continue
			}
			prefix := 0
			if data[i+2] == 1 {
				prefix = 3
			} else if i+3 < len(data) && data[i+2] == 0 && data[i+3] == 1 {
				prefix = 4
			}
			if prefix == 0 {
				continue
			}
			if start >= 0 && !yield(data[start:i]) {
				return
			}
			start = i + prefix
			i = start - 1
		}
		if start >= 0 && start < len(data) {
			yield(data[start:])
		}
	}
}
