//go:build windows && cgo

package gpuconv

import (
	"bytes"
	"math/rand"
	"os"
	"testing"
	"time"
)

func rfxTestComposer(t *testing.T) *remoteFXComposer {
	t.Helper()
	c, err := newRemoteFXComposer()
	if err != nil {
		if os.Getenv("ANYKVM_TEST_REMOTEFX_GPU") != "1" {
			t.Skipf("D3D11 compositor unavailable: %v", err)
		}
		t.Fatal(err)
	}
	p := c.(*remoteFXComposer)
	t.Cleanup(p.Close)
	return p
}
func rfxCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRemoteFXGPURectangleViewportEdges(t *testing.T) {
	p := rfxTestComposer(t)
	const w, h = 8192, 5
	rfxCheck(t, p.Surface(1, w, h))
	rfxCheck(t, p.Surface(2, 3, 2))
	want := make([]byte, w*h*4)
	rand.New(rand.NewSource(4091)).Read(want)
	rfxCheck(t, p.Pixels(1, 0, 0, w, h, want))
	cache := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12,
		13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24}
	rfxCheck(t, p.Pixels(2, 0, 0, 3, 2, cache))
	rfxCheck(t, p.Copy(2, 1, 0, 0, 3, 2, w-3, h-2))
	for y := 0; y < 2; y++ {
		copy(want[((h-2+y)*w+w-3)*4:], cache[y*12:(y+1)*12])
	}
	rfxCheck(t, p.Copy(1, 1, w-3, h-2, 3, 2, 1, 1))
	for y := 0; y < 2; y++ {
		copy(want[((1+y)*w+1)*4:], cache[y*12:(y+1)*12])
	}
	_, owner, err := p.Snapshot(nil, 1, w, h, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer owner.Release()
	actual, err := p.readback(0, w, h)
	rfxCheck(t, err)
	if !bytes.Equal(actual, want) {
		for i := range want {
			if actual[i] != want[i] {
				t.Fatalf("rectangle pixel %d,%d channel %d: %d want %d", i/4%w, i/4/w, i%4, actual[i], want[i])
			}
		}
	}
}

func TestRemoteFXGPUFrameDepthCoverage(t *testing.T) {
	p := rfxTestComposer(t)
	const w, h = 17, 11
	rfxCheck(t, p.Surface(1, w, h))
	rfxCheck(t, p.Surface(0x10007, 4, 4))
	previous := make([]byte, w*h*4)
	rand.New(rand.NewSource(741)).Read(previous)
	rfxCheck(t, p.Pixels(1, 0, 0, w, h, previous))
	want := bytes.Clone(previous)
	covered := make([]bool, w*h)
	copyPrevious := func(sx, sy, cw, ch, dx, dy int) {
		for y := 0; y < ch; y++ {
			for x := 0; x < cw; x++ {
				dst := (dy+y)*w + dx + x
				if !covered[dst] {
					src := (sy+y)*w + sx + x
					copy(want[dst*4:dst*4+4], previous[src*4:src*4+4])
					covered[dst] = true
				}
			}
		}
		rfxCheck(t, p.Copy(1, 1, sx, sy, cw, ch, dx, dy))
	}
	rfxCheck(t, p.BeginFrame())
	copyPrevious(0, 0, 6, 5, 2, 2)
	copyPrevious(2, 2, 6, 5, 10, 5) // Read the previous frame, not the first Copy.
	patch := bytes.Repeat([]byte{11, 27, 99, 51}, 4)
	rfxCheck(t, p.Pixels(1, 3, 3, 2, 2, patch))
	for y := 3; y < 5; y++ {
		for x := 3; x < 5; x++ {
			copy(want[(y*w+x)*4:], patch[:4])
		}
	}
	copyPrevious(8, 0, 6, 5, 2, 2) // Filled pixels reject subsequent Copy draws.
	rfxCheck(t, p.Store(1, 0x10007, 0, 0, 4, 4))
	cache := make([]byte, 4*4*4)
	for y := 0; y < 4; y++ {
		copy(cache[y*16:], want[y*w*4:y*w*4+16])
	}
	copyPrevious(10, 0, 2, 2, 0, 0) // Cache materialization must not claim holes.
	rfxCheck(t, p.Copy(0x10007, 1, 0, 0, 4, 4, 13, 0))
	for y := 0; y < 4; y++ {
		copy(want[(y*w+13)*4:], cache[y*16:y*16+16])
	}
	rfxCheck(t, p.EndFrame())
	check := func(slot uint32) {
		_, owner, err := p.Snapshot(nil, 1, w, h, 0, 0, CursorOverlay{})
		rfxCheck(t, err)
		defer owner.Release()
		actual, err := p.readback(slot, w, h)
		rfxCheck(t, err)
		if !bytes.Equal(actual, want) {
			for i := range want {
				if actual[i] != want[i] {
					t.Fatalf("depth coverage pixel %d,%d channel %d: %d want %d", i/4%w, i/4/w, i%4, actual[i], want[i])
				}
			}
		}
	}
	check(0)
	previous = bytes.Clone(want)
	clear(covered)
	rfxCheck(t, p.BeginFrame())
	copyPrevious(13, 0, 2, 2, 3, 3)
	rfxCheck(t, p.EndFrame())
	check(1)
}

