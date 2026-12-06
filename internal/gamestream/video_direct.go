package gamestream

import (
	"errors"
	"time"

	"anykvm/internal/av1"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/h26x"
	"anykvm/internal/logging"
	"anykvm/internal/videoclock"
)

// streamEncodedVideo forwards capture access units without decoding or re-encoding.
func (x *streamSession) streamEncodedVideo(first bridge.Frame, v *videoPacketizer, epoch time.Time) (bridge.Frame, error) {
	return x.streamEncodedVideoWithSchedule(first, v, epoch, wallVideoFrameSchedule{})
}

func (x *streamSession) streamEncodedVideoWithSchedule(first bridge.Frame, v *videoPacketizer, epoch time.Time, schedule videoFrameSchedule) (bridge.Frame, error) {
	x.logVideoEncoder(x.options.Codec, "passthrough")
	if first.Width != x.options.Width || first.Height != x.options.Height {
		logging.Infof("gamestream: source is %dx%d, client requested %dx%d; preserving encoded source (match client resolution if decoding fails)", first.Width, first.Height, x.options.Width, x.options.Height)
	}
	var chroma chromaGuard
	current := first
	framePacer := sourceFramePacer{fps: x.options.FPS}
	var countedCurrent, idr bool
	waitingIDR := true
	wantIDR := false
	nativePending := false
	recoveryRestarts := 0
	lastRestart := time.Now()
	var refreshRequested time.Time
	requestRefresh := func() error {
		if refreshRequested.IsZero() {
			refreshRequested = time.Now()
		}
		waitingIDR = true
		if request := x.server.cfg.OnVideoKeyframe; request != nil {
			handled, err := request()
			if err != nil {
				return err
			}
			if handled {
				logging.Infof("gamestream: requested native encoder IDR")
				wantIDR, nativePending = false, true
				return nil
			}
		}
		if allowed := x.server.cfg.OnVideoRestartAllowed; allowed != nil && !allowed() {
			wantIDR, nativePending = false, false
			logging.Infof("gamestream: waiting for source IDR without reopening sender-driven capture")
			return nil
		}
		wantIDR = true
		return nil
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if current.Width > 0 && current.Height > 0 && current.Format != x.options.videoFormat() {
			switch current.Format {
			case capture.FormatRaw, capture.FormatSurface, capture.FormatJPEG:
				// Keep the same packetizer/timestamp clock. The local encoder
				// starts with an IDR before replacing upstream references.
				return current, nil
			default:
				return current, errors.New("capture format differs from negotiated video codec")
			}
		}
		if current.Data != nil {
			if err := chroma.check(x.options, current.Data); err != nil {
				return current, err
			}
			if !countedCurrent {
				idr = isRecoveryFrameInfo(current.Data, current.Format, current.Buffer.Video())
				countedCurrent = true
			}
			if current.Format != x.options.videoFormat() {
				return current, errors.New("capture format differs from negotiated video codec")
			}
			x.input.geometryMu.Lock()
			x.input.sourceW, x.input.sourceH = current.SourceWidth, current.SourceHeight
			if x.input.sourceW <= 0 || x.input.sourceH <= 0 {
				x.input.sourceW, x.input.sourceH = current.Width, current.Height
			}
			x.input.outputW, x.input.outputH = current.Width, current.Height
			x.input.nativeEncoded = true
			x.input.geometryMu.Unlock()
			x.mu.Lock()
			peer := x.videoPeer
			x.mu.Unlock()
			if peer == nil {
				if allowed := x.server.cfg.OnVideoRestartAllowed; allowed != nil && !allowed() {
					// The phone can already be mirroring when PLAY opens capture.
					// Retain its first IDR until the client's UDP endpoint is known;
					// dropping it would require source recovery we cannot request.
					select {
					case <-x.ctx.Done():
						return current, nil
					case <-tick.C:
					case <-x.keyframe:
						if err := requestRefresh(); err != nil {
							return current, err
						}
					}
					continue
				}
				waitingIDR = true
			} else if !waitingIDR || idr {
				if idr {
					// Startup requests may have queued while waiting for the phone.
					// This IDR satisfies them; do not ask for another immediately
					// after sending the very first native recovery frame.
					select {
					case <-x.keyframe:
					default:
					}
				}
				// TCP input accumulated before PLAY must not flood Moonlight's
				// bounded decoder queue. UDP burst pacing only spaces packets inside
				// a picture; source pacing spaces whole pictures without dropping
				// H.264 references or changing their RTP capture timestamps.
				pacingNow := schedule.Now()
				due := pacingNow
				uncontrolled := x.server.cfg.SourceRateUncontrolled != nil && x.server.cfg.SourceRateUncontrolled()
				if uncontrolled != v.pacer.uncontrolled {
					v.pacer.uncontrolled = uncontrolled
					v.pacer.next = time.Time{}
					framePacer = sourceFramePacer{fps: x.options.FPS}
					logging.Infof("gamestream: passthrough source_rate_uncontrolled=%t client_fps=%d client_bitrate_kbps=%d explicit_pacing_mbps=%d", uncontrolled, x.options.FPS, x.options.Bitrate, v.pacer.mbps)
				}
				// An uncontrolled peer never accepted the client's frame-rate
				// preference. Keep its reference pictures and capture timestamps.
				if !uncontrolled {
					due = framePacer.reserveFrame(current, pacingNow)
				}
				if err := schedule.Wait(x.ctx, due); err != nil {
					return current, err
				}
				sendStart := schedule.Now()
				timestamp, err := v.playback.timestamp(current.PresentationPTS, current.CapturedAt, epoch, sendStart, x.options.FPS, false)
				if err != nil {
					return current, err
				}
				err = v.sendBlocks(x.ctx, x.server.videoSocket, peer, current.Data, idr, timestamp, x.options.PacketSize, x.options.MinFEC)
				if err != nil {
					return current, err
				}
				current.Timing.Sent("gamestream", sendStart)
				waitingIDR = false
				if idr {
					refreshRequested = time.Time{}
					// A naturally occurring IDR satisfies a pending refresh. Avoid
					// closing/reopening capture after recovery already happened.
					wantIDR = false
					nativePending, recoveryRestarts = false, 0
				}
			}
			current.Release()
		}
		select {
		case <-x.ctx.Done():
			return current, nil
		case current = <-x.frames:
			countedCurrent = false
		case <-x.keyframe:
			if err := requestRefresh(); err != nil {
				return current, err
			}
		case <-tick.C:
			now := time.Now()
			x.mu.Lock()
			peerReady := x.videoPeer != nil
			x.mu.Unlock()
			if !waitingIDR || !peerReady {
				continue
			}
			if allowed := x.server.cfg.OnVideoRestartAllowed; allowed != nil && !allowed() {
				// A passive source cannot be restarted to force an IDR. Keep
				// the connection alive while waiting for a natural recovery frame,
				// including when an earlier native request receives no response.
				if refreshRequested.IsZero() {
					if err := requestRefresh(); err != nil {
						return current, err
					}
				}
				continue
			}
			// The initial recovery frame may arrive before the client's UDP
			// endpoint. Request a fresh one once it is possible to send it.
			if refreshRequested.IsZero() {
				if err := requestRefresh(); err != nil {
					return current, err
				}
			}
			// A successful request callback means feedback was sent, not that
			// the remote encoder honored it. Bound the wait before reopening.
			if nativePending && now.Sub(refreshRequested) >= 2*time.Second {
				logging.Infof("gamestream: native IDR request timed out after %.1fms; capture recovery required", float64(now.Sub(refreshRequested))/float64(time.Millisecond))
				wantIDR, nativePending = true, false
			}
			if !wantIDR || time.Since(lastRestart) < time.Second {
				continue
			}
			if x.server.cfg.OnVideoRestart == nil {
				return current, errors.New("direct video capture cannot restart for IDR")
			}
			if recoveryRestarts >= 2 {
				return current, errors.New("direct capture produced no recovery frame after two restarts")
			}
			// The capture stop channel unblocks any producer waiting to enqueue a
			// P-frame while we synchronously close and reopen capture.
			logging.Infof("gamestream: restarting capture for pending client IDR request")
			if err := x.server.cfg.OnVideoRestart(); err != nil {
				return current, err
			}
			waitingIDR, wantIDR = true, false
			lastRestart = time.Now()
			refreshRequested = lastRestart
			nativePending = true
			recoveryRestarts++
		}
	}
}

