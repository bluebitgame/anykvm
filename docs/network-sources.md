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

RTSP and RDP URLs may contain `user:password@host`; percent-encode reserved
credential characters and bracket IPv6 addresses. Explicit credential fields
override URL credentials. `password_env` is resolved on every open and cannot
be combined with `password`. Saved source passwords select private file
permissions and are redacted/retained by the Web configuration editor.

URL credentials are decoded once: `*` can remain literal, `%` must be `%25`,
and `@` must be `%40`. For example, password `abc%*123` becomes
`source: "rdp://user:abc%25*123@desktop.example:3389"`. A password containing
the literal text `%2A` must use `%252A`. Separate credential fields contain
literal values and do not need URL encoding.

## VNC support and Wake-on-LAN

For a remote VNC desktop, use `video.source: vnc://host:5900`. Automatic input
and available source audio share that connection:

```yaml
targets:
  - name: Remote VNC desktop
    video:
      source: vnc://host:5900
    audio:
      source: auto
    hid:
      device: auto
```

Set an upstream password with `vnc://host:5900?password=VALUE`. URL-encode
the value, using `%40` for `@` and `%2B` for `+`. The legacy
`vnc://password@host:5900` form treats the password as literal text.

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
- **RDP viewers:** Compatible RDPGFX updates pass through in the standard build.
  Both endpoints and the local `rdp.codecs` settings must allow the codec.
  Supported formats include AVC420, Progressive, Planar, ClearCodec and
  explicitly enabled HEVC420/HEVC444. With upstream Display Control support,
  a single monitor follows the viewer's resolution, orientation and scale.
- **Other viewers:** Decoded video requires an upstream AVC420 session and
  VideoToolbox on macOS or the optional FFmpeg build on other hosts.
- **Input and audio:** Keyboard, absolute/relative mouse, three buttons, wheel
  and 48 kHz stereo PCM are supported. Upstream clipboard, drives and cursor
  shapes are unsupported.
- **Server compatibility:** The upstream must complete licensing with
  `STATUS_VALID_CLIENT`. Full licensing challenges, legacy bitmap updates and
  AVC444/AVC444v2 are unsupported.
