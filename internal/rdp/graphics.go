package rdp

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"anykvm/internal/logging"
)

const gfxChannel = 1
const dvcMaxVersion uint16 = 3

type displayCodec uint16

const (
	codecClear       displayCodec = 0x0008
	codecProgressive displayCodec = 0x0009
	codecPlanar      displayCodec = 0x000a
	codecAVC420      displayCodec = 0x000b
	codecHEVC420     displayCodec = 0x0010
	codecHEVC444     displayCodec = 0x0012
)

func (codec displayCodec) String() string {
	switch codec {
	case codecHEVC444:
		return "hevc444"
	case codecHEVC420:
		return "hevc"
	case codecAVC420:
		return "h264"
	case codecPlanar:
		return "planar"
	case codecProgressive:
		return "progressive"
	default:
		return "clearcodec"
	}
}

func (c *client) sendVC(p []byte) error {
	if len(p) >= 2 && p[1] == gfxChannel && (p[0]>>4 == 2 || p[0]>>4 == 3) {
		c.graphicsSendMu.Lock()
		defer c.graphicsSendMu.Unlock()
		if conn := c.graphicsUDP(); conn != nil {
			return writeTunnel(conn, 2, p)
		}
	}
	return c.sendStaticVC(c.data.dvc, p)
}

func (c *client) sendStaticVC(channel uint16, p []byte) error {
	c.staticWriteMu.Lock()
	defer c.staticWriteMu.Unlock()
	return c.sendStaticVCLocked(channel, p)
}

// Caller holds staticWriteMu.
func (c *client) sendStaticVCLocked(channel uint16, p []byte) error {
	for off := 0; off < len(p); {
		n := min(vcChunk, len(p)-off)
		flags := uint32(0)
		if off == 0 {
			flags |= 1
		}
		if off+n == len(p) {
			flags |= 2
		}
		if err := c.sendMCS(channel, join(u32(uint32(len(p))), u32(flags), p[off:off+n])); err != nil {
			return err
		}
		off += n
	}
	return nil
}

func (c *client) handleVC(p []byte) error {
	if !c.dvcCaps {
		return fmt.Errorf("%w: static-channel data before DRDYNVC initialization", errProtocol)
	}
	if len(p) < 8 {
		return fmt.Errorf("%w: static-channel header length %d", errProtocol, len(p))
	}
	total, flags := int(le.Uint32(p)), le.Uint32(p[4:])
	p = p[8:]
	if total < 1 || total > 1<<20 {
		return fmt.Errorf("%w: static-channel total length %d", errProtocol, total)
	}
	if flags & ^uint32(0x13) != 0 {
		return fmt.Errorf("%w: unsupported static-channel flags %#x", errProtocol, flags)
	}
	if flags&1 != 0 {
		if c.vcTotal != 0 {
			return fmt.Errorf("%w: overlapping static-channel fragments", errProtocol)
		}
		c.vcTotal = total
		c.vcBuf = c.vcBuf[:0]
	}
	if c.vcTotal != total || len(p) > total-len(c.vcBuf) {
		return fmt.Errorf("%w: static-channel fragment length %d, total %d, buffered %d, expected total %d", errProtocol, len(p), total, len(c.vcBuf), c.vcTotal)
	}
	c.vcBuf = append(c.vcBuf, p...)
	if flags&2 == 0 {
		return nil
	}
	if len(c.vcBuf) != total {
		return fmt.Errorf("%w: incomplete static-channel message (%d of %d bytes)", errProtocol, len(c.vcBuf), total)
	}
	c.vcTotal = 0
	c.dvcReadMu.Lock()
	err := c.handleDVC(c.vcBuf)
	c.dvcReadMu.Unlock()
	if err != nil {
		return fmt.Errorf("static-channel flags=%#x length=%d: %w", flags, total, err)
	}
	return nil
}

