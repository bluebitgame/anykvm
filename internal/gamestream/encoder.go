package gamestream

import (
	"crypto/aes"
	"errors"
	"fmt"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/framerate"
	"anykvm/internal/gamestream/native"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/netstats"
	"anykvm/internal/threadqos"
	"anykvm/internal/videoenc"
	"anykvm/internal/videopipe"
)

func (x *streamSession) videoLoop() {
	x.videoLoopUsing(videoenc.New)
}

func (x *streamSession) videoLoopUsing(newEncoder func(videoenc.Options) (videoenc.Encoder, error)) {
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()

	var first bridge.Frame
	defer func() { first.Release() }()
	// A direct sender-driven stream cannot necessarily fulfill a decoder's IDR
	// request after a placeholder transition. A local output encoder can, even
	// when restarting the capture source itself is forbidden.
	placeholderAllowed := x.server.cfg.OnVideoRestartAllowed == nil || x.server.cfg.OnVideoRestartAllowed()
	if policy := x.server.cfg.OnVideoPlaceholderAllowed; policy != nil && !placeholderAllowed {
		placeholderAllowed = policy()
	}
	var fallback <-chan time.Time
	if placeholderAllowed {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		fallback = timer.C
	}
	waitingForSource := false
	select {
	case <-x.ctx.Done():
		return
	case first = <-x.frames:
	case <-fallback:
		waitingForSource = true
		logging.Infof("gamestream: sending waiting video until capture supplies its first picture")
		first = bridge.Frame{Format: capture.FormatRaw, Width: x.options.Width, Height: x.options.Height, Data: make([]byte, x.options.Width*x.options.Height*4)}
	}
	v := &videoPacketizer{}
	v.pacer.mbps = x.server.cfg.VideoPacingMbps
	v.pacer.bitrateKbps = x.options.Bitrate
	logging.Infof("gamestream: UDP burst pacing %.3f Mbps", float64(v.pacer.bytesPerSecond()*8)/1000000)
	if x.options.Encryption&2 != 0 {
		v.gcm = x.gcm
	}
	epoch := time.Now()
	if first.PresentationPTS == 0 && !first.CapturedAt.IsZero() && (first.PreserveSource || first.Format == capture.FormatH264 || first.Format == capture.FormatHEVC || first.Format == capture.FormatAV1) {
		// Native input can predate PLAY by seconds. Starting its clock at PLAY
		// would wrap the first RTP timestamp to almost 2^32 and then jump back
		// to zero. Keep a small nonzero origin (zero asks Moonlight to synthesize
		// a PTS) and preserve subsequent capture intervals.
		epoch = first.CapturedAt.Add(-time.Millisecond)
	}
	for x.ctx.Err() == nil {
		var next bridge.Frame
		var err error
		if first.Format == capture.FormatH264 || first.Format == capture.FormatHEVC || first.Format == capture.FormatAV1 {
			next, err = x.streamEncodedVideo(first, v, epoch)
		} else {
			next, err = x.encodeVideoUsing(first, v, epoch, newEncoder)
		}
		first = next
		if waitingForSource && err == nil && x.ctx.Err() == nil && next.Width > 0 {
			// The source picture may already be old when it replaces waiting
			// video. Anchor it to the current output clock once, avoiding a
			// backward RTP jump while preserving all later source intervals.
			if next.PresentationPTS == 0 && next.PreserveSource && !next.CapturedAt.IsZero() {
				epoch = next.CapturedAt.Add(-time.Since(epoch))
			}
			waitingForSource = false
			logging.Infof("gamestream: capture ready; replacing waiting video")
		}
		if err != nil && x.ctx.Err() == nil {
			logging.Infof("gamestream: video encoder: %v", err)
			x.stop("video encoder failed")
			return
		}
	}
}

