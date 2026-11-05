package gamestream

import (
	"anykvm/internal/videodec"
	"fmt"
)

// Validate actual stream headers, never a synthetic encode/decode probe. Check
// subsequent SPS too so an encoder cannot silently change chroma after startup.
type chromaGuard struct{ verified bool }

func (g *chromaGuard) check(o streamOptions, au []byte) error {
	if !o.Chroma444 {
		return nil
	}
	for _, nal := range videodec.SplitNALs(au) {
		if len(nal) == 0 {
			continue
		}
		if o.Codec == "h264" && nal[0]&31 == 7 {
			info, err := videodec.ParseSPS(nal)
			if err != nil {
				return err
			}
			if info.Profile != 244 || info.Chroma != 3 || info.DepthLuma != 8 || info.DepthChroma != 8 {
				return fmt.Errorf("H.264 444 requested, encoder emitted profile=%d chroma=%d depth=%d/%d", info.Profile, info.Chroma, info.DepthLuma, info.DepthChroma)
			}
			g.verified = true
		} else if o.Codec == "hevc" && nal[0]>>1&63 == 33 {
			info, err := videodec.ParseHEVCSPS(nal)
			if err != nil {
				return err
			}
			if info.Profile != 4 || info.Chroma != 3 || info.DepthLuma != 8 || info.DepthChroma != 8 {
				return fmt.Errorf("HEVC444 requested, encoder emitted profile=%d chroma=%d depth=%d/%d", info.Profile, info.Chroma, info.DepthLuma, info.DepthChroma)
			}
			g.verified = true
		}
	}
	if !g.verified {
		return fmt.Errorf("%s 444 output has no validated SPS", o.Codec)
	}
	return nil
}
