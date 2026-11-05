# Direct iPhone capture and input

AnyKVM supports two explicit USB video paths:

- `coredevice[:UDID]`: phone-native DisplayService HEVC
  over a CoreDevice tunnel, with Universal HID input.
- `ios-usb[:name-substring]`: macOS AVFoundation USB capture, optionally combined
  with standalone CoreDevice HID. Video uses the host's native media backend.

Select the USB backend explicitly. Both work without installing an app on the phone.

## Requirements and configuration

Unlock the phone, trust the host, enable Developer Mode and mount a compatible
Developer Disk Image, for example through Xcode. AnyKVM does not download or
mount developer images. DisplayService and supported Universal HID services must
be published by the device's OS/DDI. iOS 17.4 is the minimum for the USB tunnel
proxy, not a guarantee that these developer services are available.

Add a target to a configuration with the desired viewer listeners:

```yaml
targets:
  - name: iPhone
    video:
      source: coredevice
    coredevice:
      timeout: 60s
    hid:
      device: auto
      mouse_mode: absolute
    audio:
      source: auto
```

`coredevice.timeout` defaults to 60 seconds. With several phones, use
`coredevice:<UDID>`; `anykvm -list-devices -list-ios` lists selectors.
`hid.device: auto` uses source input; an empty string disables it. Other explicit
HID selectors are rejected for direct CoreDevice video. `audio.source: auto`
uses phone audio; general audio selection follows the
[configuration guide](configuration.md#local-desktop-example).

macOS/Linux can create a kernel tunnel through trusted USB CoreDeviceProxy.
Creating the interface requires root on macOS or network administration
privileges on Linux, where `ip` must be installed. To use an existing reachable
kernel tunnel instead, set `coredevice.rsd` inside that target to its RSD
endpoint, for example `'[fd00::2]:58783'`, using the tunnel's actual address/port.
Windows requires an existing tunnel via
`rsd`. TCP-only userspace proxies cannot deliver inbound RTP UDP. AnyKVM closes
only tunnels it created. See [build setup](build.md)
before building; run `sudo anykvm -config /absolute/path/to/config.yaml` on macOS
when automatic tunnel creation is needed.

## AVFoundation video with standalone CoreDevice input

On macOS, explicitly select USB video and CoreDevice HID:

```yaml
targets:
  - name: iPhone USB
    video:
      source: ios-usb
      mode: '@30'
    hid:
      device: coredevice
      mouse_mode: absolute
    coredevice:
      timeout: 60s
    audio:
      source: auto
```

Use the same trust, Developer Mode, DDI and tunnel setup as above. Input
requires a Universal HID service with a `mainTouchscreen` surface.

With several phones, pair `ios-usb:<name-substring>` with `coredevice:<UDID>`
for the same device. USB video follows app rotation and uses the source
dimensions. Landscape touch mapping requires the device to report orientation.

## Web and GameStream

For DisplayService, use `?codec=hevc` for native HEVC. Native H.264 is
unsupported. `?codec=jpeg` needs the optional FFmpeg HEVC decoder; see
[media setup](build.md#native-and-optional-codecs). Native passthrough loads no
host decoder. DisplayService does not produce AV1.

[Web viewing requirements](viewing.md#browser-access) apply. Web rotates portrait
DisplayService buffers to match interface orientation,
mapping input back into encoded coordinates; landscape buffers are not rotated
again. Geometry/orientation changes release held input. AVFoundation video is
already upright and is not rotated again.

Follow [GameStream setup and pairing](gamestream.md#pairing-and-access).
Use HEVC for DisplayService, or a supported host codec
for USB video. Start at 30 FPS and match Moonlight's custom resolution to the
logged source dimensions when required by its decoder or pointer mapping.

GameStream does not apply Web presentation rotation to DisplayService video;
input uses encoded-picture axes. Select the USB hybrid for AVFoundation's upright
video. GameStream size/bitrate/FPS settings do not configure the phone's native
encoder. Host `gamestream.lowdelay` applies only to host encoding. Direct-stream
recovery requests fresh native video and uses bounded capture restarts if no
recovery frame arrives. Do not start a second DisplayService stream on the phone.

The last connecting viewer protocol takes control. Close Web before launching
Moonlight, or its reconnection can repeatedly take ownership. Use the shared
[Web diagnostics](viewing.md#buffering-and-diagnostics) for queues and recovery.

## Audio and input limits

`ios-usb` captures decoded 48 kHz stereo S16LE PCM through the same AVFoundation
session, if the USB device exposes an audio port. It does not open a microphone
or provide compressed AAC passthrough.

DisplayService provides 48 kHz stereo AAC-ELD when the phone exposes audio.
Web receives AAC or PCM depending on browser support. GameStream uses Opus.

Input supports one-finger touch and drag, wheel-to-swipe and keyboard events.
Right/middle buttons, system buttons, multitouch, Unicode text injection and
clipboard are unsupported. For startup errors such as 9021, check the device's reported error for
iOS version and developer-service requirements.