func (x *streamSession) encodeVideo(first bridge.Frame, v *videoPacketizer, epoch time.Time) (bridge.Frame, error) {
	return x.encodeVideoUsing(first, v, epoch, videoenc.New)
}
func (x *streamSession) encodeVideoUsing(first bridge.Frame, v *videoPacketizer, epoch time.Time, newEncoder func(videoenc.Options) (videoenc.Encoder, error)) (next bridge.Frame, result error) {
	o := videoenc.Options{Width: x.options.Width, Height: x.options.Height, FPS: x.options.FPS, Bitrate: x.options.Bitrate, Codec: x.options.Codec}
	o.H264444 = x.options.Chroma444 && o.Codec == "h264"
	o.HEVC444 = x.options.Chroma444 && o.Codec == "hevc"
	if x.server != nil {
		o.DisableLowLatencyRateControl = x.server.cfg.DisableLowLatencyRateControl
		o.H264Profile = x.server.cfg.H264Profile
	}
	divisor := 1
	if first.PreserveSource {
		o.Width, o.Height = first.Width, first.Height
		sourceRate := first.CaptureRate
		if !sourceRate.Valid() {
			sourceRate = framerate.New(first.CaptureFPS, 1)
		}
		if sourceRate.Valid() {
			o.Rate, divisor = sourceRate.Decimate(x.options.FPS)
			o.FPS = o.Rate.Round()
		}
		// Unknown variable cadence keeps the negotiated rate-control hint;
		// delivery still follows input frames rather than duplicating them.
	}
	if first.Format == capture.FormatSurface {
		if first.Buffer == nil {
			return first, fmt.Errorf("GPU frame has no lease")
		}
		if err := first.Surface.Validate(); err != nil {
			return first, err
		}
		o.WindowsAdapter = videoenc.SurfaceAdapter(first.Surface)
		o.Width, o.Height = (o.Width+1)&^1, (o.Height+1)&^1
	}
	o.Rate = o.Rate.Or(o.FPS)
	encoder, err := newEncoder(o)
	if err != nil {
		return first, err
	}
	defer encoder.Close()
	var jpegDecoder jpegcodec.VideoDecoder
	defer jpegDecoder.Close()
	x.logVideoEncoder(o.Codec, encoder.Name())
	x.input.geometryMu.Lock()
	x.input.sourceW = first.Width
	x.input.sourceH = first.Height
	x.input.outputW = o.Width
	x.input.outputH = o.Height
	x.input.nativeEncoded = false
	x.input.geometryMu.Unlock()
	var tickC <-chan time.Time
	if !first.PreserveSource {
		tick := time.NewTicker(time.Second / time.Duration(o.FPS))
		defer tick.Stop()
		tickC = tick.C
	}
	initialPending := first.PreserveSource
	var sourceFrame uint64
	current := first
	framePacer := sourceFramePacer{fps: o.FPS}
	statsStart := time.Now()
	var frames, idrs int
	var maxEncode, maxPacing, maxSend, maxGap time.Duration
	var lastSent time.Time
	var sending videopipe.Flight[time.Time]
	var pendingIDR bool
	var pendingStart time.Time
	reap := func() error {
		if sending.Ready() == nil {
			return nil
		}
		now, err := sending.Wait()
		if err != nil {
			return err
		}
		frames++
		if pendingIDR {
			idrs++
		}
		maxSend = max(maxSend, now.Sub(pendingStart))
		if !lastSent.IsZero() {
			maxGap = max(maxGap, now.Sub(lastSent))
		}
		lastSent = now
		return nil
	}
	defer sending.Close()
	defer func() {
		if err := reap(); result == nil {
			result = err
		}
	}()
	var chroma chromaGuard
	force := true
	waitingIDR := true
	for {
		if initialPending {
			initialPending = false
		} else {
			select {
			case <-x.ctx.Done():
				return current, nil
			case <-sending.Ready():
				if err := reap(); err != nil {
					return current, err
				}
				continue
			case <-x.keyframe:
				force = true
				if !first.PreserveSource {
					continue
				}
				// A passive source may be quiet. Its last decoded picture is
				// sufficient to produce a fresh local IDR without a new input.
			case f := <-x.frames:
				if f.Width != first.Width || f.Height != first.Height || f.Format != first.Format || f.PreserveSource != first.PreserveSource || videoenc.SurfaceAdapter(f.Surface) != o.WindowsAdapter || (first.PreserveSource && (f.CaptureRate != first.CaptureRate || f.CaptureFPS != first.CaptureFPS)) {
					current.Release()
					return f, nil
				}
				current.Release()
				current = f
				if !first.PreserveSource {
					continue
				}
				sourceFrame++
				if sourceFrame%uint64(divisor) != 0 {
					continue
				}
			case <-tickC:
			}
		}
		pixels := current.Data
		pixelFormat, pixelW, pixelH := "bgra", current.Width, current.Height
		if current.Format == capture.FormatJPEG {
			decoded, err := jpegDecoder.Decode(current.Data, current.Width, current.Height, o.Width, o.Height)
			if err != nil {
				return current, err
			}
			pixels, pixelFormat, pixelW, pixelH = decoded.Data, decoded.Format, decoded.Width, decoded.Height
		}
		encodeStart := time.Now()
		var encoded *framebuf.Buffer
		var err error
		if current.Format == capture.FormatSurface {
			encoded, err = videoenc.EncodeSurfaceOwned(encoder, current.Surface, force)
		} else {
			encoded, err = videoenc.EncodePixelsOwned(encoder, o, pixels, pixelW, pixelH, pixelFormat, force)
		}
		maxEncode = max(maxEncode, time.Since(encodeStart))
		if err != nil {
			return current, err
		}
		if err := reap(); err != nil {
			encoded.Release()
			return current, err
		}
		force = false
		if encoded == nil {
			continue
		}
		au := encoded.Bytes()
		if err := chroma.check(x.options, au); err != nil {
			encoded.Release()
			return current, err
		}
		x.mu.Lock()
		peer := x.videoPeer
		x.mu.Unlock()
		if peer == nil {
			encoded.Release()
			waitingIDR = true
			force = true
			continue
		}
		idr := isRecoveryFrameInfo(au, x.options.videoFormat(), encoded.Video())
		if waitingIDR && !idr {
			encoded.Release()
			force = true
			continue
		}
		waitingIDR = false
		capturedAt := time.Time{}
		if first.PreserveSource {
			capturedAt = current.CapturedAt
			// Decoded input is coalesced to the newest raw picture while the
			// encoder is busy. Anchoring sends to the first source PTS would
			// replay startup latency on every coalesced picture: waiting then
			// consumes another newer picture with the same scheduling delay.
			// Live arrivals already supply source cadence; only cap catch-up
			// here. Retain actual capture PTS independently in the RTP header.
			pacingStart := time.Now()
			if err := waitVideoPacing(x.ctx, framePacer.reserve(time.Time{}, pacingStart)); err != nil {
				encoded.Release()
				return current, err
			}
			maxPacing = max(maxPacing, time.Since(pacingStart))
		}
		sendStart := time.Now()
		// The session clock detects retained-picture repeats, including the
		// first output after rebuilding an encoder around the same raw frame.
		timestamp, err := v.playback.timestamp(current.PresentationPTS, capturedAt, epoch, sendStart, o.FPS, true)
		if err != nil {
			encoded.Release()
			return current, err
		}
		pendingStart, pendingIDR = sendStart, idr
		sending.Start(func() (time.Time, error) {
			defer encoded.Release()
			err := v.sendBlocks(x.ctx, x.server.videoSocket, peer, au, idr, timestamp, x.options.PacketSize, x.options.MinFEC)
			return time.Now(), err
		})
		now := time.Now()
		if elapsed := now.Sub(statsStart); elapsed >= logging.StatsInterval {
			logging.Debugf("gamestream: video %.1f fps source=%dx%d output=%dx%d idrs=%d max_gap=%.1fms max_encode=%.1fms max_pacing=%.1fms max_packetize_send=%.1fms", float64(frames)/elapsed.Seconds(), current.Width, current.Height, o.Width, o.Height, idrs, float64(maxGap)/float64(time.Millisecond), float64(maxEncode)/float64(time.Millisecond), float64(maxPacing)/float64(time.Millisecond), float64(maxSend)/float64(time.Millisecond))
			statsStart, frames, idrs = now, 0, 0
			maxGap, maxEncode, maxPacing, maxSend = 0, 0, 0, 0
		}
	}
}

