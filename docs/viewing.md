# Web, VNC and local viewer

Configure listeners and credentials using the
[configuration guide](configuration.md). For other viewers, see
[RDP](rdp-server.md) and [GameStream/Moonlight](gamestream.md).

## Browser access

The browser uses the configured `web.http`/`web.https` listener. The default is
[http://127.0.0.1:8080/](http://127.0.0.1:8080/).

H.264/HEVC/AV1 need compatible WebCodecs support on localhost or HTTPS; JPEG
works without WebCodecs. Selection falls back in the order AV1 → HEVC → H.264
→ JPEG, subject to browser support and the server's enabled codecs. `?codec=av1`,
`hevc`, `h264` or `jpeg` chooses the starting point: `?codec=hevc` tries HEVC,
then H.264, then JPEG. Decoder failures also move down this order. Target picker
links preserve these query parameters. AV1 also requires `web.codecs.av1: true`
and an available source/encoder.

The toolbar toggles fullscreen. Ctrl+Alt+Shift+X (Control+Option+Shift+X on macOS)
toggles video-only fullscreen. Escape forwarding depends on browser keyboard-lock
support/permission.

With **Preferences > Auto shortcut mapping** enabled (top-level
`auto_shortcut_mapping`, default true), Windows/Linux AnyKVM servers recognize
Apple browser User-Agents and map Command+C/X/V/A/Z/F/W/equals-plus/minus to
Control shortcuts. Shift is preserved, including Command+Shift+Z. Native
Control/Option combinations and other Command keys retain their meanings;
macOS servers do not apply this conversion. Web uses its own per-connection
mapper, independently of the RDP and GameStream implementations.

Refresh the Web page and reconnect after an upgrade. Disabling the shared
setting uses the existing restart-required flow. Keyboard forwarding applies
while the control surface has focus and requires the browser to deliver the
event; OS/browser-reserved shortcuts remain subject to browser capture.

## Buffering and diagnostics

For H.264, HEVC and AV1, `web.buffer_frames` accepts 0 (automatic, one frame)
or 1–8 frames. A smaller queue reduces display latency. Reconnect after changing
the setting. Add `?debug=video` (or `&debug=video` after a codec parameter)
to inspect H.264/HEVC frame rate, bitrate, queue depth and dropped frames.

## VNC access

Enable `vnc.addr`, for example `:5901`, for VNC access. `vnc.tls: true` enables
VeNCrypt TLS with the shared certificate. Set `vnc.password` for authentication.

For raw sources, JPEG output sends only changed regions; initial frames, resize
and full-refresh requests send the whole picture. `vnc.pixel_tolerance: 0`
(default) uses exact pixel comparisons. Positive values accumulate small RGB
changes per tile until the tolerance is exceeded, so gradual changes still
reach the viewer. Repeated changes can trigger an update even if colors return
to an earlier value.

`vnc.jpeg_quality: 0` (Auto) preserves source MJPEG quality and uses the viewer's
negotiated quality for raw sources. Compatible JPEG sources can send changed
regions without re-encoding. Optional TurboJPEG support is searched through
`ANYKVM_JPEG_LIBDIR`, the executable's `lib/` directory, and system library paths.
If unavailable, full-frame JPEG passthrough remains available.

A nonzero `vnc.jpeg_quality` forces that quality, including decoding and
re-encoding MJPEG. Reconnect after changing it.
Tight JPEG requires viewer JPEG support. Web UI quality levels differ from the
numeric YAML encoder quality.

ZRLE is enabled by default. Set `vnc.codecs.zrle: false` and reconnect to
exclude it. Audio requires a viewer with QEMU Audio support.

For using a remote VNC desktop as a capture source, see
[VNC upstream sources](network-sources.md#vnc-support-and-wake-on-lan).

## Video quality and media support

`web.bitrate`, `vnc.bitrate` and `rdp.bitrate` are host encoder targets in kbps;
passthrough retains source bitrate. JPEG quality is configured separately per
service. [Build and media runtime](build.md#native-and-optional-codecs) describes
native codecs and optional FFmpeg paths.

## Local viewer

Build with `--tags viewer`, then set top-level `viewer: true` in YAML. The SDL2
window starts on the first target; `hotkey_mod` plus 1–9/0 switches targets
(default Ctrl+Alt). Configured network services also run. Closing the viewer
exits AnyKVM. Default/headless builds need no SDL2.

See [build options](build.md#desktop-build-script) for platform dependencies
and combining the `viewer` and `ffmpeg` tags.