func dvcInteger(p []byte, width byte) (uint32, []byte, error) {
	if width > 2 {
		return 0, nil, errProtocol
	}
	n := 1 << width
	if len(p) < n {
		return 0, nil, errProtocol
	}
	v := uint32(0)
	for i := 0; i < n; i++ {
		v |= uint32(p[i]) << (8 * i)
	}
	return v, p[n:], nil
}

func (c *client) handleDVC(p []byte) error {
	if len(p) == 0 {
		return fmt.Errorf("%w: empty DVC message", errProtocol)
	}
	if p[0]>>4 == 9 {
		return c.handleSoftSyncResponse(p)
	}
	header := p[0]
	p = p[1:]
	cmd := header >> 4
	if (cmd == 6 || cmd == 7) && len(p)+1 > vcChunk {
		return fmt.Errorf("%w: compressed DVC PDU exceeds 1600 bytes", errProtocol)
	}
	if cmd == 5 {
		if len(p) != 3 || c.gfxCreated {
			return fmt.Errorf("%w: DVC capabilities length %d, repeated=%t", errProtocol, len(p)+1, c.gfxCreated)
		}
		version := le.Uint16(p[1:])
		if version < 1 || version > dvcMaxVersion {
			return fmt.Errorf("%w: unsupported DVC capability version %d", errProtocol, version)
		}
		// MS-RDPEDYC 1.7: the response advertises the client's maximum version.
		// Select the highest version supported by both endpoints.
		c.dvcClientVersion = version
		c.dvcVersion = min(version, dvcMaxVersion)
		c.gfxCreated = true
		if err := c.sendVC(join([]byte{0x10, gfxChannel}, []byte("Microsoft::Windows::RDS::Graphics\x00"))); err != nil {
			return err
		}
		if c.s.cfg.OnDesktopResize != nil {
			c.dispCreated = true
			if err := c.sendVC(join([]byte{0x10, dispChannel}, []byte("Microsoft::Windows::RDS::DisplayControl\x00"))); err != nil {
				return err
			}
		}
		return c.createExtensionChannels()
	}
	ch, p, err := dvcInteger(p, header&3)
	if err != nil {
		return fmt.Errorf("DVC command=%#x channel-id width=%d: %w", cmd, header&3, err)
	}
	if ch == dispChannel {
		return c.handleDisplayDVC(header, p)
	}
	if ch == gamepadChannel && c.gamepad != nil && c.gamepad.requested {
		return c.handleExtensionDVC(c.gamepad, gamepadChannel, header, p)
	}
	if ch == cursorChannel && c.cursorExtension != nil && c.cursorExtension.requested {
		return c.handleExtensionDVC(c.cursorExtension, cursorChannel, header, p)
	}
	if ch == videoChannel && c.videoExtension != nil && c.videoExtension.requested {
		return c.handleExtensionDVC(c.videoExtension, videoChannel, header, p)
	}
	if ch == inputChannel && c.inputExtension != nil && c.inputExtension.requested {
		return c.handleDigitizerDVC(header, p)
	}
	if ch != gfxChannel || !c.gfxCreated {
		return fmt.Errorf("%w: DVC command=%#x channel=%d, graphics requested=%t", errProtocol, cmd, ch, c.gfxCreated)
	}
	switch cmd {
	case 1:
		if len(p) != 4 || c.gfxOpen {
			return fmt.Errorf("%w: DVC create-response length %d, repeated=%t", errProtocol, len(p), c.gfxOpen)
		}
		if status := le.Uint32(p); int32(status) < 0 {
			return fmt.Errorf("client rejected the RDPGFX channel (HRESULT=%#08x)", status)
		}
		c.gfxOpen = true
		return c.trySwitchUDP()
	case 2, 6:
		if !c.gfxOpen {
			return fmt.Errorf("%w: DVC data-first before create response", errProtocol)
		}
		n, data, err := dvcInteger(p, (header>>2)&3)
		if err != nil || n == 0 || n > 1<<20 || c.dvcTotal != 0 {
			return fmt.Errorf("%w: DVC data-first total=%d, length width=%d, pending total=%d", errProtocol, n, (header>>2)&3, c.dvcTotal)
		}
		if cmd == 6 {
			if c.dvcVersion != 3 {
				return fmt.Errorf("%w: compressed DVC data without version 3 negotiation", errProtocol)
			}
			data, err = c.dvcCompression.decode(data)
			if err != nil {
				return err
			}
		}
		c.dvcTotal, c.dvcBuf = int(n), c.dvcBuf[:0]
		return c.appendGFX(data)
	case 3, 7:
		if !c.gfxOpen {
			return fmt.Errorf("%w: DVC data before create response", errProtocol)
		}
		if cmd == 7 {
			if c.dvcVersion != 3 {
				return fmt.Errorf("%w: compressed DVC data without version 3 negotiation", errProtocol)
			}
			p, err = c.dvcCompression.decode(p)
			if err != nil {
				return err
			}
		}
		if c.dvcTotal == 0 {
			return c.handleGFX(p)
		}
		return c.appendGFX(p)
	case 4:
		return errors.New("client closed the RDPGFX channel")
	default:
		return fmt.Errorf("%w: unsupported DVC command=%#x header=%#x", errProtocol, cmd, header)
	}
}