func TestRemoteFXGPUFrameDepthTilePriority(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(1, 64, 64))
	rfxCheck(t, p.Fill(1, 0, 0, 64, 64, 0x00010203))
	rfxCheck(t, p.BeginFrame())
	rfxCheck(t, p.Copy(1, 1, 0, 0, 64, 64, 0, 0))
	rfxCheck(t, p.uploadPlanes(1, make([]int16, 3*4096), 0, 0, 3, 7, 61, 59))
	rfxCheck(t, p.uploadPlanes32(1, make([]int32, 3*4096)))
	rfxCheck(t, p.Copy(1, 1, 0, 0, 64, 64, 0, 0))
	rfxCheck(t, p.Fill(1, 11, 13, 3, 5, 0x0000ff00))
	rfxCheck(t, p.EndFrame())
	_, owner, err := p.Snapshot(nil, 1, 64, 64, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer owner.Release()
	actual, err := p.readback(0, 64, 64)
	rfxCheck(t, err)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			want := []byte{128, 128, 128, 255}
			if x >= 11 && x < 14 && y >= 13 && y < 18 {
				want = []byte{0, 255, 0, 255}
			}
			if !bytes.Equal(actual[(y*64+x)*4:(y*64+x+1)*4], want) {
				t.Fatalf("tile depth pixel %d,%d differs", x, y)
			}
		}
	}
}

func TestRemoteFXGPUPlaneParity(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(7, 71, 67))
	rng := rand.New(rand.NewSource(73))
	planes := make([]int16, 3*4096)
	for i := range planes {
		planes[i] = int16(rng.Intn(65536) - 32768)
	}
	for i, v := range []int16{-32768, -4096, -1, 0, 1, 4095, 32767} {
		planes[i], planes[4096+i], planes[8192+i] = v, v, v
	}
	rfxCheck(t, p.uploadPlanes(7, planes, 7, 3, 7, 3, 71, 67))
	s, lease, err := p.Snapshot(nil, 7, 75, 70, 2, 1, CursorOverlay{})
	rfxCheck(t, err)
	defer lease.Release()
	rfxCheck(t, s.Validate())
	actual, err := p.readback(0, 75, 70)
	rfxCheck(t, err)
	clamp := func(v int64) byte {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return byte(v)
	}
	for y := 0; y < 70; y++ {
		for x := 0; x < 75; x++ {
			want := [4]byte{0, 0, 0, 255}
			if x >= 9 && x < 73 && y >= 4 && y < 68 {
				i := (y-4)*64 + x - 9
				yy := (int64(planes[i]) + 4096) * 65536
				cb, cr := int64(planes[4096+i]), int64(planes[8192+i])
				want = [4]byte{clamp((yy + 116130*cb) >> 21), clamp((yy - 22554*cb - 46802*cr) >> 21), clamp((yy + 91881*cr) >> 21), 255}
			}
			i := (y*75 + x) * 4
			if !bytes.Equal(actual[i:i+4], want[:]) {
				t.Fatalf("pixel %d,%d: %v want %v", x, y, actual[i:i+4], want)
			}
		}
	}
}

