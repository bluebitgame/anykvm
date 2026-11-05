//go:build cgo && (darwin || linux || windows)

package rdp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"
)

func TestCPUProgressiveTileBatchesMatchSerial(t *testing.T) {
	for _, mode := range []string{"native", "native-sse2", "native-ssse3", "native-sse41", "native-sse42", "native-avx2", "native-avx512"} {
		t.Run(mode, func(t *testing.T) {
			check, err := newSerialNativeProgressive(mode, 6)
			if errors.Is(err, errProgressiveSIMDUnavailable) {
				t.Skip(err)
			}
			if err != nil {
				t.Fatal(err)
			}
			check.close()
			for _, compact := range []bool{false, true} {
				label := "frame"
				if compact {
					label = "compact"
				}
				t.Run(label, func(t *testing.T) { testCPUProgressiveTileBatch(t, mode, compact) })
			}
		})
	}
}

func testCPUProgressiveTileBatch(t *testing.T, mode string, compact bool) {
	const w, h = 769, 257
	total := ((w + 63) / 64) * ((h + 63) / 64)
	pixels := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			pixels[i] = byte(x*31 + y*17)
			pixels[i+1] = byte(x*19 + y*37)
			pixels[i+2] = byte(x*13 + y*41)
			pixels[i+3] = 255
		}
	}
	var ids []uint32
	for i := 0; i < total; i++ {
		if i == total-1 || i%10 != 3 && i%10 != 4 {
			ids = append(ids, uint32(i))
		}
	}
	input := pixels
	if compact {
		input = make([]byte, len(ids)*16384)
		for i, id := range ids {
			x0, y0 := int(id)%((w+63)/64)*64, int(id)/((w+63)/64)*64
			for y := 0; y < 64; y++ {
				for x := 0; x < 64; x++ {
					src := (min(y0+y, h-1)*w + min(x0+x, w-1)) * 4
					copy(input[i*16384+(y*64+x)*4:], pixels[src:src+4])
				}
			}
		}
	}
	first, err := newSerialNativeProgressive(mode, 6)
	if err != nil {
		t.Fatal(err)
	}
	parallel := newParallelProgressive(first.(*cProgressive), 6, 4, func() (progressiveTileCodec, error) {
		v, e := newSerialNativeProgressive(mode, 6)
		if e != nil {
			return nil, e
		}
		return v.(progressiveTileCodec), nil
	})
	defer parallel.close()
	reference, err := newSerialNativeProgressive(mode, 6)
	if err != nil {
		t.Fatal(err)
	}
	defer reference.close()
	codec := reference.(progressiveTileCodec)
	c := &cpuPreparedCompute{native: parallel, tiles: total, coefficients: make([]int16, total*progressiveTileCoefficients)}
	cache := make([]int16, len(c.coefficients))
	for _, bits := range []int{0, progressiveFirst50, progressiveUpgrade75, progressiveUpgrade100} {
		upgrade := bits == progressiveUpgrade75 || bits == progressiveUpgrade100
		data := input
		if upgrade {
			data = nil
		}
		results := make([]progressiveTileResult, len(ids))
		for i := range results {
			results[i].done = make(chan struct{})
		}
		if compact {
			err = c.encodeTileResults(data, ids, bits, upgrade, progressiveBGRA, results)
		} else {
			err = c.encodeFrameTileResults(data, w, h, ids, bits, upgrade, progressiveBGRA, results)
		}
		if err != nil {
			t.Fatal(err)
		}
		for i, id := range ids {
			select {
			case <-results[i].done:
			default:
				t.Fatal("tile waiter not released")
			}
			if results[i].err != nil {
				t.Fatal(results[i].err)
			}
			var source []byte
			cw, ch := w, h
			x, y := int(id)%((w+63)/64)*64, int(id)/((w+63)/64)*64
			rect := bitmapRect{x, y, min(64, w-x), min(64, h-y)}
			coeff := cache
			if !upgrade {
				source = input
			}
			if compact {
				cw, ch = 64, 64
				rect = bitmapRect{0, 0, 64, 64}
				coeff = cache[int(id)*progressiveTileCoefficients : (int(id)+1)*progressiveTileCoefficients]
				if !upgrade {
					source = input[i*16384 : (i+1)*16384]
				}
			}
			expected, e := codec.encodeTiles(source, cw, ch, []bitmapRect{rect}, progressiveBGRA, bits, upgrade, coeff)
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(expected, results[i].data) {
				t.Fatalf("tile %d pass %d full native block differs", id, bits)
			}
			a, e := cpuTileStreams(expected, bits, upgrade)
			if e != nil {
				t.Fatal(e)
			}
			b, e := cpuTileStreams(results[i].data, bits, upgrade)
			if e != nil {
				t.Fatal(e)
			}
			for component := range a {
				if !bytes.Equal(a[component], b[component]) {
					t.Fatalf("tile %d pass %d component %d differs", id, bits, component)
				}
			}
		}
		if bits != 0 && !reflect.DeepEqual(cache, c.coefficients) {
			t.Fatalf("pass %d coefficient cache differs", bits)
		}
	}
}

func TestCPUProgressiveTileBatchFailureReleasesEveryWaiter(t *testing.T) {
	valid := make([]byte, 22)
	binary.LittleEndian.PutUint16(valid, 0xccc5)
	binary.LittleEndian.PutUint32(valid[2:], 22)
	codecError := errors.New("tile encoding failed")
	for _, test := range []struct {
		name string
		data []byte
		err  error
	}{
		{"codec", nil, codecError},
		{"short", []byte{1, 2, 3}, nil},
		{"missing-tile", valid, nil},
		{"trailing", append(append(append([]byte(nil), valid...), valid...), 1), nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			results := make([]progressiveTileResult, 2)
			for i := range results {
				results[i].done = make(chan struct{})
			}
			publishProgressiveTileGroup(results, test.data, test.err)
			for i, result := range results {
				if result.err == nil {
					t.Fatalf("tile %d has no error", i)
				}
				select {
				case <-result.done:
				default:
					t.Fatalf("tile %d waiter blocked", i)
				}
			}
		})
	}
}
