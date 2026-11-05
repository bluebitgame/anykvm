# Experimental AirPlay capture

AnyKVM receives iPhone/iPad Screen Mirroring, companion audio and legacy-paired
standalone audio in process. Ordinary MP4/HLS URL playback uses the Web viewer.

## Configuration

Add an AirPlay target and enable the desired viewer listener:

```yaml
web:
  http: ":8088"
targets:
  - name: iPhone AirPlay
    video:
      source: airplay:AnyKVM-AirPlay
      mode: "1920x1080@60"
    airplay:
      addr: ":7100"
      interface: ""
    audio:
      source: auto
```

`airplay` advertises `AnyKVM`; `airplay:NAME` sets the receiver name, not a sender
selector. Names must contain 1–63 UTF-8 bytes. The control port defaults to 7000;
7100 avoids the usual macOS AirPlay Receiver port. `interface` can select an
active multicast interface such as `en0`; it must match the bind address.
Multiple receivers need distinct names and ports.

`video.mode` requests a display size and FPS cap in `/info`; the sender chooses
actual dimensions, aspect, bitrate and cadence. Empty dimensions request
1920x1080. Changing the request requires restarting capture and reconnecting
Screen Mirroring. No fixed sender Mbps limit or sender IDR request is implemented.

`audio.source: auto` follows AirPlay audio; an empty string disables it and an
explicit device selects external audio. AirPlay provides no keyboard/mouse
backend. Configure a supported external HID device only if input is needed.

Discovery publishes `_airplay._tcp` and `_raop._tcp`, using system Bonjour on
macOS and Go mDNS elsewhere. Allow local multicast UDP 5353, the configured TCP
control port, an ephemeral TCP video port and ephemeral UDP timing/audio ports.
Automatic selection excludes VPN tunnels; an explicit interface overrides it.

## Browser viewing

1. Start AnyKVM with the configuration above. Put the phone and server on the same LAN.
2. In Control Center → Screen Mirroring, select **AnyKVM-AirPlay**.
3. Open `http://localhost:8088/?codec=h264`. Click the speaker control if the
   browser blocks autoplay.

H.264 passthrough needs WebCodecs on localhost or HTTPS. Plain LAN HTTP
normally falls back to JPEG. macOS supplies a native decoder for this path;
other platforms require the optional FFmpeg build. Changing viewer codecs can
require reconnecting the sender. See [Web diagnostics](viewing.md#buffering-and-diagnostics).

## Moonlight viewing

Keep the AirPlay target above, enable the GameStream listener and follow
[GameStream pairing](gamestream.md#pairing-and-access). Select the AirPlay receiver
on the phone and launch **iPhone AirPlay** in Moonlight, starting with H.264 /
1080p / 60 FPS. Close other viewers to avoid competing takeovers.

Moonlight uses the host encoder, so set the output bitrate in the client.
Launch the viewer promptly after starting mirroring. Disconnecting the viewer
ends the phone session. The receiver stays available for a new connection.

## Ordinary media URL/HLS playback

Open the Web viewer for progressive MP4 or HLS playback. Playback, seeking and
volume controls depend on the sender and browser. Click the viewer if autoplay
is blocked. URL playback works without FFmpeg. VNC, RDP and Moonlight support
screen mirroring only. Protected media, photos and advertisement transitions
are unsupported.

## Audio, dependencies and limits

- Use a trusted LAN. The receiver accepts senders without a PIN or allowlist.
  Web and VNC passwords apply to viewers only.
- Mirroring supports H.264 with legacy pairing. HEVC mirroring, HomeKit/PIN
  pairing, buffered AirPlay 2 audio and older ANNOUNCE/SDP audio are unsupported.
- Keep a viewer connected for audio. Companion AAC-ELD and standalone ALAC
  are supported. Web uses AAC-ELD or PCM, RDP uses PCM and Moonlight uses Opus.
- macOS uses system codecs for decoded media. Other hosts need a CGO build
  with [FFmpeg 9 libraries](build.md#ffmpeg-libraries-and-packaging) for
  decoded output. The receiver requires little-endian amd64 or arm64.
