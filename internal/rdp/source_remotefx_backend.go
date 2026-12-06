package rdp

import (
	"fmt"
	"os"
	"sync"

	"anykvm/internal/logging"
)

// Select once, independently of the downstream Progressive encoder. Both
// implementations consume the complete update synchronously.
var sourceFXOnce sync.Once
var sourceFXDecode sourceFXDecoder
var sourceFXBackend string

type sourceFXDecoder func(*sourceSurface, []byte) error

func selectSourceFXDecoder(mode string) (sourceFXDecoder, string) {
	decode, name, err := nativeSourceFXDecoder(mode)
	if err == nil {
		return decode, name
	}
	return func(*sourceSurface, []byte) error { return fmt.Errorf("RemoteFX decoder: %w", err) }, "unavailable: " + mode
}

func validFXSurface(sf *sourceSurface) bool {
	return sf != nil && sf.w > 0 && sf.h > 0 && sf.w <= 8192 && sf.h <= 8192 &&
		sf.w*sf.h <= 16<<20 && len(sf.pixels) >= sf.w*sf.h*4
}

func sourceRemoteFX(sf *sourceSurface, b []byte) error {
	sourceFXOnce.Do(func() {
		// Windows service startup applies its saved environment after package
		// initialization. Delay selection until a real source needs decoding.
		sourceFXDecode, sourceFXBackend = selectSourceFXDecoder(os.Getenv("ANYKVM_RDP_REMOTEFX_DECODER"))
		logging.Infof("rdp: source RemoteFX decoder=%s", sourceFXBackend)
	})
	return sourceFXDecode(sf, b)
}
