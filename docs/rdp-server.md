# RDP graphics server

AnyKVM's Go RDP server publishes the active target through TLS and RDPGFX.
It supports AVC420 H.264, RemoteFX Progressive, Planar YCoCg420 and ClearCodec,
plus keyboard/mouse, cursor, audio, clipboard and client-drive access.
Authentication and graphics negotiation complete before control takeover.
For the upstream RDP capture source, see [network sources](network-sources.md).

## Connection and configuration

RDP is disabled by default. Add the listener to a
[configured target setup](configuration.md#local-desktop-example), with a
nonempty account/password:

```yaml
rdp:
  addr: ":3389"
  udp: true
  username: anykvm
  password: REPLACE_WITH_A_PRIVATE_PASSWORD
  codecs:
    avc: true
    progressive: true
    planar: true
    clearcodec: true
    hevc: false
  profile: balanced
```

After [build preparation](build.md), run
`anykvm -config /path/to/config.yaml` and connect to port 3389. Listener and
account settings come from YAML. Credentials are AnyKVM credentials, independent
of OS login and VNC/Web accounts. Certificate selection follows the shared
[authentication and TLS settings](configuration.md#authentication-and-tls).

The server supports NLA/CredSSP and TLS clients with password authentication.
Kerberos, smart cards, Remote Credential Guard, an interactive Windows logon
screen, and unencrypted RDP are unsupported.

### UDP graphics transport

`rdp.udp` defaults to `true`. The server also listens on UDP at the TCP
listener's address and port (including an automatically assigned port when
using `:0`). Allow both TCP and UDP through firewalls and port forwarding.
Set `rdp.udp: false` and restart to use TCP only. If the UDP port cannot be
bound, the server logs the failure and continues with TCP.

Clients advertising reliable UDP and Soft-Sync can move the graphics dynamic
virtual channel to a TLS-protected MS-RDPEUDP version 1 tunnel. A single-use
random cookie binds the tunnel to the authenticated TCP session. Input, cursor,
audio, clipboard, client drives and display control retain their TCP transport.
Lossy UDP/DTLS and MS-RDPEUDP2 are not implemented.

UDP setup failure or unsupported client capabilities leave graphics on TCP.
The log `graphics transport switched to TLS over reliable UDP` confirms the
switch. A failure after switching ends the session; reconnect to negotiate a
working transport. The server does not replay partially delivered graphics
fragments onto TCP.

## Codec selection

H.264, RemoteFX Progressive, Planar and ClearCodec are enabled by default, in
that priority order. Disable other entries under `rdp.codecs` to force a codec.
Only codecs supported by the connected client can be selected. If capture or
encoding fails to initialize, AnyKVM tries the next enabled, compatible codec.
A configuration allowing only one codec has no fallback.

- H.264 uses 8-bit 4:2:0 video. `rdp.bitrate` sets host encoding kbps; 0 lets the
  encoder choose. Passthrough retains the source bitrate.
- RemoteFX Progressive sends lossy tiles. Set `rdp.profile` to `balanced`
  (default) for 50% -> 75% -> 100%, `max-compression` for
  25% -> 50% -> 75% -> 100%, or `simple` to send it in one update.
  The percentages select Microsoft's progressive subband precision tables,
  not RGB fidelity. MaxCompression is implemented in the CPU encoder and
  Windows FL10_1 GPU preprocessing path. In MaxCompression, Copy candidates
  require every intersecting source tile to be at least 75% complete; lower
  sources fall back to FIRST 25%. Verified 75% sources complete before Copy.
  Reconnect after changing the profile. `rdp.quant` accepts 6–15 (0 uses 6).
  Higher values reduce quality. Replace the obsolete `rdp.refine` key with
  `rdp.profile` when upgrading.
- Planar uses lossy YCoCg420. ClearCodec preserves RGB pixels. Both use RLE by
  default. Set `rdp.rle: false` to disable it for subsequent updates, which can
  increase bandwidth.
- To enable GPU Progressive or 4:4:4 output, open the
  [encoder settings](configuration.md#web-settings-editor) and reconnect.

Windows pure GPU Progressive requires D3D feature level 11_0 and keeps the
Shader Model 5 compute path. The former DX10 GS/SO encoder has been removed.
Automatic backend selection can fall back to the CPU encoder; an explicitly
required unsupported GPU backend reports an initialization error.

RemoteFX GPU preprocessing uses compact 8-bit Y/Cb/Cr input for CPU encoding
on Metal, D3D11 and Vulkan. Grayscale detection avoids unnecessary chroma
processing. Windows feature level 10_1 supports this preprocessing mode;
full GPU encoding still requires feature level 11_0.

Windows preprocessing defers device and shader creation until the first input
frame. Shared capture textures select their owning adapter by LUID; raw CPU
pixel inputs, which have no adapter identity, use hardware enumeration. Before
that frame, diagnostics report `device=pending-first-frame`. An adapter change
waits for outstanding GPU frames to be released, then recreates the device and
forces a full refresh without old Copy references. Waiting releases both the Go
and native queue locks; closing the stream cancels the wait. Pure GPU encoding
still validates device capabilities during encoder initialization.

The DX10 full-2x2 comparison also classifies solid Tiles against one common
RGB reference per Tile. R8 flags retain independent changed/nonuniform bits;
Gather and bitwise OR preserve both throughout reduction. The final pass keeps
an R8 export mask on the GPU and emits an exact BGR/status word for the existing
CPU SolidFill path. Solid Tiles bypass pixel export, ICT, DWT and entropy, and
complete q50 refinement immediately. Only the per-Tile color/status words are
read back to the CPU. This classification does not change the DX11 path.

SolidFill packet builders combine same-color Tiles horizontally and vertically
using a clipped quadtree and row-span joining. A full same-color screen becomes
one rectangle; holes, inactive Tiles and different colors are preserved. Native
CPU/GPU and Go planned-frame output use equivalent geometry.

### HEVC

`rdp.codecs.hevc: true` enables experimental 8-bit HEVC. Enable another codec
as a fallback. For HEVC444 also set `yuv444: true`. Selection prefers HEVC444,
HEVC420, H.264, Progressive, Planar, then ClearCodec according to client and
encoder support. Native HEVC444 requires compatible VideoToolbox hardware on
macOS or NVENC on Windows. HDR, 10-bit video and AVC444 are unsupported.

## Video, display and flow control

Physical screen capture does not change the host desktop mode. `video.mode`
dimensions limit output resolution; omitted dimensions add no configured ceiling.
Content is fitted to the client while preserving aspect ratio. Compatible
compressed sources can pass through; other formats need a matching decoder and
encoder. H.264 output requires even dimensions.

`screen:virtual` follows client resolution when `video.mode` has no fixed size.
RDP does not provide a refresh rate, so set `@FPS` when the default 60 Hz is
unsuitable. macOS virtual desktops also follow client DPI using 1x/2x density.
See [capture setup](capture.md). Only one monitor is supported.

In Windows App for Windows, enable **Update the resolution on resize** under
**Single display**. **Fit session to window** only scales the existing desktop.
Slow network connections or client decoding can reduce delivered frame rate;
source capture FPS is not the same as displayed FPS.

## Input and cursor

Standard relative mouse input is supported in both AnyKVM RDP roles. The
client advertises core version 0x00080011 (RDP 10.12) and relative input support;
the listener negotiates INPUT_FLAG_MOUSE_RELATIVE only with an eligible client
that confirms support. Slow-path relative events (0x8004) and fast-path relative
events (code 5) are accepted after negotiation. Relative deltas pass through
unchanged without output scaling or screen-boundary clipping. No private DVC
is used for mouse movement. Existing absolute-only clients remain supported.

The active Target's `hid.mouse_mode` takes precedence:

| Target mode | Behavior |
| --- | --- |
| `absolute` (including an empty/default setting) | Convert relative movement to bounded absolute coordinates |
| `relative` | Prefer native relative delivery; derive deltas from absolute input after an initial anchor; use absolute coordinates if the RDP source lacks relative support |
| `auto` | Follow the incoming absolute/relative event type, falling back to absolute when the RDP source lacks relative support |

Native relative movement retains its signed pixel deltas. Only absolute input
uses the existing geometry/letterbox mapping. Absolute-to-relative anchors reset
on Target, mode and geometry changes. Absolute input is preserved directly when
an upstream server cannot accept relative events. Relative clicks use zero
deltas so button events do not reposition the pointer. Reconnect and desktop
reactivation renegotiate support; queued input retains the capability state
from its admission time. Target policy is evaluated when input is dispatched.

The general RDP client and server implement three independent dynamic virtual
channels. `gamestream.gamepad` carries controller state and vibration,
`gamestream.cursor` controls server cursor composition, and `gamestream.video`
negotiates session video targets. The controller transport preserves 16 slots
and 32-bit button flags. Cursor composition restores the saved policy on
release or disconnect. Missing or malformed extensions leave the standard
desktop connection and the other extensions usable. Microsoft RdpGamepad uses
a separate protocol. See
[wire protocol and limits](rdp-extensions.md).

Slow/fast-path input supports scan codes, Unicode (including surrogate pairs),
three mouse buttons and vertical wheel. Local macOS/Windows inject Unicode
text; other HID backends fall back to US-layout ASCII. Held keys/buttons are
released on disconnect or takeover. Horizontal scrolling and extra buttons are
unsupported.

When actual output differs from the negotiated desktop size, the server repeats
the base RDP desktop activation before publishing the new graphics layout.
Client Bitmap capability dimensions and desktop-resize support are logged
for diagnosis; they do not by themselves determine the input coordinate domain.
For bitmap codecs without scaled surface mapping, the server encodes the
requested canvas within configured Target limits. Existing GPU or CPU bilinear
resampling fits the source proportionally, centers it, and fills the remaining
pixels black. Pointer coordinates use the same integer content rectangle.
Scaled surface mapping retains client-side fitting and native virtual displays
retain their actual pixels. No client OS or build-number workaround is used.

The shared top-level `auto_shortcut_mapping` defaults to true and is shown in
Web settings Preferences. Services retain their own mapping implementations.
On macOS, this policy maps left-Control C/X/V/A/Z/F/W/+/-
back to Command for clients reporting Mac/iOS. Other known client OS values
swap left Alt and left Win to Command/Option positions. Right modifiers and
unspecified client OS values retain their meanings. Set the option to `false`
and restart/reconnect to disable mapping. Other server OSes do not apply it.

The RDP service's **Force Scancode** option (`rdp.force_unicode_scancodes`)
prefers US keyboard strokes for ASCII and keyboard controls. Unmapped input
retains its Unicode events, including Chinese, fullwidth symbols and emoji.
Save and apply, then reconnect; the established session keeps its input policy.

With Force Scancode enabled, viewers explicitly declaring iOS in their RDP
General Capability Set also translate Apple US Option number-row symbols:

| Option chord | Unicode symbols | Function keys |
| --- | --- | --- |
| Option+1 through Option+0 | `¡ ™ £ ¢ ∞ § ¶ • ª º` | F1 through F10, in order |
| Option+- | `–` (U+2013) | F11 |
| Option+= | `≠` (U+2260) | F12 |

iPadOS uses the same iOS declaration (`osMajor=5`); no separate iPadOS value is
required. Unknown, macOS and other OS declarations retain the original symbols.
This feature is independent of `auto_shortcut_mapping` and works on every
server OS, including RDP Target relay. The server temporarily releases held
Alt modifiers for the generated F key and restores them afterward. Other
modifiers remain held; the client need not send a separate Alt event.

With `-debug`, each new RDP connection records scoped keyboard diagnostics for
its first five minutes. The `rdp: keydiag` lines cover Force Scancode conversion
events, the four arrow scan codes (including candidates without the extended
flag), Unicode arrow values, and Space/U+00A0/U+3000. Other input is excluded.
Codes are numeric; raw input packets and committed-text strings are not dumped.

The same `event` number joins `stage=receive`, optional `stage=convert`, actual
upstream `stage=send`, and `stage=handled`. Receive records show slow/fast input,
scancode versus Unicode, flags, down/up and the session's Force Scancode policy.
Send records show the actual RDP scan/unit, flags and `write_ok`; success means
the write completed, not that the remote application acknowledged the input.
`forwarded_events=0` can identify an ignored Unicode release or an unready HID
backend. Converted strokes may emit temporary modifiers and down/up events.
Reconnect to start another five-minute diagnostic window.

Use `video.cursor: client` to display the cursor separately from the video.
Local Windows capture sends the active system cursor shape, hotspot and hidden
state, including when running as a service. Cursor images follow desktop
downscaling but are never enlarged when the client requests a larger desktop.
Legacy destination-inverting pixels use black with a white outline; animated
cursor playback is not supported.
On Windows, the separate protocol cursor is hidden while DXGI reports that
the pointer is already composited into desktop pixels (for example during
native window movement), and restored when it becomes separate again.
Windows physical screens default to WGC with DXGI fallback for H.264, HEVC
and AV1 output. Other outputs retain DXGI dirty/move metadata by default;
`video.backend: dxgi` or `wgc` explicitly selects a preference. See
[Windows Graphics Capture](windows-wgc.md) for login-user helper behavior,
secure-desktop fallback, direct launches, and validation limitations.
RDP clients support cursor sizes up to 96×96.

## Audio, clipboard and client drives

Enable local sound playback in the viewer to receive 48 kHz stereo audio.
RDPSND offers FreeRDP-compatible Opus (`WAVE_FORMAT_OPUS`, `0x704F`, two
channels, no extra format data) and S16LE PCM. Compatible encoded Opus packets
are forwarded unchanged. PCM sources use Opus when the viewer accepts it and
an encoder is available; otherwise a viewer accepting PCM receives PCM.
Only the viewer's returned format indices are used. Surround/multistream
extensions are not advertised. FreeRDP must be built with Opus support to
negotiate that format.

RDP Targets viewed over RDP retain complete RDPSND protocol relay, including
upstream formats and original client confirmations; local format preferences
do not alter this path.
Select the audio source in the [target configuration](configuration.md#local-desktop-example).
Microphone redirection is unsupported.

### Clipboard and file transfer

Enable Clipboard in the viewer and reconnect. macOS supports text, HTML/RTF,
images and files. Other hosts require a clipboard backend. Set
`rdp.clipboard: false` to disable sharing. For each of `rdp.clipboard_options`
(`text`, `richtext`, `images`, `files`), set 0 for off, 1 for client to server,
2 for server to client or 3 for both (default). Restart after changing policy.

Copy files between Finder and the client's file manager using copy and paste.
The client must support streaming file transfers. A selection can contain up
to 1,024 entries, each file up to 2,147,483,647 bytes. Use ordinary files and
directories with Windows-compatible names. Client-to-Mac paste requires an app
that supports coordinated file reads, such as Finder.

### Redirected drive mounts

Select drives or folders in the viewer before connecting. `rdp.drive.permissions`
accepts 0 (off), 1 (read client files), 2 (write client files) or 3 (both,
default). Clipboard policy is independent. Redirected drives support files
larger than the clipboard limit.

With `rdp.drive.auto_mount: true`, macOS mounts a Finder network volume.
Linux needs rclone/FUSE and a writable mount root. Graphical sessions use
`$XDG_RUNTIME_DIR/anykvm/drives/<computer-name>` or a private temporary
directory. Headless sessions use `/mnt/<computer-name>`. The session log also
gives the loopback WebDAV URL. Disconnecting closes the mount. For random-access
editing on Linux, copy files locally first. Interrupted uploads can leave
partial files on the client.

## Connection troubleshooting

- Check the listener address, account/password, firewall and TLS settings.
  `authenticated RDPGFX session (codec=...)` confirms successful activation.
- If no usable codec is advertised, enable a compatible bitmap codec. Some
  mobile clients do not advertise H.264; changing bitrate cannot enable it.
- If an encoder fails, check native hardware support and media dependencies.
  On macOS, try disabling **Encoder → Low latency** and reconnecting when
  H.264 initialization reports `-12902`.
- Use `-info` or `-debug` for capture, encoding, send and ACK diagnostics.
  High send waits can indicate network pressure; ACK waits can indicate a slow
  client. Idle desktops naturally send fewer updates.
- Video loss after sleep/wake remains a known
  [session recovery issue](../TODO.md#session-recovery).

The legacy `rdp.codecs.h264` key remains accepted; `avc` wins if both are present.
Saving configuration writes `avc`.
