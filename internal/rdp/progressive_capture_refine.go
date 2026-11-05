package rdp

import (
	"time"

	"anykvm/internal/gpuconv"
)

// A verified capture may use its remaining frame time for a time-budgeted UPGRADE
// packet. Queue occupancy alone cannot cancel this opportunity: continuously
// arriving identical captures would otherwise prevent any quality progress.
// Changed tiles and move destinations are excluded, and all FIRSTs precede it.
func (c *client) prepareCaptureRefinement(e *progressiveEncoder, changed []bitmapRect, copies []gpuconv.SurfaceMove, id uint32, started time.Time, buffered int) ([]bitmapRect, []byte, error) {
	if !e.hasRefinements() || c.captureRefinementBlocked(buffered) {
		return nil, nil, nil
	}
	limit := c.captureRefinementLimit(e, started)
	if limit == 0 {
		return nil, nil, nil
	}
	deadline := c.captureRefinementDeadline(started)
	rects := e.captureRefinementRects(changed, copies, limit)
	if len(rects) == 0 {
		return nil, nil, nil
	}
	packet, err := e.prepareUpgrade(rects, id)
	if err != nil {
		return nil, nil, err
	}
	if time.Now().After(deadline) || c.captureRefinementBlocked(buffered+graphicsProgressiveHeaderSize+len(packet)+12) {
		return nil, nil, nil
	}
	return rects, packet, nil
}

func (c *client) captureRefinementBlocked(buffered int) bool {
	select {
	case <-c.done:
		return true
	default:
	}
	if c.reset.Load() {
		return true
	}
	c.ackMu.Lock()
	defer c.ackMu.Unlock()
	if !c.suspendAck && (c.graphicsFlow.window(time.Now()) <= 1 || c.graphicsFlow.queueFull()) {
		return true
	}
	bytes := uint64(max(0, buffered))
	for _, pending := range c.pendingFrames {
		bytes += pending.bytes
	}
	reserve := max(uint64(256<<10), c.graphicsFlow.frameBytes)
	return bytes >= graphicsByteBudget || reserve >= graphicsByteBudget-bytes
}

// A duplicate capture has no FIRST to carry the packet. Send one bounded
// refinement frame, still reserving ACK capacity for the next changed capture.
func (c *client) sendCheckedCaptureRefinement(e *progressiveEncoder, started time.Time) (int, time.Duration, time.Duration, error) {
	if !e.hasRefinements() || c.refinementWindowFull() {
		return 0, 0, 0, nil
	}
	id := c.reserveGraphicsFrame(true)
	written := false
	defer func() {
		if !written {
			c.ackMu.Lock()
			delete(c.pendingFrames, id)
			c.ackMu.Unlock()
		}
	}()
	t := time.Now()
	batch := graphicsStartFrame(id, c.refinementClock.timestamp(t))
	rects, packet, err := c.prepareCaptureRefinement(e, nil, nil, id, started, len(batch))
	encoded := time.Since(t)
	if err != nil || len(rects) == 0 {
		return 0, encoded, 0, err
	}
	c.ackMu.Lock()
	blocked := c.graphicsWindowFullExcept(time.Now(), true, &id)
	c.ackMu.Unlock()
	if blocked {
		return 0, encoded, 0, nil
	}
	batch = appendGraphicsProgressive(batch, packet)
	batch = append(batch, gfxPDU(0xc, u32(id))...)
	t = time.Now()
	if stamp := c.refinementClock.timestamp(t); !stamp.IsZero() {
		le.PutUint32(batch[8:], graphicsTimestamp(stamp))
	}
	err = c.sendGraphicsFrame(batch, id, true)
	sent := time.Since(t)
	if err != nil {
		return 0, encoded, sent, err
	}
	written = true
	e.commitUpgrade(rects)
	return len(rects), encoded, sent, nil
}

func (e *progressiveEncoder) captureRefinementRects(changed []bitmapRect, copies []gpuconv.SurfaceMove, limit int) []bitmapRect {
	blocked := make([]bool, len(e.pending))
	exclude := func(x, y, w, h int) {
		for yy := y / 64; yy < (y+h+63)/64; yy++ {
			for xx := x / 64; xx < (x+w+63)/64; xx++ {
				i := yy*((e.w+63)/64) + xx
				if i >= 0 && i < len(blocked) {
					blocked[i] = true
				}
			}
		}
	}
	for _, r := range changed {
		exclude(r.x, r.y, r.w, r.h)
	}
	for _, m := range copies {
		exclude(m.DestinationX, m.DestinationY, m.Width, m.Height)
	}
	return e.pendingRectsExcept(limit, blocked)
}