func TestRemoteFXGPUWideInputParity(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(1, 64, 64))
	rng := rand.New(rand.NewSource(97))
	planes := make([]int32, 3*4096)
	for i := range planes {
		planes[i] = int32(rng.Uint32())
	}
	for i, v := range []int32{-2147483648, -4096, 0, 2147483647} {
		planes[i] = v
	}
	rfxCheck(t, p.uploadPlanes32(1, planes))
	_, owner, err := p.Snapshot(nil, 1, 64, 64, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer owner.Release()
	pixels, err := p.readback(0, 64, 64)
	rfxCheck(t, err)
	clamp := func(v int64) byte {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return byte(v)
	}
	for i := 0; i < 4096; i++ {
		yy := (int64(planes[i]) + 4096) * 65536
		cb, cr := int64(planes[i+4096]), int64(planes[i+8192])
		want := []byte{clamp((yy + 116130*cb) >> 21), clamp((yy - 22554*cb - 46802*cr) >> 21), clamp((yy + 91881*cr) >> 21), 255}
		if !bytes.Equal(pixels[4*i:4*i+4], want) {
			t.Fatalf("32-bit plane pixel %d=%v want %v", i, pixels[4*i:4*i+4], want)
		}
	}
}

func TestRemoteFXGPUBatchOwnershipAndBoundaries(t *testing.T) {
	p := rfxTestComposer(t)
	const w, h = 129, 73
	rfxCheck(t, p.Surface(1, w, h))
	rfxCheck(t, p.Surface(2, 64, 64))
	rfxCheck(t, p.Surface(0x10005, 8, 8))
	rfxCheck(t, p.Fill(1, 0, 0, w, h, 0x00102030))
	want := bytes.Repeat([]byte{0x30, 0x20, 0x10, 255}, w*h)
	paint := func(l, top, r, b int, color byte) {
		for y := top; y < b; y++ {
			for x := l; x < r; x++ {
				copy(want[(y*w+x)*4:], []byte{color, color, color, 255})
			}
		}
	}
	planes := make([]int16, 3*4096)
	setLuma := func(color int) {
		for i := 0; i < 4096; i++ {
			planes[i] = int16((color - 128) * 32)
		}
	}
	rfxCheck(t, p.BeginFrame())
	rfxCheck(t, p.uploadPlanes(1, planes, 0, 0, 3, 5, 61, 59))
	paint(3, 5, 61, 59, 128)
	setLuma(192)
	rfxCheck(t, p.uploadPlanes(1, planes, 64, 0, 67, 7, 125, 61))
	paint(67, 7, 125, 61, 192)
	// Reusing the decoder's buffer must not change already queued rectangles.
	setLuma(64)
	rfxCheck(t, p.uploadPlanes(2, planes, 0, 0, 1, 1, 63, 63))
	rfxCheck(t, p.Store(1, 0x10005, 3, 5, 8, 8))
	rfxCheck(t, p.uploadPlanes(1, planes, 0, 0, 3, 5, 11, 13))
	rfxCheck(t, p.Copy(0x10005, 1, 0, 0, 8, 8, 3, 5))
	// Cross the native batch capacity while changing the same borrowed buffer.
	for i := 0; i < 520; i++ {
		x, y, color := i%w, 64+i/w, i%256
		setLuma(color)
		rfxCheck(t, p.uploadPlanes(1, planes, x, y, x, y, x+1, y+1))
		paint(x, y, x+1, y+1, byte(color))
	}
	rfxCheck(t, p.EndFrame())
	_, owner, err := p.Snapshot(nil, 1, w, h, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer owner.Release()
	actual, err := p.readback(0, w, h)
	rfxCheck(t, err)
	if !bytes.Equal(actual, want) {
		for i := range want {
			if actual[i] != want[i] {
				t.Fatalf("batch pixel %d,%d channel %d=%d want %d", i/4%w, i/4/w, i%4, actual[i], want[i])
			}
		}
	}
	_, second, err := p.Snapshot(nil, 2, 64, 64, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer second.Release()
	actual, err = p.readback(1, 64, 64)
	rfxCheck(t, err)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			color := byte(0)
			if x >= 1 && x < 63 && y >= 1 && y < 63 {
				color = 64
			}
			if !bytes.Equal(actual[(y*64+x)*4:(y*64+x+1)*4], []byte{color, color, color, 255}) {
				t.Fatalf("batch surface switch pixel %d,%d differs", x, y)
			}
		}
	}
}