func (c *client) appendGFX(p []byte) error {
	if len(p) > c.dvcTotal-len(c.dvcBuf) {
		return fmt.Errorf("%w: DVC fragment length %d, buffered %d, total %d", errProtocol, len(p), len(c.dvcBuf), c.dvcTotal)
	}
	c.dvcBuf = append(c.dvcBuf, p...)
	if len(c.dvcBuf) != c.dvcTotal {
		return nil
	}
	c.dvcTotal = 0
	return c.handleGFX(c.dvcBuf)
}

func avcCapability(p []byte) (uint32, uint32, error) {
	version, flags, _, err := graphicsCapability(p, "h264")
	return version, flags, err
}

func graphicsCapability(p []byte, preference string) (uint32, uint32, displayCodec, error) {
	return graphicsCapabilityWithReport(p, preference, nil)
}

func graphicsCapabilityWithReport(p []byte, preference string, report func(string), policies ...*CodecOptions) (uint32, uint32, displayCodec, error) {
	allowed := DefaultCodecOptions()
	if len(policies) != 0 && policies[0] != nil {
		allowed = *policies[0]
	}
	if len(p) < 2 {
		return 0, 0, 0, fmt.Errorf("%w: truncated GFX capability count", errProtocol)
	}
	count := int(le.Uint16(p))
	p = p[2:]
	if count < 1 || count > 64 {
		return 0, 0, 0, fmt.Errorf("%w: GFX capability count %d", errProtocol, count)
	}
	var version, flags uint32
	var hevcVersion, hevcFlags uint32
	var hevc444Version, hevc444Flags uint32
	var bitmapVersion, bitmapFlags uint32
	var progressiveVersion, progressiveFlags uint32
	advertised := make([]string, 0, count)
	for i := 0; i < count; i++ {
		if len(p) < 8 {
			return 0, 0, 0, fmt.Errorf("%w: truncated GFX capability %d", errProtocol, i)
		}
		v, size := le.Uint32(p), int(le.Uint32(p[4:]))
		if size < 4 || size > len(p)-8 {
			return 0, 0, 0, fmt.Errorf("%w: GFX capability %d version=%#x data length=%d, available=%d", errProtocol, i, v, size, len(p)-8)
		}
		f := le.Uint32(p[8:])
		supported := false
		bitmap := false
		reason := "unknown_version"
		switch v {
		case 0x80004:
			bitmap = size == 4
		case 0x80105:
			bitmap = size == 4
			supported = bitmap && f&0x10 != 0
			reason = "AVC420_ENABLED_absent"
		case 0xa0100:
			// Version 10.1 implies AVC support and has 16 reserved zero bytes,
			// not a flags word (MS-RDPEGFX 2.2.3.4 and 1.7).
			supported = size == 16 && bytes.Equal(p[8:8+size], make([]byte, 16))
			bitmap = supported
			reason = "invalid_v10.1_reserved_data"
		case 0x000b0200, 0x000b0300, 0x000b0500:
			bitmap = (allowed.HEVC || allowed.HEVC444) && size == 4 && (v != 0xb0500 || allowed.HEVC444)
			supported = bitmap && f&0x20 == 0
			reason = "AVC_DISABLED"
			if allowed.HEVC && bitmap && f&0x400 != 0 && v > hevcVersion {
				hevcVersion, hevcFlags = v, f&(3|gfxCapsScaledMapDisable)|0x400
				if !allowed.AVC || f&0x20 != 0 {
					hevcFlags |= 0x20
				}
			}
		case 0xa0002, 0xa0200, 0xa0301, 0xa0400, 0xa0502, 0xa0600, 0xa0601, 0xa0701:
			// 0xa0601 is the historical documented spelling of version 10.6.
			bitmap = size == 4
			supported = bitmap && f&0x20 == 0
			reason = "AVC_DISABLED"
		}
		if bitmap && v == 0xb0500 && allowed.HEVC444 && f&0x2400 == 0x2400 {
			hevc444Version, hevc444Flags = v, f&(3|gfxCapsScaledMapDisable)|0x2400
			if !allowed.AVC || f&0x20 != 0 {
				hevc444Flags |= 0x20
			}
		}
		if supported {
			reason = "enabled"
		}
		advertised = append(advertised, fmt.Sprintf("version=0x%08x length=%d flags=0x%08x AVC420=%t (%s)", v, size, f, supported, reason))
		if reason == "unknown_version" {
			// Preserve extension bytes for interoperability investigations. New
			// versions/unknown flags alone do not establish HEVC support. Bound
			// client-controlled data even when reporting a rejected capability.
			data := p[8 : 8+size]
			suffix := ""
			if len(data) > 64 {
				data, suffix = data[:64], "..."
			}
			advertised[len(advertised)-1] += fmt.Sprintf(" data=%x%s", data, suffix)
		}
		scaledFlags := uint32(0)
		if v == 0xa0701 || v == 0xb0200 || v == 0xb0300 || v == 0xb0500 {
			scaledFlags = f & gfxCapsScaledMapDisable
		}
		if supported && v > version {
			version, flags = v, scaledFlags
			if v == 0x80105 {
				flags = 0x10
			}
		}
		if bitmap && v > bitmapVersion {
			bitmapVersion, bitmapFlags = v, f&3|scaledFlags
			if v >= 0xa0002 && v != 0xa0100 {
				bitmapFlags |= 0x20
			}
		}
		// THINCLIENT peers only require regular RemoteFX. Do not clear their
		// flag to force a codec that they did not promise to implement.
		if bitmap && f&1 == 0 && v > progressiveVersion {
			progressiveVersion, progressiveFlags = v, f&2|scaledFlags
			if v >= 0xa0002 && v != 0xa0100 {
				progressiveFlags |= 0x20
			}
		}
		p = p[8+size:]
	}
	if len(p) != 0 {
		return 0, 0, 0, fmt.Errorf("%w: %d trailing GFX capability bytes", errProtocol, len(p))
	}
	if report != nil {
		report(strings.Join(advertised, "; "))
	}
	automatic := preference == "" || preference == "auto"
	if allowed.HEVC444 && (automatic || preference == "hevc444") && hevc444Version != 0 {
		return hevc444Version, hevc444Flags, codecHEVC444, nil
	}
	if preference == "hevc444" {
		return 0, 0, 0, fmt.Errorf("HEVC444 requires an enabled policy and v11.5 HEVC_ENABLE + HEVC444_ENABLE")
	}
	if allowed.HEVC && (automatic || preference == "hevc") && hevcVersion != 0 {
		return hevcVersion, hevcFlags, codecHEVC420, nil
	}
	if preference == "hevc" {
		return 0, 0, 0, fmt.Errorf("no usable HEVC420 capability advertised; HEVC requires v11.2/v11.3 with HEVC_ENABLE and rdp.codecs.hevc=true; capabilities: [%s]", strings.Join(advertised, "; "))
	}
	if allowed.AVC && (automatic || preference == "h264") && version != 0 {
		return version, flags, codecAVC420, nil
	}
	if preference == "h264" {
		return 0, 0, 0, fmt.Errorf("no usable AVC420 capability advertised; H.264 is required; capabilities: [%s]", strings.Join(advertised, "; "))
	}
	// Automatic selection prefers AVC420, then eligible Progressive, then
	// Planar. Planar and ClearCodec share the baseline capability requirement;
	// explicit policies keep their requested codec.
	if allowed.Progressive && automatic && progressiveVersion != 0 {
		return progressiveVersion, progressiveFlags, codecProgressive, nil
	}
	if preference == "progressive" {
		if !allowed.Progressive || progressiveVersion == 0 {
			return 0, 0, 0, fmt.Errorf("no usable non-THINCLIENT capability advertised; RemoteFX Progressive is required; capabilities: [%s]", strings.Join(advertised, "; "))
		}
		return progressiveVersion, progressiveFlags, codecProgressive, nil
	}
	if bitmapVersion == 0 {
		return 0, 0, 0, fmt.Errorf("no implemented RDPGFX capability advertised; capabilities: [%s]", strings.Join(advertised, "; "))
	}
	if allowed.Planar && (automatic || preference == "planar") {
		return bitmapVersion, bitmapFlags, codecPlanar, nil
	}
	if allowed.ClearCodec && (automatic || preference == "clearcodec") {
		return bitmapVersion, bitmapFlags, codecClear, nil
	}
	return 0, 0, 0, fmt.Errorf("no permitted RDPGFX encoding is supported by this client; allowed: [%s]", allowed)
}

