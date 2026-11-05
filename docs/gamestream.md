# Experimental GameStream / Moonlight access

Use Moonlight to pair with AnyKVM and launch a configured target. One viewer
controls capture at a time. Connecting through Web, VNC or RDP takes over the
session. GameStream requires a CGO build.

## Pairing and access

Add the GameStream listener to a
[configured target setup](configuration.md#local-desktop-example):

```yaml
gamestream:
  addr: ":47989"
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
again. `gamestream.state` selects another file, with explicit relative paths
resolved from the working directory. VNC/Web passwords do not grant access.
Target names must be unique/nonempty; renaming changes their stable app IDs.

## Ports and codecs

Default TCP ports are 47989 (HTTP), 47984 (HTTPS) and 48010 (RTSP). UDP ports are
47998 (video), 47999 (control) and 48000 (audio). A custom HTTP base port uses
HTTPS -5, RTSP +21, and UDP +9/+10/+11. Avoid port conflicts with other servers
and the Web listener. Other AnyKVM services may remain enabled.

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
HDR/Main10, surround audio and gamepads are unsupported.

For native macOS H.264, `profile` accepts `constrained_baseline` (default),
`baseline`, `main` or `high`. Both `gamestream.lowdelay` and the global
**Encoder → Low latency** setting must be enabled for low-latency encoding.

## Video and recovery

Desktop sources supporting output scaling use negotiated resolution/FPS/bitrate.
Capture cards, USB iPhone video and direct compressed sources retain their source
size; match the client resolution/aspect when its decoder or pointer mapping
requires it. Capture-mode selection remains independent of output negotiation.

On macOS, `screen:virtual` without fixed dimensions in `video.mode` creates the
desktop at the negotiated client resolution and refresh rate. An explicit
`@FPS` in the mode takes priority for desktop refresh and caps capture FPS.
See [virtual desktop setup](capture.md#macos-virtual-desktop).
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

Audio follows the [target configuration](configuration.md#local-desktop-example).
Disabled or absent source audio creates neither an encoder nor synthetic
silence. Missing Opus support leaves video/input usable; see
[Opus dependencies](build.md#native-and-optional-codecs).

Input supports keyboard, relative/absolute movement, three buttons and vertical
wheel, releasing held state on disconnect. Unicode text injection and clipboard
are unsupported. Client OS is detected only where evidence exists; device names
and IP addresses are not OS identifiers. Assign an OS to a paired certificate
using `gamestream.client_os`, keyed by its SHA-256 `client_cert` fingerprint from
the launch log. Values are darwin, macos, windows, linux, android, ios or unknown.
Assignments override User-Agent detection, do not authorize an unpaired client
and do not remap shortcuts by default.

Moonlight and the Web target picker use the capture source's platform for cover
art. Unknown platforms get a generic cover.