// Keep encoding and sender scheduling jitter out of the client's playback clock.
// RTP timestamps wrap at 32 bits, including captures before epoch.
func captureRTPTimestamp(capturedAt, epoch, fallback time.Time) uint32 {
	return videoclock.CaptureRTP(capturedAt, epoch, fallback)
}

func isRecoveryFrame(data []byte, format capture.VideoFormat) bool {
	if format == capture.FormatAV1 {
		info, err := av1.Inspect(data)
		return err == nil && info.Recovery
	}
	if format != capture.FormatHEVC {
		return hasNAL(data, 5)
	}
	// GameStream accepts HEVC IRAP pictures (BLA, IDR and CRA). Require their
	// parameter sets as well so recovery never starts with an undecodable frame.
	var vps, sps, pps, irap bool
	for i := 0; i+4 < len(data); i++ {
		if data[i] != 0 || data[i+1] != 0 || data[i+2] != 1 {
			continue
		}
		t := (data[i+3] >> 1) & 63
		switch t {
		case 32:
			vps = true
		case 33:
			sps = true
		case 34:
			pps = true
		}
		if t >= 16 && t <= 21 {
			irap = true
		}
	}
	return vps && sps && pps && irap
}

func isRecoveryFrameInfo(data []byte, format capture.VideoFormat, info *h26x.AccessUnit) bool {
	codec := h26x.H264
	if format == capture.FormatHEVC {
		codec = h26x.HEVC
	}
	if (format == capture.FormatH264 || format == capture.FormatHEVC) && info.Matches(data, codec) {
		return info.Recovery()
	}
	return isRecoveryFrame(data, format)
}
