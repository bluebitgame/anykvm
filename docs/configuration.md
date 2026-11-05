# Configuration and settings

AnyKVM reads capture targets, input backends and network services from YAML.
Use the [quick start](../README.md#quick-start) to build and run it.

## Configuration files and device discovery

Running `anykvm` without `-config` creates `config.yaml` beside the executable
if absent, with Web on `127.0.0.1:8080` and other services disabled. The working
directory does not change this default configuration location.

To generate or select a configuration explicitly:

```sh
anykvm -gen-config /path/to/config.yaml
anykvm -list-devices
anykvm -list-devices -list-ios
anykvm -config /path/to/config.yaml
```

`-gen-config` writes a reference from the same defaults as first startup, without
starting services. An explicitly selected configuration must already exist.
`-list-ios` includes macOS USB iPhone/iPad devices. Edit YAML and restart, or use
the Web settings editor described below.

## Local desktop example

```yaml
web:
  http: "127.0.0.1:8080"
  https: ""
vnc:
  addr: ""
rdp:
  addr: ""
gamestream:
  addr: ""
hotkey_mod: ctrl+alt
targets:
  - name: Desktop
    video:
      source: screen:0
      mode: "@30"
      cursor: client
    audio:
      source: auto
    hid:
      device: auto
      mouse_mode: absolute
```

Listener options live under `web`, `vnc`, `rdp` and `gamestream`; an empty address
disables that listener. `targets` defines controlled endpoints. Use
`video.source` for capture and `hid.device` for input. One controlling viewer
session owns the active target at a time.

`audio.source: auto` uses source audio when available, or platform-default audio
for local screens. An explicit audio device overrides it; an empty string
disables audio. `hid.device: auto` uses source input or local screen input where
supported; an empty string disables input. VNC/RDP/ARD and Android capture use
their own input session whenever input is enabled, even with an external HID
selector. External HID backends are used for sources without their own input,
such as capture cards and AirPlay. The USB/CoreDevice hybrid has its own setup.

[Capture setup](capture.md) defines `video.mode`, cursor behavior, audio and
platform permissions.

For other sources, see [VNC/RTSP/RDP](network-sources.md), [ARD](ard-client.md),
[Android](android.md), [iPhone USB/CoreDevice](iphone-coredevice.md) and
[AirPlay](iphone-airplay.md).
Viewer-specific options are covered in [Web/VNC/local viewing](viewing.md),
[RDP](rdp-server.md) and [GameStream](gamestream.md).

## Authentication and TLS

Set `web.username`/`web.password` for viewer authentication, `vnc.password` for
VNC, and a separate `rdp.username`/`rdp.password` for RDP. Top-level
`tls_cert`/`tls_key` are shared by HTTPS/VNC TLS/RDP; local certificates are
generated when absent. GameStream uses certificate pairing.

Keep configurations containing secrets private. **General → Security → Require
TLS 1.3** (`force_tls13`) is enabled by default for encrypted network connections.
Disable it and restart to allow TLS 1.2 for older peers. Plaintext listeners and
paired iOS USB services use their own transport settings.

## Web settings editor

Set `admin_password` and sign in to `/settings/` as `admin`. Viewer credentials
are separate. The editor shows when each change takes effect.

Under **General → Encoder**, reconnect after changing session settings:

- **Low latency** (`low_latency_encoding`, on by default) tunes live video
  encoding. If macOS reports H.264 error `-12902`, turn it off and reconnect.
  GameStream also has its own `lowdelay` switch.
- **YUV444** (`yuv444`) allows 8-bit 4:4:4 with compatible clients and encoders.
  For HEVC444, also enable HEVC in the RDP or GameStream settings.
- **GPU preprocessing** (`cpu_gpu_preprocessing`) uses compatible GPU capture
  to prepare changed regions for CPU encoders.
- **GPU JPEG** (`gpu_jpeg_encoding`) enables JPEG encoding on supported Windows
  D3D11 and Linux Vulkan devices.
- **GPU RemoteFX Progressive** (`gpu_progressive_encoding`) enables GPU
  encoding for RDP on supported Metal, D3D11 and Vulkan devices. It accepts
  BGRA input. **RemoteFX Reduce-Extrapolate** (`gpu_progressive_reduce_extrapolate`)
  changes the GPU encoding mode for client compatibility. These GPU and YUV444
  options are off by default.

Under **Behaviour** on macOS, **Reuse virtual display** retains a display for
reconnects. **Reduce transparency while screen is in use** temporarily applies
the macOS accessibility preference during screen capture. Both are off by
default. After a forced exit, restore the preference in **System Settings →
Accessibility → Display** if needed. See [virtual desktops](capture.md#macos-virtual-desktop).

For service-specific settings, see [Web and VNC](viewing.md), [RDP](rdp-server.md)
or [GameStream](gamestream.md). For `hid:<server-serial-port>` wiring and the
required relative mouse mode for PS/2, see the [Pico guide](../firmware/pico-common/README.md).