func (c *client) handleGFX(p []byte) error {
	for len(p) > 0 {
		if len(p) < 8 {
			return fmt.Errorf("%w: GFX header length %d", errProtocol, len(p))
		}
		kind, n := le.Uint16(p), int(le.Uint32(p[4:]))
		if n < 8 || n > len(p) || le.Uint16(p[2:]) != 0 {
			return fmt.Errorf("%w: GFX command=%#x length=%d, available=%d, flags=%#x", errProtocol, kind, n, len(p), le.Uint16(p[2:]))
		}
		body := p[8:n]
		p = p[n:]
		switch kind {
		case 0x12:
			if c.ready {
				return fmt.Errorf("%w: repeated GFX capability advertisement", errProtocol)
			}
			if c.s.cfg.OnSessionStartResult != nil && c.s.cfg.GraphicsPassthrough != nil && c.s.cfg.GraphicsPassthrough() {
				if err := validateGraphicsCapabilities(body); err != nil {
					return err
				}
				c.relayOptions.Capabilities = bytes.Clone(body)
				c.relayOptions.PointerCapabilities = bytes.Clone(c.pointerCapabilities)
				c.relayOptions.PointerFastPath = c.pointerFastPath
				c.relayOptions.Pointer = c.relayPointer
				c.pointerInitializing.Store(true)
				c.codec = codecPlanar // Bridge startup label; no local encoder is used.
				logging.Infof("rdp: %s: forwarding complete RDPGFX capabilities upstream (%d sets, %d bytes)", c.conn.RemoteAddr(), le.Uint16(body), len(body))
				if err := c.activate(); err != nil {
					return err
				}
				if err := c.trySwitchUDP(); err != nil {
					return err
				}
				continue
			}
			runtime := c.s.runtimeConfig()
			allowed := DefaultCodecOptions()
			if runtime.AllowedCodecs != nil {
				allowed = *runtime.AllowedCodecs
			}
			version, flags, codec, err := graphicsCapabilityWithReport(body, runtime.Codec, func(advertised string) {
				logging.Infof("rdp: %s: RDPGFX capabilities advertised: [%s]", c.conn.RemoteAddr(), advertised)
			}, runtime.AllowedCodecs)
			if err != nil {
				return err
			}
			if err := c.sendGFX(gfxCapabilityConfirm(version, flags)); err != nil {
				return err
			}
			logging.Infof("rdp: %s: RDPGFX capability confirmed version=0x%08x flags=0x%08x codec=%s allowed=[%s]", c.conn.RemoteAddr(), version, flags, codec, allowed)
			c.gfxVersion, c.gfxFlags = version, flags
			c.relayOptions = graphicsRelayOptions(body, version, flags, codec, runtime.Codec, allowed)
			c.hevcFrameAttributes = version == 0xb0300 || version == 0xb0500
			c.codec = codec
			c.codecFallbacks = graphicsCodecFallbacks(body, version, codec, runtime.Codec, allowed, flags)
			c.scaledMapping = graphicsSupportsScaledMapping(version, flags)
			if err := c.activate(); err != nil {
				return err
			}
			if err := c.trySwitchUDP(); err != nil {
				return err
			}
		case 0xd:
			if !c.ready || len(body) != 12 {
				return fmt.Errorf("%w: GFX frame-ack length %d, ready=%t", errProtocol, len(body), c.ready)
			}
			if le.Uint32(body[4:]) <= 8 {
				logging.Infof("rdp: graphics ACK frame=%d queue=%d decoded=%d", le.Uint32(body[4:]), le.Uint32(body), le.Uint32(body[8:]))
			}
			if err := c.acknowledgeFrame(le.Uint32(body[4:]), le.Uint32(body)); err != nil {
				return err
			}
		case 0x16:
			if !c.ready || len(body) != 12 {
				return fmt.Errorf("%w: GFX QoE frame-ack length %d, ready=%t", errProtocol, len(body), c.ready)
			}
		case 0x10:
			// Clients may advertise cached surfaces; this server does not reuse them.
			if len(body) < 2 || len(body) != 2+int(le.Uint16(body))*12 {
				return fmt.Errorf("%w: GFX cache-import-offer length %d", errProtocol, len(body))
			}
		default:
			return fmt.Errorf("%w: unsupported GFX command=%#x length=%d", errProtocol, kind, n)
		}
	}
	return nil
}

