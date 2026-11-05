package rdp

import (
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"
)

// Native frame codecs can encode several original-frame rectangles in one
// call. Compact readback tiles keep their existing per-tile dispatch path.
type progressiveFrameTileBatchCodec interface {
	progressiveFrameTileCodec
	frameTileBatchSize() int
}

type progressiveFrameTileGroup struct {
	work    progressiveTileWork
	results []progressiveTileResult
}

type progressiveFrameTileBatch struct {
	groups []progressiveFrameTileGroup
	next   atomic.Uint32
}

func (c *cpuPreparedCompute) dispatchFrameTileResults(results []progressiveTileResult, factory func(int) progressiveTileWork) error {
	p, ok := c.native.(*parallelProgressive)
	if !ok || len(results) == 0 {
		return c.dispatchTileResults(results, factory)
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("Progressive encoder closed")
	}
	codec, ok := p.codecs[0].(progressiveFrameTileBatchCodec)
	size := 0
	if ok {
		size = min(progressiveBatchTiles, codec.frameTileBatchSize())
	}
	if size < 2 || len(results) < p.limit*size || factory(0).format != progressiveBGRA {
		p.mu.Unlock()
		return c.dispatchTileResults(results, factory)
	}
	defer p.mu.Unlock()
	batch := &progressiveFrameTileBatch{groups: make([]progressiveFrameTileGroup, 0, (len(results)+size-1)/size)}
	for i := 0; i < len(results); i += size {
		end := min(i+size, len(results))
		work := factory(i)
		rects := make([]bitmapRect, 0, end-i)
		for j := i; j < end; j++ {
			rects = append(rects, factory(j).rects...)
		}
		work.rects = rects
		batch.groups = append(batch.groups, progressiveFrameTileGroup{work: work, results: results[i:end]})
	}
	workers := min(p.limit, len(batch.groups))
	if err := p.startWorkers(workers); err != nil {
		return err
	}
	var completed sync.WaitGroup
	completed.Add(workers)
	for range workers {
		p.jobs <- progressiveTileWork{tileBatch: batch, completed: &completed}
	}
	completed.Wait()
	return nil
}

// Workers claim bounded native calls directly. This avoids a producer wakeup
// for every tile while retaining streaming and the existing frame FIFO.
func (b *progressiveFrameTileBatch) encode(codec progressiveTileCodec) {
	for {
		index := int(b.next.Add(1)) - 1
		if index >= len(b.groups) {
			return
		}
		group := b.groups[index]
		w := group.work
		data, err := codec.encodeTiles(w.pixels, w.w, w.h, w.rects, w.format, w.bits, w.upgrade, w.cache)
		publishProgressiveTileGroup(group.results, data, err)
	}
}

func publishProgressiveTileGroup(results []progressiveTileResult, data []byte, err error) {
	offset := 0
	if err == nil {
		for i := range results {
			if len(data)-offset < 6 {
				err = fmt.Errorf("truncated Progressive tile batch")
				break
			}
			n := int(binary.LittleEndian.Uint32(data[offset+2:]))
			if n < 6 || n > len(data)-offset {
				err = fmt.Errorf("invalid Progressive tile batch size")
				break
			}
			results[i].data = data[offset : offset+n : offset+n]
			offset += n
		}
		if err == nil && offset != len(data) {
			err = fmt.Errorf("trailing Progressive tile batch data")
		}
	}
	for i := range results {
		result := &results[i]
		result.err = err
		if result.done != nil {
			close(result.done)
		}
	}
}
