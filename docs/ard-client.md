# Experimental ARD capture client

`video.source: ard://host[:port]` connects to Mac Screen Sharing as a capture
source with remote keyboard/mouse input.
Its High Performance path receives single-picture HEVC and decodes it to BGRA.

## Configuration

Add this target to a configuration with the desired VNC, Web, GameStream or RDP
listeners, then run `anykvm -config /path/to/config.yaml`:

```yaml
targets:
  - name: Remote Mac
    video:
      source: ard://mac.example:5900
      mode: "@60"
    ard:
      username: mac-account
      password_env: ANYKVM_MAC_PASSWORD
      codec: hevc
      display_mode: mirror
      timeout: 10s
      fallback: deny
```

The default port is 5900; bracket IPv6 addresses. The URI accepts only a host
and port. Put credentials in `ard.username` and either `password_env` or
`password`. Environment passwords are read on every open. Each credential is
limited to 63 UTF-8 bytes without NUL. Configurations containing passwords are
saved with private Unix permissions.

The Web settings Target editor exposes Username and Password after Source and
Mode. Stored passwords stay masked; an unchanged or empty password field keeps
the saved value. Save & Apply updates credentials for subsequent upstream
connections without restarting the service or closing an authenticated session.

- `codec: auto` (default) and `hevc` select experimental HEVC. High Performance
  H.264 is not implemented: `h264` fails with `fallback: deny`, while
  `fallback: vnc` starts an ordinary RFB session directly.
- `display_mode: mirror` is the default. Private displays are unsupported.
  Requested dimensions do not resize the remote mirror desktop; `@60` requests
  an update cap, while delivered geometry and cadence follow the remote source.
- `timeout` defaults to 10 seconds and bounds startup through the first picture.
- `fallback: deny` is the default. `vnc` permits a new ordinary RFB connection
  when initial High Performance negotiation is unsupported or times out.
  Authentication failure, private-display requests and active-session failures
  never trigger fallback. The fallback pixel/input transport is plaintext.

The HEVC path uses the optional FFmpeg software decoder. Follow
[FFmpeg build/runtime setup](build.md#native-and-optional-codecs).

## Supported behavior and limits

ARD audio forwarding is unsupported. Damaged video can require a new keyframe
before playback resumes. Encoded downstream passthrough is unavailable.

Input supports VNC keysyms, absolute/relative movement, three buttons and vertical
wheel. Generic RFB cursor shapes can reach VNC/RDP output; Apple cached alpha
cursors, remote cursor position and Web/GameStream cursor-shape transport remain pending.
Closing releases held input and all workers; reopening creates fresh session
state. An idle desktop is distinguished from a terminated stream.

Only one physical display and complete pictures up to 8,912,896 luma samples are
supported. Compound/tiled HEVC, private displays, High Performance H.264 and
hardware decode are unsupported. HEVC 4:4:4 compatibility remains unverified.