func gfxPDU(kind int, p []byte) []byte { return join(u16(kind), u16(0), u32(uint32(8+len(p))), p) }

func gfxCapabilityConfirm(version, flags uint32) []byte {
	data := u32(flags)
	if version == 0xa0100 {
		data = make([]byte, 16)
	}
	return gfxPDU(0x13, join(u32(version), u32(uint32(len(data))), data))
}

// Display codecs already compress their bitmap payloads. Transport them using
// valid uncompressed RDP8 segments without additional bulk compression.
func segmentGFX(p []byte) []byte {
	const chunk = 65535
	if len(p) <= chunk {
		return join([]byte{0xe0, 4}, p)
	}
	n := (len(p) + chunk - 1) / chunk
	// The complete container size is known. Avoid reallocating and recopying
	// earlier segments while building each large graphics message.
	out := make([]byte, 7, 7+len(p)+5*n)
	out[0] = 0xe1
	le.PutUint16(out[1:], uint16(n))
	le.PutUint32(out[3:], uint32(len(p)))
	for len(p) > 0 {
		k := min(chunk, len(p))
		out = append(out, u32(uint32(k+1))...)
		out = append(out, 4)
		out = append(out, p[:k]...)
		p = p[k:]
	}
	return out
}

func (c *client) sendGFX(p []byte) error {
	return c.sendGFXBatched(p, nil)
}

