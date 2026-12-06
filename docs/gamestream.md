# Experimental GameStream / Moonlight access

Use Moonlight to pair with AnyKVM and launch a configured target. One viewer
controls capture at a time. Connecting through Web, VNC or RDP takes over the
session. GameStream requires a CGO build.

## Pairing and access

Set **General / Preferences / Display name** (top-level YAML `name`) to change
the host name shown to Moonlight. Other named services share this setting;
empty uses `AnyKVM`. Apply and restart after changing it. Pairing identity and
Target names are retained. See [shared naming](configuration.md#local-desktop-example).

Add the GameStream listener to a
[configured target setup](configuration.md#local-desktop-example):

```yaml
gamestream:
  addr: ":47989"
  mode: multiport
  state: ""
  codecs:
    hevc: false
    av1: false
  profile: constrained_baseline
  lowdelay: true
  pacing_mbps: 0
```

Run `anykvm -config /path/to/config.yaml -gamestream-pair` in a terminal:

1. Manually add the server's LAN IPv4 address in Moonlight; automatic discovery
   is not implemented.
2. Start pairing and enter Moonlight's four-digit PIN in the AnyKVM terminal.
   Each attempt expires after two minutes.
3. Start with 720p / 30 FPS / H.264 / stereo / 5–10 Mbps and launch a target.
   Quit the current app before choosing another. AnyKVM target-switch hotkeys
   also work; the session's negotiated output size stays fixed.

After quitting, wait until Moonlight reflects the stopped session before
launching again. Immediate relaunch while the client still shows the previous
session state can fail. This state-synchronization issue remains in
[TODO](../TODO.md#gamestream).

Later runs omit `-gamestream-pair`; existing paired clients still authenticate.
Background services must omit the interactive pairing flag. `state.json` beside
the executable holds host identity/private key and paired certificates, with
private Unix permissions. Keep it across restarts; deleting it requires pairing
again. Linux console and AppImage launches instead use
`${XDG_DATA_HOME:-$HOME/.local/share}/anykvm/state.json`.
`gamestream.state` selects another file, with explicit relative paths
resolved from the working directory. VNC/Web passwords do not grant access.
Target names must be unique/nonempty; renaming changes their stable app IDs.

## Upstream video budgets

An AnyKVM RDP capture source requests the client's FPS/video bitrate through the
optional `gamestream.video` DVC. Updated upstream servers clamp to their Target/server
limits and return effective values. Both endpoints need the update for explicit
control; other RDP servers keep working. If no video budget is accepted, encoded
forwarding preserves the source rate rather than throttling it to the client's
preference; explicit `gamestream.pacing_mbps` still applies. See
[RDP video encoding policy](rdp-extensions.md#video-encoding-policy).

## Pointer input

The active Target's `hid.mouse_mode` applies to GameStream, including local HID:
`absolute` (also the empty default) delivers absolute positions; `relative`
delivers relative movement when the backend supports it; `auto` follows the
received motion type. An RDP source without negotiated relative support falls
back to absolute delivery. Absolute samples on a relative Target establish an
anchor before producing pixel deltas. Target, geometry and mode changes reset
that anchor.

The Target settings page offers Auto, Absolute and Relative. New Targets and
empty saved values retain the Absolute default; choose Auto explicitly to follow
the client's incoming motion type.

Moonlight's Touchscreen setting sends absolute position packets; Touchpad sends
relative motion. Physical iPad mice have an independent input path and may send
relative motion regardless of the finger-touch setting. Under `auto` or
`absolute`, touchscreen positions retain their absolute meaning, with stream
letterboxing removed before HID normalization.

For an absolute Target receiving only relative motion, AnyKVM accumulates a
bounded position estimate, initially centered. An absolute packet replaces that
estimate. Relative deltas alone cannot identify the client's physical cursor
position, so this conversion does not guarantee alignment with an iPad cursor.

The service logs each received/output motion combination once per Target policy
or geometry change. Debug input summaries include separate absolute/relative
input and output counts, plus the effective mode. Counts describe dispatched
events after queue coalescing; they do not expose pointer coordinates or log
every movement. These diagnostics distinguish protocol type from a coordinate
mapping or client cursor display problem.

## Audio encoding

GameStream uses stereo Opus at 48 kHz. The native audio encoder follows the
video encoder's Go ownership interface and C processing backend. C handles PCM
conversion and Opus encoding; Windows uses the packaged Opus DLL, macOS uses
AudioToolbox, and Unix can use system libopus. Optional libavcodec builds retain
their encoder fallback. Negotiated compatible Opus packets are forwarded directly.

RDP stereo PCM at 44.1 kHz passes through a fixed-ratio, 64-tap polyphase FIR
resampler in C. Filter history survives capture chunks, and the causal filter
delay is about 0.7 ms. The existing playback buffering and packet-send schedule
are unchanged. Improved resampling fidelity alone does not establish end-to-end
audio latency or eliminate network/device playback interruptions.

## Ports and codecs

Default TCP ports are 47989 (HTTP), 47984 (HTTPS) and 48010 (RTSP). UDP ports are
47998 (video), 47999 (control) and 48000 (audio). A custom HTTP base port uses
HTTPS -5, RTSP +21, and UDP +9/+10/+11. Avoid port conflicts with other servers
and the Web listener. Other AnyKVM services may remain enabled.

Set `gamestream.mode: singleport` (or select **Singleport** under GameStream's
**Mode** setting) to share `gamestream.addr` across HTTP, HTTPS, RTSP,
video, audio and control. Restart after applying. Forward/allow that one port
for both TCP and UDP, then add `host:port` manually in Moonlight. For example:

```yaml
gamestream:
  addr: ":47989"
  mode: singleport
```

Singleport mode requires a Moonlight client with session-ID media probes.
Clients without this capability are rejected during negotiation; use `multiport`
for those clients. Multiport mode remains the default
when `mode` is omitted. Existing pairing data is retained across mode
changes. The port must remain distinct from other AnyKVM services and servers.

With `-info` or `-debug`, the server logs the first accepted audio UDP probe.
If no valid audio probe arrives within five seconds of audio startup, it logs
one `audio UDP endpoint not ready` warning with the local endpoint and mode.
Check UDP forwarding and client probe support; late valid probes can still
establish the audio endpoint without reconnecting. Probe tokens are not logged.

Temporary audio UDP send failures (would-block, interruption or buffer
exhaustion) discard affected data and resume on subsequent audio deadlines.
Windows/Linux drops the remaining datagrams in the current batch; the macOS
native pacer drops individual datagrams and preserves media attempt spacing
even while congested. Drop counts are reported at most once per second with
`-info` or `-debug`. Permanent send errors still disable audio and retain the
operating-system error in the log; video/input remain usable.

H.264 is always available in negotiation. HEVC/AV1 are independently disabled
by default; enable the corresponding `gamestream.codecs` entry and restart.
They require a compatible encoded source or hardware encoder; see
[codec backends](build.md#native-and-optional-codecs). Raw/JPEG inputs use hardware
encoding for HEVC/AV1, with no software fallback.

Codec availability is checked during negotiation. If encoding fails, the session
does not switch codecs automatically; disable the failing codec and reconnect.
Browser codec settings are independent.

Video defaults to SDR 8-bit 4:2:0. The global **General → Encoder → YUV444**
setting (`yuv444: true`) enables native single-stream 8-bit 4:4:4 for new
connections. HEVC444 also requires `gamestream.codecs.hevc: true`. Support depends on the client and encoder: native macOS uses compatible
VideoToolbox hardware and native Windows uses supported NVENC hardware.
Other native backends currently do not provide 444. If unavailable or playback
fails, disable YUV444 and reconnect. There is no software fallback for these
native 444 paths.
RDP sources can instead forward compatible encoded HEVC420/HEVC444 without a
local encoder. They require a complete single-surface desktop and a confirmed
upstream HEVC mode; unsupported or composite updates fail explicitly. See
[RDP sources](network-sources.md#rdp-support-and-limits).
HDR/Main10 and surround audio are unsupported.

For native macOS H.264, `profile` accepts `constrained_baseline` (default),
`baseline`, `main` or `high`. Both `gamestream.lowdelay` and the global
**Encoder → Low latency** setting must be enabled for low-latency encoding.

## Video and recovery

GameStream forces `video.cursor: remote` for the active session on every platform,
until Moonlight supports explicit local-cursor selection. Captures that support
cursor inclusion embed it in the video. The saved configuration is unchanged;
other protocols restore the target's configured cursor mode. Windows screens automatically
prefer [WGC](windows-wgc.md), including virtual screens, with DXGI fallback
when WGC cannot run; existing explicit backend settings remain supported.

Desktop sources supporting output scaling use negotiated resolution/FPS/bitrate.
Capture cards, USB iPhone video and direct compressed sources retain their source
size; match the client resolution/aspect when its decoder or pointer mapping
requires it. Capture-mode selection remains independent of output negotiation.

On macOS and Windows, `screen:virtual` without fixed dimensions in `video.mode`
creates the desktop at the negotiated client resolution. Target `@FPS` is a
ceiling for the negotiated refresh and capture rate: a 30 FPS client with `@60`
uses 30 Hz, and a 60 FPS client with `@30` uses 30 Hz. Without a ceiling, 30/60
FPS clients select 30/60 Hz. Fixed dimensions still follow the bounded client
refresh rate. See [macOS virtual desktop setup](capture.md#macos-virtual-desktop)
and [Windows virtual desktop setup](windows-virtual-display.md).
The virtual screen becomes primary and physical screens are disabled for the
remote session, then restored on disconnect. Ordinary physical screen capture
only scales output; it never selects a nearby physical display mode.

Compatible encoded frames pass through without transcoding, retaining source
bitrate and ordered prediction references. Raw/MJPEG or incompatible formats
need an encoder. AirPlay uses a separate [compatibility path](iphone-airplay.md#moonlight-viewing);
CoreDevice has its own [native/USB policies](iphone-coredevice.md#web-and-gamestream).
Absolute input compensates for known video padding; the host cannot force the
client's local window geometry or decoder selection.

Match Moonlight's requested frame rate to the source. Capture cards can also
use integer divisions such as 60 to 30 FPS. Compressed passthrough retains the
source bitrate and needs regular keyframes for recovery.

`pacing_mbps` limits outgoing UDP bursts. At 0, AnyKVM uses twice the
negotiated encoder bitrate after reserving protocol overhead. Set a positive
Mbps ceiling for a constrained connection.

## Audio and input

For an RDP Target, AnyKVM prefers the `gamestream.gamepad` dynamic virtual
channel when the Target advertises controller support. This channel provides
16 controller slots, 32-bit button flags, 8-bit triggers, signed 16-bit sticks
and two-motor vibration. See [independent RDP feature channels](rdp-extensions.md).

If that channel lacks controller support, a GameStream session automatically
redirects controller slot 0 as a wired Xbox 360 controller through the
standard RDP USB channel (`URBDRC`). This requires the target's Windows RDP
policy [Do not allow supported Plug and Play device redirection](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-admx-terminalserver#ts_client_pnp)
to be Disabled (`fDisablePNPRedir=0`). The USB controller provides buttons,
triggers, sticks and two vibration motors. Moonlight must enable haptics and
negotiate encrypted v2 control for vibration feedback. Controller forwarding
is independent of AVC420 and HEVC passthrough.

Decoded RemoteFX pictures follow the effective Target cursor policy.
GameStream's session-only `remote` override uses the same compositor as other
decoded RemoteFX consumers. Standard RDP pointer shapes, hotspots, cache entries
and visibility are applied to a retained clean desktop. Pointer movement redraws
a static desktop without trails. No host cursor is substituted.

With **GPU preprocessing** enabled on Windows, classic RemoteFX and Progressive
tile entropy decoding and inverse DWT stay on the CPU. Signed Y/Cb/Cr planes upload directly to GPU
textures; pixel conversion and cursor AlphaBlend run on D3D11. Separate leased
shared textures feed the existing native texture encoder on the same adapter.
This path performs no CPU RGB desktop assembly or desktop readback. Cursor
hotspots, cached shapes, visibility, alpha and classic AND/XOR behavior remain
the same. Disabling the option retains CPU composition; reconnect to apply.

ClearCodec residuals, bands, glyph/bar caches and raw, NSCodec and RLEX
subcodecs decode on the CPU and upload rectangle pixels to the same compositor.
ClearCodec and Progressive can update the same surface without switching away
from GPU composition. The source retains its Progressive-capable advertisement
without THINCLIENT; actual received codec IDs are logged separately from
capability negotiation.

GPU canvas copies and cache restores sample integer texels into the destination
render target. In a graphics frame, Surface copies read the previous completed
image into the current RGB target. VS-generated rectangles position tiles and
copies while the Surface viewport remains bound. A D16 depth buffer records
coverage; changed tiles can replace copies, and one fullscreen triangle fills
only untouched pixels from the previous image. Copy-to-Copy dependencies within
one frame are intentionally ignored. Saving a canvas region into an independent
cache remains a GPU texture copy. Encoder snapshots sample the completed clean
canvas into a leased output texture before cursor composition.

AVC and HEVC retain their existing forwarding paths and capability declarations;
they do not use this local cursor compositor. The existing optional
`gamestream.cursor` request controls upstream inclusion. Upstream-confirmed
inclusion suppresses local drawing to avoid a duplicate cursor.

Unplug, disconnect and Target changes release controller state. A Target without
the receiver keeps video, audio and keyboard/mouse access. Local OS injection
and other HID backends need their own gamepad implementation; this change does
not install a local virtual-controller driver.

Audio follows the [target configuration](configuration.md#local-desktop-example).
RDP sources can supply raw 48 kHz stereo Opus directly. If the packet duration
matches the negotiated 5/10/20 ms interval, AnyKVM preserves the encoded bytes
and generates GameStream RTP, encryption and FEC framing without decoding or
re-encoding. Equal-sized groups receive FEC; varying packet lengths are sent
without parity for that group. Other packet durations or a non-unity source
gain use PCM decoding followed by the normal GameStream encoder. Surround and
private multistream configurations are unsupported.
Disabled or absent source audio creates neither an encoder nor synthetic
silence. Compatible encoded audio needs no local encoder. Missing codec
support on a path requiring conversion leaves video/input usable; see
[Opus dependencies](build.md#native-and-optional-codecs).

Input supports keyboard, relative/absolute movement, three buttons and vertical
wheel, releasing held state on disconnect. Unicode text injection and clipboard
are unsupported. Client OS is detected only where evidence exists; device names
and IP addresses are not OS identifiers. Assign an OS to a paired certificate
using `gamestream.client_os`, keyed by its SHA-256 `client_cert` fingerprint from
the launch log. Values are darwin, macos, windows, linux, android, ios or unknown.
Assignments override User-Agent detection, do not authorize an unpaired client
and select the client keyboard convention.

The shared top-level `auto_shortcut_mapping` defaults to true and is shown in
Web settings Preferences. Each service retains its own mapping implementation. On Windows/Linux hosts, identified Darwin/macOS/iOS clients map raw
Cmd+C/X/V/A/Z/F/W/equals-plus/minus to Ctrl chords. This is exactly RDP's existing
shortcut whitelist, with the opposite direction because Moonlight sends raw Cmd
keys rather than the Ctrl conversion performed by Mac RDP clients. Shift is
preserved, including Cmd+Shift+Z. Native Ctrl shortcuts, mixed Ctrl/Option chords
and other Cmd keys remain native. macOS hosts do not apply this conversion.
Set the option to false and restart/reconnect to disable it. Client policy is
fixed for each launch/resume; held physical and injected keys are cleaned up at
disconnect.

Moonlight and the Web target picker use the capture source's platform for cover
art. Unknown platforms get a generic cover.

GameStream covers are portrait 600x800 PNGs with the target name embedded below
the platform logo. Names wrap and shrink to fit; Windows uses system font linking
for Unicode names. These dimensions avoid Moonlight iPad's placeholder-image
detection. The cover-v2 migration changes application IDs once so existing clients
download the new covers; target names, host identity and pairing stay unchanged.
Return to the host list and reopen it if the client still shows an older app list.
Client shortcuts to the old application ID may need to be recreated.