func (c *client) captureRefinementDeadline(started time.Time) time.Time {
	c.ackMu.Lock()
	interval := c.graphicsFlow.interval
	c.ackMu.Unlock()
	if interval <= 0 {
		interval = time.Second / 30
	}
	return started.Add(interval - min(time.Millisecond, interval/8))
}
func (c *client) captureRefinementLimit(e *progressiveEncoder, started time.Time) int {
	remaining := time.Until(c.captureRefinementDeadline(started))
	if remaining <= 0 {
		return 0
	}
	if e.asyncGPU() != nil {
		return e.asyncRefinementLimit(remaining)
	}
	cost := e.upgradeTileCost
	if !e.upgradeCostAt.IsZero() && time.Since(e.upgradeCostAt) >= 250*time.Millisecond {
		cost = min(cost, 2*time.Millisecond)
	}
	if cost > remaining {
		return 0
	}
	if cost > 0 {
		return max(1, min(16384, int(remaining/cost)))
	}
	return min(16384, int(remaining/(250*time.Microsecond)))
}

// Completion observations are drained only by the encoder owner. Never use
// asynchronous submit duration as a proxy for GPU/refinement cost.
func (e *progressiveEncoder) asyncRefinementLimit(budget time.Duration) int {
	g := e.asyncGPU()
	if g != nil {
		for draining := true; draining; {
			select {
			case cost := <-g.upgradeCosts:
				if cost > e.upgradeTileCost {
					e.upgradeTileCost = cost
				} else {
					e.upgradeTileCost += (cost - e.upgradeTileCost) / 4
				}
				e.upgradeCostAt = time.Now()
			default:
				draining = false
			}
		}
	}
	cost := e.upgradeTileCost
	if cost <= 0 {
		cost = 250 * time.Microsecond
	}
	if time.Since(e.upgradeCostAt) >= 250*time.Millisecond {
		cost = min(cost, 2*time.Millisecond)
	}
	if cost > budget || budget <= 0 {
		return 0
	}
	return min(16384, int(budget/cost))
}

func (e *progressiveEncoder) asyncRefinementRetryDelay() time.Duration {
	if g := e.asyncGPU(); g != nil && g.frameActive {
		return time.Millisecond
	}
	if e.upgradeTileCost <= 2*time.Millisecond {
		return 0
	}
	return max(0, time.Until(e.upgradeCostAt.Add(250*time.Millisecond)))
}

// Native planners require a prediction before dispatch. Reserve the observed
// picture cost for captures; idle jobs can use the whole frame interval.
func (c *client) plannedRefinementBudget(e *progressiveEncoder, w, h int, idle bool) int {
	if c.captureRefinementBlocked(0) {
		return 0
	}
	g := e.asyncGPU()
	started := time.Now()
	if !idle && !g.frameStarted.IsZero() {
		started = g.frameStarted
	}
	remaining := time.Until(c.captureRefinementDeadline(started))
	if !idle {
		remaining -= g.pictureCost
	}
	return min(((w+63)/64)*((h+63)/64), e.asyncRefinementLimit(remaining))
}

// Called by the encoder owner after ordered completion. Transport writes are
// excluded; native queue/completion latency remains part of the admission cost.
func (e *progressiveEncoder) observePlannedCost(p progressivePlannedFrame, elapsed time.Duration) {
	g := e.asyncGPU()
	if g == nil {
		return
	}
	if p.picture() {
		g.pictureCost = max(0, elapsed)
	} else {
		g.pictureCost = 0
	}
	if p.upgrades > 0 && !p.picture() && elapsed > 0 {
		cost := elapsed / time.Duration(p.upgrades)
		if cost > e.upgradeTileCost {
			e.upgradeTileCost = cost
		} else {
			e.upgradeTileCost += (cost - e.upgradeTileCost) / 4
		}
		e.upgradeCostAt = time.Now()
	}
}
