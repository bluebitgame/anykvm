# VNC, RTSP and RDP upstream sources

Set `targets[].video.source` to a VNC, RTSP or RDP URL to feed a remote source into
AnyKVM's viewer services. A target's `rdp` block configures its upstream
connection; the top-level `rdp` block configures the [AnyKVM listener](rdp-server.md).
For Apple Screen Sharing, see [ARD](ard-client.md). For Linux local QEMU
SPICE TCP and the local GL/DMA-BUF path, see [SPICE](spice-source.md).

## Configuration

```yaml
targets:
  - name: Camera
    video:
      source: rtsp://camera.example/live
    rtsp:
      username: user
      password_env: CAMERA_PASSWORD
      transport: tcp
      timeout: 10s
  - name: Remote desktop
    video:
      source: rdp://desktop.example:3389
      mode: "1920x1080@30"
    rdp:
      username: user
      password_env: DESKTOP_PASSWORD
      domain: EXAMPLE
      security: nla
      timeout: 15s
```

Omitted `audio.source` and `hid.device` default to `auto`, following the source's
available audio and input. Set either to an empty string to disable it. RTSP
provides audio but no input; RDP provides both through the video session.

Source URLs contain connection addresses, without embedded credentials. Use
the target's `rdp`, `rtsp` or `vnc` block for authentication; URL credentials
are rejected. Bracket IPv6 addresses. For RDP and RTSP, `password_env` is resolved on every open and cannot
be combined with `password`. Saved source passwords select private file
permissions and are redacted/retained by the Web configuration editor.

Open **Targets**, select the target and enter credentials after **Source** and
**Mode** in **Video**. RDP, RTSP/RTSPS and ARD expose **Username** and
**Password**; VNC and SPICE expose **Password** only. Existing passwords remain masked;
leaving the password field empty keeps the saved value. A Windows domain can
be included as `DOMAIN\username`. Credential-only changes take effect on new
upstream connections after **Save & Apply**, without restarting the service or
disconnecting authenticated sessions. Save & Apply also publishes all other
Target settings, including TLS verification, source addresses, video modes,
audio and input, to the running process. They take effect on the next client
connection without restarting the service. Reconnecting uses this in-memory
snapshot; it does not reload the configuration file. Active sessions retain
their current devices. Web and GameStream target catalogs update on apply.

Credential fields contain literal values and do not need URL encoding.
Entering a password in the form replaces that protocol's `password_env`
reference. Leaving it empty preserves the original password or environment reference.

## VNC support and Wake-on-LAN

For a remote VNC desktop, use `video.source: vnc://host:5900`. Automatic input
and available source audio share that connection:

```yaml
targets:
  - name: Remote VNC desktop
    video:
      source: vnc://host:5900
    vnc:
      password: "PASSWORD"
    audio:
      source: auto
    hid:
      device: auto
```

Set the upstream password in `vnc.password`. The source URL accepts only the
host and optional port; password prefixes and query parameters are rejected.
The standard VNC authentication supported by this client does not use a username.

The client requests Raw, CopyRect and desktop-resize updates. Tight, Hextile and
ZRLE decoding are not negotiated by this source. Audio requires the upstream
server's QEMU Audio extension; video and input work without it. Relative movement
uses QEMU pointer mode when available or updates the remembered absolute pointer position otherwise. These source
limits are separate from the AnyKVM VNC listener's supported encodings.

Set `targets[].wol.mac` to wake an unreachable VNC source. Optional
`wol.broadcast` defaults to `255.255.255.255:9`; use your subnet broadcast or an
explicit destination, bracketing IPv6 when a port is included. An empty MAC
disables waking. Reachable targets connect directly; authentication failures
do not trigger wake packets. The Web target editor exposes these options.

## RTSP support

Use RTSP over TCP for H.264 video with optional AAC-LC or G.711 mono audio.
Basic and Digest authentication are supported. `rtsps://` verifies the server
certificate. The default ports are 554 (RTSP) and 322 (RTSPS). UDP, multicast,
HEVC and generic HLS URLs are unsupported.

H.264 passthrough works with the standard build. Pixel/JPEG output uses
VideoToolbox on macOS or FFmpeg elsewhere. AAC-to-PCM uses AudioToolbox on
macOS or FFmpeg. Video remains available if the audio format is unsupported.

## RDP support and limits

