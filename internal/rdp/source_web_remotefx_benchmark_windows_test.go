//go:build cgo && windows

package rdp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const webFXMarker = uint32(0xa5000000)

// SystemProcessInformation exposes cumulative 100 ns CPU counters without
// opening or changing the protected service process. These are the same
// counters reported by Win32_Process.UserModeTime/KernelModeTime.
type webFXProcessStats struct {
	CPUSeconds float64 `json:"cpuSeconds"`
	WorkingSet uint64  `json:"workingSet"`
	Private    uint64  `json:"privateBytes"`
	Handles    uint32  `json:"handles"`
}

func webFXProcessUsage(pids map[int]bool) (map[int]webFXProcessStats, error) {
	query := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQuerySystemInformation")
	size := 1 << 20
	for attempt := 0; attempt < 4; attempt++ {
		buffer := make([]byte, size)
		var needed uint32
		status, _, _ := query.Call(5, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), uintptr(unsafe.Pointer(&needed)))
		if uint32(status) == 0xc0000004 {
			size = int(needed) + 65536
			if size > 16<<20 {
				return nil, fmt.Errorf("process counter buffer limit")
			}
			continue
		}
		if status != 0 {
			return nil, fmt.Errorf("process CPU query status %#x", status)
		}
		result := make(map[int]webFXProcessStats)
		for offset := 0; offset+96 <= len(buffer); {
			pidOffset := 80
			processID := uint64(0)
			if unsafe.Sizeof(uintptr(0)) == 4 {
				pidOffset = 68
				processID = uint64(binary.LittleEndian.Uint32(buffer[offset+pidOffset:]))
			} else {
				processID = binary.LittleEndian.Uint64(buffer[offset+pidOffset:])
			}
			if pids[int(processID)] {
				user := binary.LittleEndian.Uint64(buffer[offset+40:])
				kernel := binary.LittleEndian.Uint64(buffer[offset+48:])
				stats := webFXProcessStats{CPUSeconds: float64(user+kernel) / 1e7}
				if unsafe.Sizeof(uintptr(0)) == 8 && offset+208 <= len(buffer) {
					stats.WorkingSet = binary.LittleEndian.Uint64(buffer[offset+144:])
					stats.Private = binary.LittleEndian.Uint64(buffer[offset+200:])
					stats.Handles = binary.LittleEndian.Uint32(buffer[offset+96:])
				}
				result[int(processID)] = stats
			}
			next := int(binary.LittleEndian.Uint32(buffer[offset:]))
			if next == 0 {
				break
			}
			if next < 96 || next > len(buffer)-offset {
				return nil, fmt.Errorf("invalid process counter entry")
			}
			offset += next
		}
		return result, nil
	}
	return nil, fmt.Errorf("process CPU query did not converge")
}

func webFXServiceCPU(pid int) (float64, error) {
	stats, err := webFXProcessUsage(map[int]bool{pid: true})
	if err != nil {
		return 0, err
	}
	value, ok := stats[pid]
	if !ok {
		return 0, fmt.Errorf("service process %d missing", pid)
	}
	return value.CPUSeconds, nil
}