func TestRemoteFXGPUCursorAndLease(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(1, 8, 8))
	rfxCheck(t, p.Fill(1, 0, 0, 8, 8, 0x00302010))
	cursor := CursorOverlay{Width: 1, Height: 1, X: 3, Y: 4, HotX: 1, HotY: 1, Image: []byte{200, 100, 50, 128}}
	_, first, err := p.Snapshot(nil, 1, 8, 8, 0, 0, cursor)
	rfxCheck(t, err)
	defer first.Release()
	a, err := p.readback(0, 8, 8)
	rfxCheck(t, err)
	i := (3*8 + 2) * 4
	want := []byte{108, 66, 49, 255}
	for k := 0; k < 4; k++ {
		d := int(a[i+k]) - int(want[k])
		if d < -1 || d > 1 {
			t.Fatalf("alpha pixel=%v want~%v", a[i:i+4], want)
		}
	}
	// Classic XOR inversion uses the clean desktop, not a cursor from last frame.
	cursor.Image = []byte{255, 255, 255, 0}
	cursor.ANDMask = []byte{255}
	cursor.X = 6
	_, second, err := p.Snapshot(nil, 1, 8, 8, 0, 0, cursor)
	rfxCheck(t, err)
	defer second.Release()
	b, err := p.readback(1, 8, 8)
	rfxCheck(t, err)
	if !bytes.Equal(b[i:i+4], []byte{16, 32, 48, 255}) {
		t.Fatal("cursor trail", b[i:i+4])
	}
	j := (3*8 + 5) * 4
	if !bytes.Equal(b[j:j+4], []byte{239, 223, 207, 255}) {
		t.Fatal("inversion", b[j:j+4])
	}
	rfxCheck(t, p.Fill(1, 0, 0, 8, 8, 0x00090807))
	_, hidden, err := p.Snapshot(nil, 1, 8, 8, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer hidden.Release()
	again, err := p.readback(0, 8, 8)
	rfxCheck(t, err)
	if !bytes.Equal(a, again) {
		t.Fatal("leased snapshot mutated")
	}
	h, err := p.readback(2, 8, 8)
	rfxCheck(t, err)
	if !bytes.Equal(h[i:i+4], []byte{7, 8, 9, 255}) {
		t.Fatal("hidden", h[i:i+4])
	}
	// Every output slot is leased. Cancellation must interrupt backpressure.
	s, fourth, err := p.Snapshot(nil, 1, 8, 8, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer fourth.Release()
	done := make(chan struct{})
	close(done)
	_, extra, err := p.Snapshot(done, 1, 8, 8, 0, 0, CursorOverlay{})
	if err == nil || extra != nil {
		t.Fatal("cancel did not stop saturated pool")
	}
	importer, err := NewSharedSurfaceImporter()
	rfxCheck(t, err)
	defer importer.Close()
	p.Close()
	release, err := importer.Pin(s)
	rfxCheck(t, err)
	release()
}

func TestRemoteFXGPUCopyAndClippedTile(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(1, 8, 8))
	rfxCheck(t, p.Surface(2, 4, 4))
	rfxCheck(t, p.Fill(1, 0, 0, 8, 8, 0x00102030))
	rfxCheck(t, p.Fill(2, 0, 0, 4, 4, 0x00abcdef))
	rfxCheck(t, p.Copy(2, 1, 0, 0, 4, 4, 3, 2))
	rfxCheck(t, p.Copy(1, 1, 3, 2, 4, 4, 4, 3))
	planes := make([]int16, 3*4096)
	rfxCheck(t, p.uploadPlanes(1, planes, 0, 0, 0, 0, 2, 2))
	_, lease, err := p.Snapshot(nil, 1, 8, 8, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer lease.Release()
	a, err := p.readback(0, 8, 8)
	rfxCheck(t, err)
	for _, v := range []struct {
		x, y int
		want []byte
	}{{0, 0, []byte{128, 128, 128, 255}}, {2, 0, []byte{48, 32, 16, 255}}, {3, 2, []byte{239, 205, 171, 255}}, {7, 6, []byte{239, 205, 171, 255}}} {
		i := (v.y*8 + v.x) * 4
		if !bytes.Equal(a[i:i+4], v.want) {
			t.Fatalf("%d,%d=%v want %v", v.x, v.y, a[i:i+4], v.want)
		}
	}
}

func TestRemoteFXGPUWaitingSnapshotClose(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(1, 2, 2))
	for range 4 {
		_, lease, err := p.Snapshot(nil, 1, 2, 2, 0, 0, CursorOverlay{})
		rfxCheck(t, err)
		defer lease.Release()
	}
	result := make(chan error, 1)
	go func() { _, _, err := p.Snapshot(nil, 1, 2, 2, 0, 0, CursorOverlay{}); result <- err }()
	p.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("closed snapshot succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("close left snapshot blocked")
	}
}