Use `security: nla` for NLA/CredSSP with NTLMv2 or `security: tls` for TLS-only
login. The upstream certificate is verified by default. For a controlled test
server, enable **Skip upstream certificate verification** on that RDP target.
Kerberos, interactive login and legacy RDP encryption are unsupported.

- **Login failures:** Check the log for the TLS or NLA stage. NTLM status
  `0xc000006d` indicates a rejected logon. Check the domain and credentials.
  For older TLS peers, see [TLS settings](configuration.md#authentication-and-tls).
  When TLS 1.2 is allowed, a TLS 1.3 CredSSP early internal alert or public-key
  binding response timeout triggers one TLS 1.2 compatibility retry. The binding
  probe is bounded to three seconds. A successful retry is remembered for that
  source's subsequent opens; Require TLS 1.3 always overrides it. Explicit
  authentication failures and binding verification errors are not retried.
- **RDP viewers:** RDPGFX updates pass through in the standard build. The complete
  client capability advertisement goes upstream; the server's confirmation and
  graphics commands return unchanged, including AVC444, HEVC, bitmap caching
  and unknown extensions. Local `rdp.codecs` encoder policy does not restrict
  this relay. Transport framing, bounded queues and frame ACK mapping remain
  local. The bridge retains immutable command views instead of copying each
  complete frame; transport batching reads those views directly. ZGFX protocol
  compression is decoded separately from the untouched image-codec payload.
  With `-debug`, source statistics separate ZGFX decode, command dispatch,
  publication wait and upstream ACK writes. With upstream Display Control support,
  a single monitor follows the viewer's resolution, orientation and scale.
- **RDP viewer cursors:** Standard RDP Pointer updates follow the upstream
  source, including image masks, alpha, hotspots, cache indices/references,
  position and hidden/default states. Viewer pointer cache/size/fragmentation
  capabilities pass upstream; slow-path payloads and fast-path fragments return
  unchanged. Only connection framing is rebuilt. The host cursor is suppressed
  while opening or relaying an RDP target; local cursor capture resumes when
  switching to a local target. The optional MouseCursor DVC can fall back to
  standard Pointer transport. No local pointer image replaces a Work update.
- **RDP keyboard compatibility:** Physical key/scancode input remains
  scancodes by default. Received Unicode events retain their UTF-16 units and
  down/up direction. The RDP service's **Force Scancode** option
  (`rdp.force_unicode_scancodes`, default false) converts mapped ASCII letters,
  digits, symbols and keyboard controls to US-layout strokes for applications
  that reject Unicode input. Unmapped characters fall back to their original
  Unicode events, preserving Chinese, fullwidth symbols and surrogate pairs.
  This input conversion also applies during graphics relay and preserves held
  modifiers and the existing shortcut mapping policy. The remote keyboard
  layout, lock state and IME determine the resulting characters.
  Save & Apply updates the next connection without restarting the service.
  Explicitly declared iOS/iPadOS viewers additionally map the Apple US Option
  number-row symbols to F1-F12 in forced mode; see
  [RDP input compatibility](rdp-server.md). Other OS declarations and remaining
  Unicode characters keep their normal input paths.
- **GameStream AVC420:** Prefer RDPGFX 10.7 with scaled mappings disabled, then
  10.4, 10.0 and 8.1, and let the upstream choose. Exclude 10.3: the observed
  Windows peer selects AVC444v2 with that version. Compatible modern streams
  from one mapped desktop start forwarding at
  a complete IDR and retain every predictive access unit, including partial and
  zero dirty-region messages. The observed official Windows stream reconstructs
  complete pictures; arbitrary RDP region masks do not universally guarantee
  that property. Right/bottom macroblock padding is cropped by rewriting only
  the downstream SPS display metadata, without re-encoding pictures. Geometry
  and eight-bit 4:2:0 profile checks remain required.
  Native keyframe recovery on confirmed 10.4 or 10.7 resets graphics on the same
  authenticated RDP connection and waits for a new complete IDR. Frame ACK
  counts restart on capability confirmation, matching FreeRDP. Confirmed 10.0
  reopens the RDP source instead, retaining the GameStream connection and audio
  worker. Non-AVC updates (including AVC444), incompatible streams and active
  surface composition request AVC-disabled 8.1 graphics and local encoding,
  using in-channel renegotiation on modern versions or reconnecting on 10.0.
  A legacy 8.1 AVC stream retains complete-region forwarding and
  the existing decoder-backed composition behavior when available. Servers
  without AVC420 retain the existing bitmap fallback.
  Debug logs identify `mode=avc420-passthrough` and `mode=composed`, including
  the reason for composition.
- **GameStream HEVC:** With `gamestream.codecs.hevc` enabled, an RDP source can
  forward standard HEVC420 directly to Moonlight. Global `yuv444` also enables
  negotiated HEVC444. No local HEVC encoder or decoder is required. The source
  advertises RDPGFX 11.3/11.2 for 420 or 11.5 for 444, with AVC444 disabled.
  Require one full-size, fully mapped surface and one complete picture per
  frame, with eight-bit Main/420 or RExt Main444 SPS and a usable IDR. Cache
  VPS/SPS/PPS; parameter changes require another IDR. Partial updates, mixed
  codecs, surface composition, incompatible SPS and invalid NAL metadata fail
  explicitly; this HEVC path does not decode or re-encode a fallback picture.
  If the server does not confirm HEVC, reconnect with H.264 rather than forcing
  an unsupported capability. Keyframe requests renegotiate graphics on the
  same RDP transport and wait for a new confirmed IDR with a bounded deadline.
  The upstream must implement that graphics reset. Debug logs identify
  `mode=hevc-passthrough` and the negotiated chroma mode.
- **Other viewers:** Web and other pixel-based viewers can decode classic RemoteFX
  (CAVIDEO) and uncompressed graphics updates. AVC420 decoding uses VideoToolbox
  on macOS or the optional FFmpeg build on other hosts.
- **Input and audio:** Keyboard, absolute/relative mouse, three buttons, wheel,
  stereo PCM and FreeRDP-compatible 48 kHz stereo Opus are supported. Opus
  packets remain encoded for compatible consumers, including GameStream with
  a matching packet duration. Other consumers use PCM decoding. RDP-to-RDP
  audio retains complete protocol relay. Upstream clipboard, drives and cursor
  shapes are unsupported.
- **Relative mouse negotiation:** RDP sources send standard signed relative
  events when the upstream advertises support and Target `hid.mouse_mode` is
  `auto` or `relative`. Otherwise they retain absolute-coordinate fallback.
  The Target policy takes precedence over the viewer; see
  [RDP input behavior](rdp-server.md#input-and-cursor).
- **Server compatibility:** The upstream must complete licensing with
  `STATUS_VALID_CLIENT`. Full licensing challenges, legacy bitmap updates and
  AVC444/AVC444v2 are unsupported.

Classic RemoteFX target decoding uses the native C implementation. The complete
bitmap update crosses cgo once; RLGR1/RLGR3, inverse quantization, inverse DWT,
color conversion and region clipping run in C. CPU selection shares the
encoder's CPU/OS safety gates and tiers: scalar, SSE3/SSSE3, SSE4.2/AVX, AVX2,
AVX-512 and ARM64 NEON.

RDP targets also decode RemoteFX Progressive codec 9 in C, using persistent
SIMPLE/FIRST/UPGRADE state and normal or reduce-extrapolate inverse transforms.
Surface Copy and cache Copy work with both RemoteFX formats. Progressive
coefficient references survive encoding-context deletion; pixel copies do not
modify codec history. The Web path forwards Progressive updates for C/WASM
entropy decoding and WebGL/WebGPU reconstruction. Unsupported Progressive
updates reconnect once with Progressive disabled; JPEG and classic RemoteFX
fallbacks remain available. Progressive V2 (codec 13) is not advertised.

For diagnosis, set `ANYKVM_RDP_REMOTEFX_DECODER=native-scalar` to force the C
scalar decoder. `auto` (the default), `native`, `native-ssse3`, `native-avx`,
`native-avx2` and `native-avx512` select the corresponding native policy.
Unsupported explicit selections, including the removed `go` backend, report an
error. Legacy `native-sse2`/`native-sse41` aliases select SSSE3.
Selection occurs on the first decoded update after service environment loading;
restart the process to change it. The first decoded RemoteFX update logs the
selected backend. This setting is independent of downstream Progressive encoding.

Progressive encoding also requires a native CPU or GPU backend. The `go`
backend and automatic Go fallback have been removed; GPU initialization can
still fall back to native CPU encoding. Native processing failures are returned
to the existing protocol codec fallback. SIMD/GPU tests use scalar C references.
The former `ANYKVM_RDP_REMOTEFX_VERIFY` Go comparison diagnostic is removed.
