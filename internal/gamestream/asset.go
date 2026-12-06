package gamestream

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// Version app IDs when the cover format changes: Moonlight iOS never refreshes
// an existing host/app cover file. Keep host identity and pairing unchanged.
const machineArtworkVersion = "cover-v2"

// Cache each platform/title composition once, including concurrent requests.
var machineBoxArt sync.Map  // map[machineCoverKey]func() []byte
var webTargetCover sync.Map // map[string]func() []byte

type machineCoverKey struct{ platform, title string }

// MachineCoverPlatform resolves a platform key to embedded artwork. Unknown
// Linux distributions retain the generic Linux logo; other sources stay plain.
func MachineCoverPlatform(platform string) string {
	if _, ok := coverLogos()[platform]; !ok {
		if strings.HasPrefix(platform, "linux-") {
			platform = "linux"
		} else {
			platform = ""
		}
	}
	return platform
}

func machineBoxArtForPlatform(platform string) []byte {
	return machineBoxArtForTarget(platform, "")
}

func machineBoxArtForTarget(platform, title string) []byte {
	platform = MachineCoverPlatform(platform)
	generate, _ := machineBoxArt.LoadOrStore(machineCoverKey{platform, title}, sync.OnceValue(func() []byte {
		return renderMachineBoxArt(platform, title)
	}))
	return generate.(func() []byte)()
}

// MachineCoverPNG returns platform-only artwork. GameStream adds the target
// title; other frontends can use the same logo without a baked-in name.
func MachineCoverPNG(platform string) []byte { return machineBoxArtForPlatform(platform) }

// WebTargetCoverPNG renders the same platform logo assets as GameStream in a
// landscape composition for the browser target picker. The browser draws its
// target title separately, so this image keeps the platform logo centered.
func WebTargetCoverPNG(platform string) []byte {
	platform = MachineCoverPlatform(platform)
	generate, _ := webTargetCover.LoadOrStore(platform, sync.OnceValue(func() []byte {
		return renderWebTargetCover(platform)
	}))
	return generate.(func() []byte)()
}

func (s *Server) appAsset(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.URL.Query().Get("appid"))
	if err != nil {
		reply(w, 400, "Invalid app asset ID")
		return
	}
	apps, platforms, _ := s.targetSnapshot()
	for i, a := range apps {
		if a.ID == id {
			platform := ""
			if i < len(platforms) {
				platform = platforms[i]
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "private, max-age=86400")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Write(machineBoxArtForTarget(platform, a.Title))
			return
		}
	}
	reply(w, 404, "Unknown target app asset")
}
