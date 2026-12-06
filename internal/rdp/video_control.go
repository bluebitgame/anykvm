package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/logging"
	"anykvm/internal/rdpext"
	"errors"
)

func (c *client) applyVideoEncoding(policy capture.VideoEncodingPolicy) (capture.VideoEncodingPolicy, uint32, bool) {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	select {
	case <-c.done:
		return capture.VideoEncodingPolicy{}, rdpext.Unsupported, false
	default:
	}
	c.s.mu.Lock()
	active := c.s.active == c
	c.s.mu.Unlock()
	if !active || !c.sessionStarted {
		return capture.VideoEncodingPolicy{}, rdpext.Unsupported, false
	}
	if c.s.cfg.OnVideoEncoding == nil {
		return capture.VideoEncodingPolicy{}, rdpext.Unsupported, true
	}
	c.codecMu.RLock()
	video := c.codec.video()
	c.codecMu.RUnlock()
	if !video {
		return capture.VideoEncodingPolicy{}, rdpext.Unsupported, true
	}
	if cap := c.s.runtimeConfig().Bitrate; cap > 0 {
		policy.Bitrate = min(policy.Bitrate, cap)
	}
	effective, err := c.s.cfg.OnVideoEncoding(policy)
	if err == nil {
		err = effective.Validate()
	}
	if err == nil && (effective.FPS > policy.FPS || effective.Bitrate > policy.Bitrate) {
		err = errors.New("video encoder exceeded requested policy")
	}
	if err != nil {
		status := uint32(rdpext.Failed)
		if errors.Is(err, capture.ErrVideoEncodingUnsupported) {
			status = rdpext.Unsupported
		}
		logging.Infof("rdp: video encoding control unavailable: %v", err)
		return capture.VideoEncodingPolicy{}, status, true
	}
	c.videoEncoding.Store(&effective)
	return effective, rdpext.Applied, true
}
func (c *client) releaseVideoEncoding() {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	if c.videoEncoding.Swap(nil) == nil {
		return
	}
	select {
	case <-c.done:
		return
	default:
	}
	c.s.mu.Lock()
	active := c.s.active == c
	c.s.mu.Unlock()
	if active && c.sessionStarted && c.s.cfg.OnVideoEncoding != nil {
		if _, err := c.s.cfg.OnVideoEncoding(capture.VideoEncodingPolicy{}); err != nil {
			logging.Infof("rdp: video encoding reset: %v", err)
		}
	}
}
func (c *client) videoBitrate() int {
	if policy := c.videoEncoding.Load(); policy != nil {
		return policy.Bitrate
	}
	return c.s.runtimeConfig().Bitrate
}