func TestRemoteFXGPUSampledCopyTargetsAndCache(t *testing.T) {
	p := rfxTestComposer(t)
	const width, height = 16, 12
	rfxCheck(t, p.Surface(1, width, height))
	original := make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			copy(original[(y*width+x)*4:], []byte{byte(x*13 + y), byte(y*17 + x), byte(x*7 + y*3), byte(x*11 + y*5)})
		}
	}
	rfxCheck(t, p.Pixels(1, 0, 0, width, height, original))
	_, oldLease, err := p.Snapshot(nil, 1, width, height, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer oldLease.Release()
	want := bytes.Clone(original)
	copyFrom := func(source []byte, stride, x, y, w, h int, points []CopyPoint) {
		// Independent CPU snapshot: every destination reads pre-command pixels.
		tile := make([]byte, w*h*4)
		for row := 0; row < h; row++ {
			copy(tile[row*w*4:], source[((y+row)*stride+x)*4:((y+row)*stride+x+w)*4])
		}
		for _, point := range points {
			for row := 0; row < h; row++ {
				copy(want[((int(point.Y)+row)*width+int(point.X))*4:], tile[row*w*4:(row+1)*w*4])
			}
		}
	}
	move := func(x, y, w, h int, points []CopyPoint) {
		copyFrom(want, width, x, y, w, h, points)
		rfxCheck(t, p.CopyRegions(1, 1, x, y, w, h, points))
	}
	move(0, 0, 6, 4, []CopyPoint{{1, 1}, {3, 3}})
	rfxCheck(t, p.Fill(1, 11, 1, 2, 3, 0x00554433))
	for y := 1; y < 4; y++ {
		for x := 11; x < 13; x++ {
			copy(want[(y*width+x)*4:], []byte{0x33, 0x44, 0x55, 255})
		}
	}
	patch := bytes.Repeat([]byte{9, 71, 133, 67}, 4)
	rfxCheck(t, p.Pixels(1, 0, 8, 2, 2, patch))
	for row := 0; row < 2; row++ {
		copy(want[((8+row)*width)*4:], patch[row*8:(row+1)*8])
	}
	move(9, 0, 6, 4, []CopyPoint{{8, 6}})
	move(0, 0, 3, 3, []CopyPoint{{8, 8}})
	rfxCheck(t, p.Surface(2, 4, 3))
	rfxCheck(t, p.Store(1, 2, 2, 3, 4, 3))
	cache := make([]byte, 4*3*4)
	for row := 0; row < 3; row++ {
		copy(cache[row*16:], want[((3+row)*width+2)*4:((3+row)*width+6)*4])
	}
	rfxCheck(t, p.Fill(1, 2, 3, 4, 3, 0x00010203))
	for y := 3; y < 6; y++ {
		for x := 2; x < 6; x++ {
			copy(want[(y*width+x)*4:], []byte{3, 2, 1, 255})
		}
	}
	rfxCheck(t, p.Copy(2, 1, 0, 0, 4, 3, 12, 8))
	copyFrom(cache, 4, 0, 0, 4, 3, []CopyPoint{{12, 8}})
	move(12, 8, 4, 3, []CopyPoint{{0, 0}})
	rfxCheck(t, p.uploadPlanes(1, make([]int16, 3*4096), 0, 0, 14, 0, 16, 2))
	for y := 0; y < 2; y++ {
		for x := 14; x < 16; x++ {
			copy(want[(y*width+x)*4:], []byte{128, 128, 128, 255})
		}
	}
	move(14, 0, 2, 2, []CopyPoint{{5, 9}})
	_, currentLease, err := p.Snapshot(nil, 1, width, height, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer currentLease.Release()
	actual, err := p.readback(1, width, height)
	rfxCheck(t, err)
	if !bytes.Equal(actual, want) {
		for i := range actual {
			if actual[i] != want[i] {
				t.Fatalf("sampled copy pixel=%d channel=%d got=%d want=%d", i/4, i%4, actual[i], want[i])
			}
		}
	}
	old, err := p.readback(0, width, height)
	rfxCheck(t, err)
	if !bytes.Equal(old, original) {
		t.Fatal("sampled copy mutated an encoder-leased frame")
	}
}

func TestRemoteFXGPUSampledCopyAfter32BitTile(t *testing.T) {
	p := rfxTestComposer(t)
	rfxCheck(t, p.Surface(1, 64, 64))
	rfxCheck(t, p.Fill(1, 0, 0, 64, 64, 0x00123456))
	rfxCheck(t, p.Copy(1, 1, 0, 0, 1, 1, 1, 1))
	rng := rand.New(rand.NewSource(823))
	planes := make([]int32, 3*4096)
	for i := range planes {
		planes[i] = int32(rng.Intn(16000) - 8000)
	}
	rfxCheck(t, p.uploadPlanes32(1, planes))
	_, before, err := p.Snapshot(nil, 1, 64, 64, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer before.Release()
	want, err := p.readback(0, 64, 64)
	rfxCheck(t, err)
	for row := 0; row < 12; row++ {
		copy(want[((31+row)*64+31)*4:], want[(row*64)*4:(row*64+12)*4])
	}
	rfxCheck(t, p.Copy(1, 1, 0, 0, 12, 12, 31, 31))
	_, after, err := p.Snapshot(nil, 1, 64, 64, 0, 0, CursorOverlay{})
	rfxCheck(t, err)
	defer after.Release()
	actual, err := p.readback(1, 64, 64)
	rfxCheck(t, err)
	if !bytes.Equal(actual, want) {
		t.Fatal("sampled copy lost intervening 32-bit tile changes")
	}
}