func runWebRemoteFXBrowserBenchmark(t *testing.T, upstream *Server, user, password string) {
	t.Helper()
	out := os.Getenv("ANYKVM_WEB_REMOTEFX_ARTIFACTS")
	if out == "" {
		t.Fatal("Set ANYKVM_WEB_REMOTEFX_ARTIFACTS to the artifact directory")
	}
	pid, err := strconv.Atoi(os.Getenv("ANYKVM_TEST_SERVICE_PID"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = webFXServiceCPU(pid); err != nil {
		t.Fatal(err)
	}
	fps := 5
	if value := os.Getenv("ANYKVM_WEB_REMOTEFX_FPS"); value != "" {
		fps, err = strconv.Atoi(value)
		if err != nil || fps < 2 || fps > 30 {
			t.Fatal("ANYKVM_WEB_REMOTEFX_FPS must be between 2 and 30")
		}
	}
	encoder, err := newSerialNativeProgressive("native", 6)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.close()
	codec := encoder.(*cProgressive)
	encodeTile := func(pixels []byte, x, y int) []byte {
		data, e := codec.encodeTiles(pixels, 64, 64, []bitmapRect{{0, 0, 64, 64}}, progressiveBGRA, 0, false, nil)
		if e != nil {
			t.Fatal(e)
		}
		tile := join(u16(0xcac3), u32(uint32(len(data)-3)), data[6:13], data[14:20], data[22:])
		le.PutUint16(tile[9:], uint16(x))
		le.PutUint16(tile[11:], uint16(y))
		return tile
	}
	var scenes = map[string][][]byte{}
	for _, kind := range []string{"desktop", "noise"} {
		pixels := make([]byte, 512*512*4)
		rng := rand.New(rand.NewSource(7351))
		for y := 0; y < 512; y++ {
			for x := 0; x < 512; x++ {
				i := (y*512 + x) * 4
				v := byte(230)
				if y%64 < 12 {
					v = 70
				} else if y%13 < 7 && x%9 < 3 {
					v = 35
				}
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = v, v, v, 255
				if kind == "noise" {
					rng.Read(pixels[i : i+3])
				}
			}
		}
		tilePixels := func(x, y int) []byte {
			tile := make([]byte, 64*64*4)
			for row := 0; row < 64; row++ {
				copy(tile[row*64*4:], pixels[((y*64+row)*512+x*64)*4:((y*64+row)*512+x*64+64)*4])
			}
			return tile
		}
		base := make([][]byte, 64)
		for i := range base {
			base[i] = encodeTile(tilePixels(i%8, i/8), i%8, i/8)
		}
		full, sparse := make([][]byte, 64), make([][]byte, 64)
		for index := 0; index < 64; index++ {
			tile := tilePixels(0, 0)
			marker := webFXMarker | uint32(index)
			for y := 0; y < 8; y++ {
				for bit := 0; bit < 32; bit++ {
					v := byte(0)
					if marker&(1<<bit) != 0 {
						v = 255
					}
					for dx := 0; dx < 2; dx++ {
						j := (y*64 + bit*2 + dx) * 4
						tile[j], tile[j+1], tile[j+2] = v, v, v
					}
				}
			}
			base[0] = encodeTile(tile, 0, 0)
			full[index] = sourceFXTestWire(512, 512, 1, bytes.Repeat([]byte{0x66}, 5), base...)
			le.PutUint16(full[index], 1)
			sparse[index] = sourceFXTestWire(512, 512, 1, bytes.Repeat([]byte{0x66}, 5), base[0])
			le.PutUint16(sparse[index], 1)
		}
		scenes[kind] = full
		if kind == "desktop" {
			scenes["sparse"] = sparse
			scenes["sparse"][0] = full[0]
		}
	}
	type sceneState struct {
		sync.Mutex
		Scene      string
		Active     bool
		Generation int
		Counter    int
		Sent       map[uint32]float64
	}
	state := &sceneState{Scene: "desktop", Sent: map[uint32]float64{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/scene", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Scene  string
			Active bool
		}
		if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&request) != nil || scenes[request.Scene] == nil {
			http.Error(w, "invalid scene", 400)
			return
		}
		state.Lock()
		state.Scene, state.Active = request.Scene, request.Active
		state.Generation++
		state.Counter = 0
		state.Sent = map[uint32]float64{}
		state.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "now": float64(time.Now().UnixMicro()) / 1000})
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		pids := map[int]bool{pid: true}
		for _, value := range strings.Split(r.URL.Query().Get("pids"), ",") {
			if len(pids) > 32 {
				http.Error(w, "process limit", 400)
				return
			}
			if processID, e := strconv.Atoi(value); e == nil && processID > 0 {
				pids[processID] = true
			}
		}
		usage, e := webFXProcessUsage(pids)
		if e != nil || usage[pid].CPUSeconds == 0 {
			http.Error(w, "service metrics unavailable", 500)
			return
		}
		state.Lock()
		defer state.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"cpuSeconds": usage[pid].CPUSeconds, "service": usage[pid], "processes": usage, "sentCount": state.Counter, "sent": state.Sent, "now": float64(time.Now().UnixMicro()) / 1000})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	control := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	go control.Serve(listener)
	defer control.Close()
	stop := make(chan struct{})
	finished := make(chan struct{})
	defer func() { close(stop); <-finished }()
	go func() {
		defer close(finished)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		var lastPeer *client
		lastScene := ""
		generation := -1
		next := time.Time{}
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			upstream.mu.Lock()
			peer := upstream.active
			upstream.mu.Unlock()
			if peer == nil {
				lastPeer = nil
				continue
			}
			peer.lifeMu.Lock()
			ready := peer.ready
			peer.lifeMu.Unlock()
			if !ready {
				continue
			}
			state.Lock()
			kind, active, gen := state.Scene, state.Active, state.Generation
			index := 0
			changed := generation != gen
			if changed {
				next = time.Time{}
				generation = gen
			}
			newPeer := peer != lastPeer || kind != lastScene
			if !newPeer {
				if !active || time.Now().Before(next) {
					state.Unlock()
					continue
				}
				state.Counter++
				index = (state.Counter-1)%63 + 1
			}
			wire := scenes[kind][index]
			stamp := time.Now()
			if index > 0 {
				state.Sent[webFXMarker|uint32(index)] = float64(stamp.UnixMicro()) / 1000
			}
			state.Unlock()
			id := peer.nextGraphicsFrame()
			packet := join(graphicsStartFrame(id, stamp), gfxPDU(1, wire), gfxPDU(0xc, u32(id)))
			if e := peer.sendGraphicsFrame(packet, id, true); e != nil {
				lastPeer = nil
				continue
			}
			lastPeer = peer
			lastScene = kind
			next = stamp.Add(time.Second / time.Duration(fps))
		}
	}()
	node := os.Getenv("ANYKVM_TEST_NODE")
	if node == "" {
		node, err = exec.LookPath("node")
		if err != nil {
			t.Fatal(err)
		}
	}
	input, _ := json.Marshal(map[string]any{"control": "http://" + listener.Addr().String(), "url": "https://127.0.0.1:8443/target/RemoteFX%20browser%20validation", "user": user, "password": password, "artifacts": out, "fps": fps, "smoke": os.Getenv("ANYKVM_WEB_REMOTEFX_SMOKE") == "1"})
	driver := os.Getenv("ANYKVM_WEB_REMOTEFX_DRIVER")
	if driver == "" {
		driver = filepath.Join("..", "..", "build", "local-tools", "web-remotefx", "benchmark_web_remotefx.cjs")
	}
	if _, err := os.Stat(driver); err != nil {
		t.Skipf("local browser benchmark driver unavailable (%s): %v", driver, err)
	}
	cmd := exec.Command(node, driver)
	cmd.Stdin = bytes.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	result, err := cmd.CombinedOutput()
	os.WriteFile(filepath.Join(out, "service-browser.log"), result, 0644)
	if err != nil {
		t.Fatalf("installed browser test: %v\n%s", err, result)
	}
	t.Logf("installed-service browser comparison completed; service PID %d; results %s", pid, filepath.Join(out, "comparison.json"))
}
