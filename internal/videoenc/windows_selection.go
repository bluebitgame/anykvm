//go:build windows

package videoenc

import (
	"errors"
	"fmt"

	"anykvm/internal/logging"
)

// Desktop hardware must accept textures from the exact capture adapter.
// Only FFmpeg software encoding may read desktop pixels back as a last resort.
func selectWindowsEncoder(o Options, hardware []string,
	vendor func(Options, string) (Encoder, error),
	system func(Options, bool) (Encoder, error),
	library func(Options, string, string) (Encoder, error)) (Encoder, error) {
	var failures []error
	if o.WindowsAdapter.Set {
		hardware = nil
		if suffix := windowsVendorEncoder(o.WindowsAdapter.VendorID); suffix != "" {
			hardware = []string{o.Codec + "_" + suffix}
		}
	}
	try := func(name string, open func() (Encoder, error)) Encoder {
		e, err := open()
		if err == nil {
			return e
		}
		logging.Infof("videoenc: %s unavailable: %v", name, err)
		failures = append(failures, fmt.Errorf("%s: %w", name, err))
		return nil
	}
	for _, name := range hardware {
		if e := try(name, func() (Encoder, error) { return vendor(o, name) }); e != nil {
			logging.Infof("videoenc: selected %s adapter=%s", e.Name(), o.WindowsAdapter)
			return e, nil
		}
	}
	if o.QSV != (QSVOptions{}) {
		return nil, errors.Join(append(failures, fmt.Errorf("explicit QSV controls require native QSV"))...)
	}
	if o.LegacyQSVRDP && o.WindowsAdapter.Set && o.WindowsAdapter.VendorID == 0x8086 {
		return nil, errors.Join(append(failures, fmt.Errorf("RDP requires verified full-range BT.709 QSV texture encoding"))...)
	}
	if o.WindowsAdapter.Set {
		if e := try("Media Foundation D3D11 hardware", func() (Encoder, error) { return system(o, true) }); e != nil {
			if _, ok := e.(D3D11TextureEncoder); ok {
				logging.Infof("videoenc: selected %s adapter=%s (GPU texture fallback)", e.Name(), o.WindowsAdapter)
				return e, nil
			}
			e.Close()
			failures = append(failures, fmt.Errorf("Media Foundation hardware fallback cannot accept GPU textures"))
		}
		if o.Codec == "h264" {
			if e := try("libx264 desktop software fallback", func() (Encoder, error) { return library(o, "libx264", "") }); e != nil {
				if AllowsDesktopReadback(e) {
					logging.Infof("videoenc: desktop texture encoder unavailable; selected FFmpeg software encoding with CPU readback")
					return e, nil
				}
				e.Close()
				failures = append(failures, fmt.Errorf("desktop fallback did not identify itself as software encoding"))
			}
		}
		return nil, errors.Join(append(failures, fmt.Errorf("desktop adapter=%s requires GPU texture encoding; CPU readback/upload to hardware is disabled", o.WindowsAdapter))...)
	}
	if e := try("Media Foundation hardware", func() (Encoder, error) { return system(o, true) }); e != nil {
		return e, nil
	}
	if o.Codec == "h264" {
		if e := try("Media Foundation software", func() (Encoder, error) { return system(o, false) }); e != nil {
			return e, nil
		}
		if e := try("libx264", func() (Encoder, error) { return library(o, "libx264", "") }); e != nil {
			return e, nil
		}
	}
	return nil, errors.Join(failures...)
}

func windowsVendorEncoder(vendor uint32) string {
	switch vendor {
	case 0x10de:
		return "nvenc"
	case 0x1002:
		return "amf"
	case 0x8086:
		return "qsv"
	}
	return ""
}