func (c *client) ensureGraphicsSize(w, h int) error {
	return c.ensureGraphicsLayout(makeGraphicsLayout(w, h, w, h, false))
}

func graphicsReset(w, h int) []byte {
	return join(graphicsResetOutput(w, h), graphicsCreateSurface(1, w, h), gfxPDU(0xf, join(u16(1), u16(0), u32(0), u32(0))))
}

func graphicsResetOutput(w, h int) []byte {
	p := make([]byte, 332)
	le.PutUint32(p, uint32(w))
	le.PutUint32(p[4:], uint32(h))
	le.PutUint32(p[8:], 1)
	le.PutUint32(p[20:], uint32(w-1))
	le.PutUint32(p[24:], uint32(h-1))
	le.PutUint32(p[28:], 1)
	return gfxPDU(0xe, p)
}

func graphicsFrame(data []byte, w, h int, id uint32, timestamp time.Time) []byte {
	return join(graphicsFrameParts(data, w, h, id, timestamp)...)
}

// Keep the AU separate from its small headers. The sender borrows all parts
// through completion; callers must retain or copy mutable capture storage.
func graphicsFrameParts(data []byte, w, h int, id uint32, timestamp time.Time) [][]byte {
	return graphicsAVCFrameParts(data, w, h, id, timestamp, false, false)
}