func hasNAL(data []byte, kind byte) bool {
	for i := 0; i+3 < len(data); i++ {
		if data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 && data[i+3]&31 == kind {
			return true
		}
	}
	return false
}

const opusBitrateKbps = 128

func (x *streamSession) audioEnabled() bool {
	if x.machineAudio != nil {
		return *x.machineAudio
	}
	_, _, audio := x.server.targetSnapshot()
	return x.machine >= 0 && x.machine < len(audio) && audio[x.machine]
}

func (x *streamSession) audioLoop() {
	endActivity := threadqos.RealtimeAudio()
	defer endActivity()
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()

	if err := x.nativeAudioLoop(func() (nativeOpusEncoder, error) {
		return newNativeOpusEncoder(x.options.AudioDuration)
	}); err != nil && x.ctx.Err() == nil {
		// Audio is optional: capture or codec failures must not stop video/input.
		logging.Infof("gamestream: audio disabled: %v", err)
	}
}

func (x *streamSession) nativeAudioLoop(newEncoder func() (nativeOpusEncoder, error)) error {
	return x.nativeAudioLoopWithClock(newEncoder, wallAudioClock{})
}

func (x *streamSession) nativeAudioLoopWithClock(newEncoder func() (nativeOpusEncoder, error), clock audioScheduleClock) error {
	if !x.audioEnabled() {
		return nil
	}
	var encoder nativeOpusEncoder
	var err error
	defer func() {
		if encoder != nil {
			encoder.Close()
		}
	}()
	var pacer audioPacer
	if x.server.audioSocket != nil {
		pacer, err = newAudioPacer(x.server.audioSocket, x.options.AudioDuration)
		if err != nil {
			return err
		}
		if pacer != nil {
			defer func() { pacer.Close() }()
			logging.Debugf("gamestream: native UDP audio pacing active lead_ms=350")
		}
	}
	packetizer := audioPacketizer{keyID: x.keyID, duration: x.options.AudioDuration}
	if x.options.Encryption&4 != 0 {
		packetizer.block, _ = aes.NewCipher(x.key)
	}
	duration := time.Duration(x.options.AudioDuration) * time.Millisecond
	tick := clock.NewTimer(duration)
	nextSend := clock.Now().Add(duration)
	probeDeadline := clock.Now().Add(5 * time.Second)
	probeChecked := false
	var timerDue time.Time
	var lastAttempt, retryAt time.Time
	resetTimer := true
	defer tick.Stop()
	packetBytes := 48 * x.options.AudioDuration * 4
	var buffered []byte
	var encoded [][]byte
	var direct bool
	var converter stereo44100Converter
	var previousRate int
	var previousEpoch uint64
	var previousBursty bool
	var playoutStart time.Time
	var sentAudio bool
	statsTick := time.NewTicker(time.Second)
	defer statsTick.Stop()
	var opusSent, fecSent, discardedBytes, emptyTicks int
	var udpDrops int
	var lastSend time.Time
	var maxGap, maxLate, maxEncode, maxPack, maxWrite time.Duration
	var maxReport, maxInput, maxPeerLock time.Duration
	var wireQueuedMS, wireLateMS float64
	for {
		// Retain the media deadline across scheduler delays. Recover missed time
		// with paced packets rather than permanently adding it to PCM latency.
		if resetTimer {
			delay := nextSend.Sub(clock.Now())
			if retryAt.After(nextSend) {
				delay = retryAt.Sub(clock.Now())
			}
			if !lastAttempt.IsZero() {
				delay = max(delay, lastAttempt.Add(time.Millisecond).Sub(clock.Now()))
			}
			delay = max(delay, time.Duration(0))
			timerDue = clock.Now().Add(delay)
			tick.Reset(delay)
			resetTimer = false
		}
		// An expired send deadline takes priority over a burst of queued PCM.
		input, reports := x.audio, statsTick.C
		if (len(buffered) >= packetBytes || len(encoded) > 0) && !clock.Now().Before(nextSend) {
			input, reports = nil, nil
		}
		select {
		case <-x.ctx.Done():
			return nil
		case <-reports:
			reportAt := time.Now()
			if pacer != nil {
				stats, err := pacer.Stats()
				if err != nil {
					return err
				}
				opusSent, fecSent = stats.opus, stats.fec
				udpDrops += stats.dropped
				maxGap = time.Duration(stats.maxGap * 1e6)
				wireQueuedMS = float64(stats.queued * x.options.AudioDuration)
				wireLateMS = stats.maxLate
				netstats.Add(stats.bytes)
			}
			if udpDrops != 0 {
				logging.Infof("gamestream: temporary audio UDP send failures dropped_datagrams=%d; audio worker remains active", udpDrops)
				udpDrops = 0
			}
			logging.Debugf("gamestream: audio interval opus_packets=%d fec_packets=%d max_opus_gap_ms=%.1f packet_ms=%d empty_ticks=%d input_queue_drop_ms=%.1f buffer_drop_ms=%.1f buffered_ms=%.1f max_schedule_late_ms=%.1f max_encode_ms=%.1f max_packetize_ms=%.1f max_udp_write_ms=%.1f max_report_ms=%.1f max_pcm_input_ms=%.1f max_peer_lock_ms=%.1f wire_buffered_ms=%.1f max_wire_late_ms=%.1f playout_buffered_ms=%.1f", opusSent, fecSent, float64(maxGap)/1e6, x.options.AudioDuration, emptyTicks, float64(x.audioInputDropNS.Swap(0))/1e6, float64(discardedBytes)/192, float64(len(buffered))/192, float64(maxLate)/1e6, float64(maxEncode)/1e6, float64(maxPack)/1e6, float64(maxWrite)/1e6, float64(maxReport)/1e6, float64(maxInput)/1e6, float64(maxPeerLock)/1e6, wireQueuedMS, wireLateMS, float64(len(buffered))/192+wireQueuedMS)
			opusSent, fecSent, discardedBytes, emptyTicks, maxGap = 0, 0, 0, 0, 0
			maxLate, maxEncode, maxPack, maxWrite = 0, 0, 0, 0
			maxReport, maxInput, maxPeerLock = time.Since(reportAt), 0, 0
		case f := <-input:
			inputAt := time.Now()
			if f.Discontinuity && previousRate == f.SampleRate && previousEpoch == f.Epoch {
				nextSend = clock.Now()
				resetTimer = true
				if pacer != nil {
					pacer.Rebase()
				}
				logging.Debugf("gamestream: source audio clock rebased with queued PCM preserved")
			}
			if !retryAt.IsZero() {
				retryAt = time.Time{}
				resetTimer = true
			}
			isDirect := len(f.Encoded) != 0
			if isDirect && !x.supportsOpus(f) {
				continue
			}
			if f.Epoch != previousEpoch || f.SampleRate != previousRate || f.Bursty != previousBursty || direct != isDirect {
				if encoder != nil {
					encoder.Close()
					encoder = nil
				}
				encoded = nil
				if previousRate != 0 {
					packetizer.pending = nil
					skipped := (-packetizer.sequence) & 3
					packetizer.sequence += skipped
					packetizer.timestamp += uint32(skipped) * uint32(x.options.AudioDuration)
				}
				direct = isDirect
				discardedBytes += len(buffered)
				if previousRate != 0 && pacer != nil {
					discardedBytes += pacer.Reset() * packetBytes
				}
				buffered = buffered[:0]
				converter = stereo44100Converter{}
				previousRate, previousEpoch, previousBursty = f.SampleRate, f.Epoch, f.Bursty
				playoutStart = time.Time{}
				if !direct && pacer == nil && (f.Bursty || f.SampleRate == 44100) {
					// Prime playout before draining a network audio burst.
					playoutStart = clock.Now().Add(350 * time.Millisecond)
				}
				nextSend = clock.Now()
				if playoutStart.After(nextSend) {
					nextSend = playoutStart
				}
				resetTimer = true
			}
			if direct {
				encoded = append(encoded, f.Encoded)
				limit := 100 / x.options.AudioDuration
				if len(encoded) > limit {
					encoded = encoded[len(encoded)-limit:]
				}
				maxInput = max(maxInput, time.Since(inputAt))
				continue
			}
			if f.SampleRate == 44100 {
				buffered = converter.appendPCM(buffered, f.PCM)
			} else {
				buffered = append(buffered, f.PCM...)
			}
			// Bound stalled playout while allowing several complete RDP wave bursts.
			limit := 48000 * 4 / 5
			if f.Bursty {
				limit = 4 * 48000 * 4
			} else if f.SampleRate == 44100 {
				limit = 2 * 48000 * 4
			}
			if len(buffered) > limit {
				discardedBytes += len(buffered) - limit
				buffered = append([]byte(nil), buffered[len(buffered)-limit:]...)
			}
			maxInput = max(maxInput, time.Since(inputAt))
		case <-tick.Chan():
			resetTimer = true
			now := clock.Now()
			lastAttempt = now
			if !probeChecked && !now.Before(probeDeadline) {
				probeChecked = true
				x.mu.Lock()
				missing := x.audioPeer == nil
				x.mu.Unlock()
				if missing && x.server.audioSocket != nil {
					logging.Infof("gamestream: audio UDP endpoint not ready after 5s (singleport=%t local=%s); no valid audio probe received; check client probe support and UDP forwarding", x.server.cfg.SinglePort, x.server.audioSocket.LocalAddr())
				}
			}
			maxLate = max(maxLate, now.Sub(timerDue))
			nextSend = nextSend.Add(duration)
			// Keep the configured encoder alive during gaps in capture.
			// Preserve partial PCM rather than generating synthetic silence.
			if len(buffered) < packetBytes && len(encoded) == 0 {
				emptyTicks++
				// Preserve the missing media deadline until its PCM arrives.
				if previousBursty {
					nextSend = nextSend.Add(-duration)
					retryAt = now.Add(duration)
				} else {
					nextSend = now.Add(duration)
					if pacer != nil {
						pacer.Rebase()
					}
				}
				continue
			}
			var packet []byte
			if direct {
				packet = encoded[0]
				encoded[0] = nil
				encoded = encoded[1:]
			} else {
				if encoder == nil {
					encoder, err = newEncoder()
					if err != nil {
						return err
					}
				}
				pcm := buffered[:packetBytes]
				buffered = buffered[packetBytes:]
				encodeAt := time.Now()
				packet, err = encoder.Encode(pcm)
				maxEncode = max(maxEncode, time.Since(encodeAt))
				if err != nil {
					return err
				}
			}
			if len(packet) == 0 {
				continue
			}
			packAt := time.Now()
			packets, err := packetizer.pack(packet)
			maxPack = max(maxPack, time.Since(packAt))
			if err != nil {
				return err
			}
			peerAt := time.Now()
			x.mu.Lock()
			peer := x.audioPeer
			x.mu.Unlock()
			maxPeerLock = max(maxPeerLock, time.Since(peerAt))
			if peer == nil {
				continue
			}
			mediaSubmitted := false
			for i, p := range packets {
				if pacer != nil {
					if err := pacer.Send(p, peer); err != nil {
						return err
					}
					mediaSubmitted = mediaSubmitted || i == 0
					continue
				}
				writeAt := time.Now()
				n, err := x.server.audioSocket.WriteToUDP(p, peer)
				maxWrite = max(maxWrite, time.Since(writeAt))
				netstats.Add(n)
				if err != nil {
					if errors.Is(err, native.ErrTemporarySend) {
						// Preserve sequence/FEC progress, but never spin or queue stale
						// media behind a congested shared socket. Try the next frame
						// at its normal deadline; a dropped parity packet is not fatal.
						udpDrops += len(packets) - i
						break
					}
					return err
				}
				if i == 0 {
					mediaSubmitted = true
					now := time.Now()
					if !lastSend.IsZero() {
						maxGap = max(maxGap, now.Sub(lastSend))
					}
					lastSend = now
					opusSent++
				} else {
					fecSent++
				}
			}
			if mediaSubmitted && !sentAudio {
				sentAudio = true
				logging.Debugf("gamestream: first Opus packet submitted input_rate=%d encoder_rate=48000 payload_bytes=%d native_pacing=%t passthrough=%t", previousRate, len(packet), pacer != nil, direct)
			}
		}
	}
}
