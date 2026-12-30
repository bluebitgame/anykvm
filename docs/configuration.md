# Configuration and settings

AnyKVM reads capture targets, input backends and network services from YAML.
Use the [quick start](../README.md#quick-start) to build and run it.

## Configuration files and device discovery

Running `anykvm` without `-config` creates its default configuration if absent,
with Web on `127.0.0.1:8080` and other services disabled. Linux console and
AppImage launches use `${XDG_CONFIG_HOME:-$HOME/.config}/anykvm/config.yaml`.
Windows and macOS console launches use `config.yaml` beside the executable;
the macOS app uses its application support directory. The working directory
does not change the default configuration location.

On Linux, generated certificates default to
`${XDG_DATA_HOME:-$HOME/.local/share}/anykvm/tls/`, pairing data to
`${XDG_DATA_HOME:-$HOME/.local/share}/anykvm/state.json`, and logs to
`${XDG_STATE_HOME:-$HOME/.local/state}/anykvm/logs/anykvm.log`.
Relative XDG environment values are ignored. AppImage portable mode is supported;
see [AppImage packaging](build.md#linux-appimage-packaging). Explicit paths take
priority; relative explicit paths resolve from the working directory. Existing
files beside the executable are not migrated automatically. Move them into the
new locations, or retain them with `-config`, `tls_cert`, `tls_key` and
`gamestream.state` as appropriate.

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

**General / Preferences / Display name** sets the shared top-level `name` for
services that display a server name. For example, `name: "Office KVM"` names
GameStream, the VNC desktop, Web viewer headings/metadata, the RDP server
descriptor and AirPlay receivers. Empty uses `AnyKVM`; leading/trailing spaces
are ignored. Use at most 63 UTF-8 bytes without control characters. Apply and
restart after changing it. Target names and app IDs are independent.

An explicit shared name overrides AirPlay receiver names in runtime Target
selectors. Clearing it restores each saved `airplay[:receiver-name]` selector.

Preferences offers **Reduce visual effects** on macOS and Windows, using the
shared YAML key `reduce_visual_effects` (default false). macOS enables Reduce
transparency while capturing a screen and supports live changes. Windows
disables transparency and reduces animations and supported system shadows, applying changes to new
screen capture connections, including virtual displays. The former macOS
`reduce_transparency` key is removed and rejected; use the shared key explicitly.

The file-only debug setting `debug_trust_copy` defaults to false. Only when it
and `reduce_visual_effects` are both true may complete Copy tiles bypass pixel
comparison. With it off, Copy and Fill remain enabled and Copy residuals are
validated normally. Restart to apply file changes. Web editors do not expose
or change this setting; ordinary Web saves preserve its file-owned value.

Windows also offers **Disable ClearType**, using
`disable_cleartype` (default false, new connections). ClearType uses standard grayscale
smoothing instead; an already-disabled smoothing preference stays disabled.
Animation reduction covers Windows window, client area, menu, list scrolling,
selection and tooltip effects. Shadow reduction uses SPI_SETDROPSHADOW for
supported system shadows; DWM and application-drawn shadows may remain.
Applications may draw their own effects.
The final capture closes and restores the previous temporary session settings;
preferences changed independently during capture are preserved. Animation and
font changes use temporary session APIs. Transparency temporarily updates the
desktop user's `EnableTransparency` registry value, restoring its previous
value or absence on release. Other platforms ignore these options.

```yaml
name: "AnyKVM"
web:
  http: "127.0.0.1:8080"
  https: ""
  allowed_subnets: [] # Empty permits all source networks; passwords still apply.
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

By default, **Targets → Video → Source** uses [`screen`](capture.md#automatic-display-selection-screen).
AnyKVM prefers an active physical display and automatically falls back to a
virtual desktop when no physical display is active and the host supports virtual
displays. Select `screen:0`, `screen:virtual`, or a camera/capture card
explicitly to pin a specific source.

Listener options live under `web`, `vnc`, `rdp` and `gamestream`; an empty address
disables that listener. `targets` defines controlled endpoints. Use
`video.source` for capture and `hid.device` for input. One controlling viewer
session owns the active target at a time.

Target Mouse Mode offers `auto`, `absolute`, and `relative`. Empty values and
new Targets default to `absolute`. Select `auto` explicitly to follow the
client's input type; a forced mode takes precedence, with absolute fallback
when an RDP source cannot receive relative movement. Moonlight touchscreen
positions stay absolute under Auto or Absolute; physical mice can independently
send relative deltas. See [GameStream pointer input](gamestream.md#pointer-input).

VNC and RDP each have an integer `default_target` (default `0`). `0` keeps the current
Target; `1` selects the first Target, `2` the second, and so on, matching the
Target-switch keyboard shortcut numbers.
Set it independently under `vnc` or `rdp`, or use **Services
→ Default Target** in Web settings. The dropdown shows **Current** and Target
names, while configuration stores only the number. Negative or out-of-range
values are rejected.
Save and apply changes in Web settings; they take effect on the next connection
without restarting the service or switching the active session. Each new VNC/RDP connection selects its
service's default, including reconnects after switching targets. Web connections
without a target name and GameStream launches without an `appid` use the
current target. GameStream resume
retains the existing session's target. Target order and switching shortcuts stay
the same. For example, `rdp: {addr: ':3390', default_target: 1}` starts RDP on the
first configured target.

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
  Native NVIDIA encoding uses infinite GOP in this mode, avoiding periodic
  full-frame IDRs under a small CBR buffer. Startup and requested recovery
  frames still force IDR with the required headers. With low latency disabled,
  NVIDIA encoding retains its two-second GOP.
- **YUV444** (`yuv444`) allows 8-bit 4:4:4 with compatible clients and encoders.
  For HEVC444, also enable HEVC in the RDP or GameStream settings.
- **GPU preprocessing** (`cpu_gpu_preprocessing`) uses compatible GPU capture
  to prepare changed regions for CPU encoders. On Windows, classic RemoteFX
  and Progressive sources also upload CPU-decoded signed Y/Cb/Cr tiles directly
  to D3D11 textures. ClearCodec uploads decoded rectangle pixels to the same
  compositor. Mixed updates rasterize the desktop and blend the remote cursor on GPU.
  Canvas copies sample the previous completed frame; cache restores use sampled
  GPU draws. D16 depth coverage preserves changed pixels while one final draw
  fills untouched regions. Independent cache snapshots retain GPU texture copies.
  GameStream and local RDP video encoders consume leased shared textures
  without a CPU desktop readback. Reconnect to apply; disabled or unsupported
  composition uses the existing CPU path. AVC/HEVC passthrough is unchanged.
- **GPU JPEG** (`gpu_jpeg_encoding`) enables JPEG encoding on supported Windows
  D3D11 and Linux Vulkan devices.
- **GPU RemoteFX Progressive** (`gpu_progressive_encoding`) enables GPU
  encoding for RDP on supported Metal, D3D11 and Vulkan devices. It accepts
  BGRA input. **RemoteFX Reduce-Extrapolate** (`gpu_progressive_reduce_extrapolate`)
  changes the GPU encoding mode for client compatibility. These GPU and YUV444
  options are off by default.

Under **Preferences** on macOS, **Reuse virtual display** retains a display for
reconnects. **Reduce visual effects** temporarily applies
the macOS accessibility preference during screen capture. Both are off by
default. After a forced exit, restore the preference in **System Settings →
Accessibility → Display** if needed. See [virtual desktops](capture.md#macos-virtual-desktop).

For service-specific settings, see [Web and VNC](viewing.md), [RDP](rdp-server.md)
or [GameStream](gamestream.md). For `hid:<server-serial-port>` wiring and the
required relative mouse mode for PS/2, see the [Pico guide](../firmware/pico-common/README.md).

### External Web access and subnet restrictions

In Settings > Services > Web, set HTTPS to `:8443` to listen on all interfaces,
or use an explicit interface address. Changing listener addresses requires a
service restart. Keep the existing TLS certificate and Web/admin passwords.
The host firewall must allow the selected TCP port for the intended clients.
Listening externally does not configure router port forwarding.

`web.allowed_subnets` is an optional list of IPv4/IPv6 CIDRs. For example:

```yaml
web:
  http: ""
  https: ":8443"
  allowed_subnets:
    - 192.0.2.0/24
    - 127.0.0.0/8
    - ::1/128
```

An empty list allows all source addresses, subject to authentication. A nonempty
list has no implicit loopback exception. The setting applies to pages, assets,
settings, pairing, media and WebSocket upgrades. Only the actual socket peer is
used; forwarding headers cannot bypass the policy. A reverse proxy is therefore
treated as the client. Invalid CIDRs reject configuration saves/startup rather
than silently disabling restrictions. IPv4-mapped socket peers match IPv4 CIDRs;
write IPv4 subnet entries in ordinary IPv4 form.

The form uses a single-line input with comma-separated CIDRs. Save & Apply changes
the policy immediately and disconnects existing WebSockets outside the new list.
Include your management subnet before applying; if locked out, edit the local
configuration file and restart the service. Save alone persists for the next
apply/restart. The Web list does not change the other services' policies.

RDP and VNC have independent `rdp.allowed_subnets` and `vnc.allowed_subnets` lists
with the same IPv4/IPv6 CIDR syntax and empty-list behavior. Their settings use
the same single-line, comma-separated input. Save & Apply updates admission
without restarting either listener, and disconnects excluded connections,
including pending handshakes and RDP UDP transports. Filtering happens before
protocol negotiation and does not replace the existing authentication or TLS.
No implicit loopback exemption applies. GameStream is unaffected.