const avcRenderSurface = 0xfffd

func graphicsAVCFrameParts(data []byte, w, h int, id uint32, timestamp time.Time, separate, legacy bool) [][]byte {
	rect := join(u16(0), u16(0), u16(w), u16(h))
	// MS-RDPEGFX AVC metadata must describe whether this region refines a
	// previous picture. Keep recovery pictures independent, including IDRs
	// after resize/session recovery, rather than deriving this from frame ID.
	quant := byte(22)
	if legacy {
		quant = legacyQSVQuant(data)
	}
	avc := join(u32(1), rect, []byte{quant, 100})
	surface, wireRect := 1, rect
	if separate {
		surface = avcRenderSurface
		wireRect = join(u16(0), u16(0), u16((w+15)&^15), u16((h+15)&^15))
	}
	wire := join(u16(surface), u16(0xb), []byte{0x20}, wireRect, u32(uint32(len(avc)+len(data))), avc)
	header := gfxPDU(1, wire)
	le.PutUint32(header[4:], uint32(len(header)+len(data)))
	parts := [][]byte{graphicsStartFrame(id, timestamp), header, data}
	if separate {
		// Keep the decoded padding off the mapped surface. The copy is part of
		// this logical frame and must complete before display/acknowledgment.
		parts = append(parts, gfxPDU(5, join(u16(avcRenderSurface), u16(1), rect, u16(1), u16(0), u16(0))))
	}
	return append(parts, gfxPDU(0xc, u32(id)))
}

func (c *client) frameWindowFull() bool {
	c.ackMu.Lock()
	defer c.ackMu.Unlock()
	return c.graphicsWindowFull(time.Now(), false)
}

// Snapshot the condition and its notification under the same lock. The legacy
// ACK channel also wakes idle rendering, which must not steal a sender's wakeup.
func (c *client) graphicsWindowWait() <-chan struct{} {
	c.ackMu.Lock()
	defer c.ackMu.Unlock()
	if !c.graphicsWindowFull(time.Now(), false) {
		return nil
	}
	if c.ackChanged == nil {
		c.ackChanged = make(chan struct{})
	}
	return c.ackChanged
}
func (c *client) waitWindow() error {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		wake := c.graphicsWindowWait()
		if wake == nil {
			return nil
		}
		if timer == nil {
			c.stalls.beginACKWait()
			defer c.stalls.endACKWait()
			timer = time.NewTimer(5 * time.Second)
		}
		select {
		case <-c.done:
			return nil
		case <-wake:
		case <-timer.C:
			if !c.frameWindowFull() {
				return nil
			}
			return fmt.Errorf("graphics frame acknowledgment timed out: %s; transport %s", c.graphicsFlowStatus(), c.graphicsTransportStatus())
		}
	}
}

func (c displayCodec) video() bool {
	return c == codecAVC420 || c == codecHEVC420 || c == codecHEVC444
}
