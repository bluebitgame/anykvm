//go:build cgo

package gamestream

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/rdp"
	"anykvm/internal/videodec"
)

// The paired-service fixture owns exact configuration restoration. Only the
// loopback RDP server receives traffic; the actual installed service composes
// the tiles and sends its native encoder output over Moonlight's UDP transport.
func verifyInstalledRemoteFXGPU(t *testing.T, upstream *rdp.Server, videoReply string, ready <-chan struct{}, connection int) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(8 * time.Second):
		t.Fatal("GPU fixture upstream did not start")
	}
	header := func(name string) string {
		for _, line := range strings.Split(videoReply, "\r\n") {
			if key, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(key, name) {
				return strings.TrimSpace(value)
			}
		}
		t.Fatalf("missing RTSP header %s", name)
		return ""
	}
	var port int
	if _, err := fmt.Sscanf(header("Transport"), "server_port=%d", &port); err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := peer.WriteToUDP(append([]byte(header("X-SS-Ping-Payload")), 0, 0, 0, 1), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); err != nil {
		t.Fatal(err)
	}
	wire, err := os.ReadFile(os.Getenv("ANYKVM_RFX_GPU_FIXTURE_WIRE"))
	if err != nil {
		t.Fatal(err)
	}
	u16 := func(v uint16) []byte { p := make([]byte, 2); binary.LittleEndian.PutUint16(p, v); return p }
	u32 := func(v uint32) []byte { p := make([]byte, 4); binary.LittleEndian.PutUint32(p, v); return p }
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	gfx := func(kind uint16, b []byte) []byte { return join(u16(kind), u16(0), u32(uint32(8+len(b))), b) }
	reset := make([]byte, 332)
	binary.LittleEndian.PutUint32(reset, 640)
	binary.LittleEndian.PutUint32(reset[4:], 480)
	binary.LittleEndian.PutUint32(reset[8:], 1)
	setup := join(gfx(0xe, reset), gfx(9, join(u16(1), u16(640), u16(480), []byte{0x20})))
	mapping := gfx(0xf, join(u16(1), u16(0), u32(0), u32(0)))
	var clearWire, progressiveWire []byte
	if path := os.Getenv("ANYKVM_CLEAR_GPU_FIXTURE_DIR"); path != "" {
		clearWire, err = os.ReadFile(filepath.Join(path, "clear-wire.bin"))
		if err != nil {
			t.Fatal(err)
		}
		progressiveWire, err = os.ReadFile(filepath.Join(path, "progressive-wire.bin"))
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(clearWire) == 0 {
		setup = append(setup, mapping...)
	}
	push := func(commands []byte) {
		upstream.PushFrame(bridge.Frame{Format: capture.FormatRDPGFX, Data: commands, Width: 640, Height: 480, RDPStreamID: uint64(connection + 1), CapturedAt: time.Now()})
		time.Sleep(100 * time.Millisecond)
	}
	for i := uint32(1); i <= 3; i++ {
		update := gfx(1, wire)
		if len(clearWire) > 0 {
			if i == 1 {
				update = gfx(1, clearWire)
			} else if i == 2 {
				update = gfx(2, progressiveWire)
			}
		}
		if i == 1 && len(clearWire) > 0 {
			copyRect := func(x, y, w, h int, points ...[2]int) []byte {
				body := join(u16(1), u16(1), u16(uint16(x)), u16(uint16(y)), u16(uint16(x+w)), u16(uint16(y+h)), u16(uint16(len(points))))
				for _, point := range points {
					body = append(body, join(u16(uint16(point[0])), u16(uint16(point[1])))...)
				}
				return gfx(5, body)
			}
			fillRect := func(x, y, w, h int, color uint32) []byte {
				return gfx(4, join(u16(1), u32(color), u16(1), u16(uint16(x)), u16(uint16(y)), u16(uint16(x+w)), u16(uint16(y+h))))
			}
			// Seed an unmapped previous frame before testing frame-based Copy.
			// Hidden setup frames must not replace the first verified video IDR.
			push(join(setup, gfx(0xb, join(u32(0), u32(0))), update, gfx(0xc, u32(0))))
			update = nil
			// Explicit stress mode copies the completed previous image. No fresh
			// full-screen tile may pre-cover the workload in the depth buffer.
			if value := os.Getenv("ANYKVM_RFX_GPU_COPY_CYCLES"); value != "" {
				cycles, err := strconv.Atoi(value)
				if err != nil || cycles < 1 || cycles > 128 {
					t.Fatal("invalid GPU copy stress count")
				}
				for n := 0; n < cycles; n++ {
					update = append(update, copyRect(0, 0, 512, 384, [2]int{32, 32})...)
					update = append(update, copyRect(32, 32, 512, 384, [2]int{0, 0})...)
				}
				push(join(gfx(0xb, join(u32(0), u32(1))), update, gfx(0xc, u32(1))))
				update = nil
				t.Logf("installed_service_copy_cycles=%d self_copy_commands=%d", cycles, 2*cycles)
			}
			seed := join(fillRect(0, 0, 640, 480, 0x0095491f), fillRect(256, 256, 32, 32, 0x002040c0))
			push(join(gfx(0xb, join(u32(0), u32(2))), seed, gfx(0xc, u32(2))))
			setup = mapping
			// Cache a brown region, restore it over a changed destination, and
			// copy the red region from the completed previous frame to two targets.
			update = append(update, gfx(6, join(u16(1), u32(1), u32(0), u16(7), u16(0), u16(0), u16(32), u16(32)))...)
			update = append(update, fillRect(256, 256, 32, 32, 0x002040c0)...)
			update = append(update, fillRect(500, 250, 32, 32, 0x002040c0)...)
			update = append(update, gfx(7, join(u16(7), u16(1), u16(1), u16(500), u16(250)))...)
			update = append(update, copyRect(248, 248, 40, 40, [2]int{260, 260}, [2]int{274, 274})...)
		}
		id := i + 2
		commands := join(gfx(0xb, join(u32(0), u32(id))), update, gfx(0xc, u32(id)))
		if i == 1 {
			commands = join(setup, commands)
		}
		push(commands)
	}
	au, _, _ := receivePassivePicture(t, peer, 1024)
	var info videodec.H264Info
	for nal := range videodec.AnnexBNALs(au) {
		if len(nal) > 0 && nal[0]&31 == 7 {
			info, err = videodec.ParseSPS(nal)
			break
		}
	}
	if err != nil || info.Width != 640 || info.Height != 480 || !isRecoveryFrame(au, capture.FormatH264) {
		t.Fatalf("GPU service output is not a valid 640x480 IDR: %+v %v", info, err)
	}
	if len(clearWire) > 0 {
		decoder := os.Getenv("ANYKVM_RFX_GPU_FIXTURE_DECODER")
		if decoder == "" {
			t.Fatal("mixed GPU service fixture requires an independent H.264 decoder")
		}
		decode := exec.Command(decoder, "-v", "error", "-f", "h264", "-i", "pipe:0", "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
		decode.Stdin = bytes.NewReader(au)
		var stderr bytes.Buffer
		decode.Stderr = &stderr
		pixels, err := decode.Output()
		if err != nil || len(pixels) != 640*480*3 {
			t.Fatalf("decode GPU service picture: %v bytes=%d %s", err, len(pixels), stderr.Bytes())
		}
		// This rectangle remains ClearCodec's known background after the two
		// tile updates. A valid black waiting IDR must fail this check.
		for y := 300; y < 450; y += 31 {
			for x := 300; x < 620; x += 37 {
				if x < 320 && y < 320 {
					continue
				}
				for c, want := range []int{149, 73, 31} {
					if got := int(pixels[(y*640+x)*3+c]); got < want-8 || got > want+8 {
						t.Fatalf("GPU service pixel (%d,%d) channel=%d got=%d want=%d; source picture was not delivered", x, y, c, got, want)
					}
				}
			}
		}
		for _, sample := range []struct {
			x, y int
			rgb  [3]int
		}{{292, 292, [3]int{32, 64, 192}}, {304, 304, [3]int{32, 64, 192}}, {516, 266, [3]int{149, 73, 31}}} {
			for c, want := range sample.rgb {
				if got := int(pixels[(sample.y*640+sample.x)*3+c]); got < want-15 || got > want+15 {
					t.Fatalf("GPU copy/cache pixel (%d,%d) channel=%d got=%d want=%d", sample.x, sample.y, c, got, want)
				}
			}
		}
		t.Log("independent_H264_decoded_ClearCodec_background_pixels_verified=true")
		t.Log("independent_H264_decoded_overlap_multi_target_and_cache_snapshot_verified=true")
	}
	if path := os.Getenv("ANYKVM_RFX_GPU_FIXTURE_OUTPUT"); path != "" {
		if err := os.WriteFile(fmt.Sprintf("%s-%d.h264", path, connection+1), au, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("installed_service_connection=%d RemoteFX_CPU_tiles_to_GPU_to_native_H264_to_Moonlight_UDP=true access_unit_bytes=%d", connection+1, len(au))
	if len(clearWire) > 0 {
		t.Logf("installed_service_connection=%d mixed_ClearCodec_Progressive_RemoteFX_GPU_pipeline=true", connection+1)
	}
}
