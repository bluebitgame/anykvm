# Capture, audio and input setup

Use the [configuration and discovery guide](configuration.md) to select each
target's `video.source`, `audio.source` and `hid.device`. The Web mode picker
reads device capabilities. Android setup is covered in the
[Android guide](android.md).

Startup logs show the selected codec and encoder, or `passthrough`.
During remote sessions, `AnyKVM: uplink=… Mbps` reports combined outgoing
traffic every thirty seconds. It excludes other applications and network headers.

## Modes, cursor and input

`video.mode` describes the input, independently of the viewer's output codec:

- Empty: width and height are unspecified (0), scale defaults to 1, retaining
  device/source dimensions and cadence. Explicit width and height take priority;
  otherwise local screen output uses physical dimensions multiplied by scale.
  Local screen framebuffer initialization also uses the discovered physical size.
- `@30`: retain dimensions and request a 30 FPS cap.
- `0.5` / `0.75@30`: scale each physical screen dimension by the decimal factor,
  optionally requesting a frame rate. For local `screen` sources, this uses
  backing pixels rather than logical desktop points and rounds down to even
  dimensions. The physical desktop mode stays unchanged. The factor must be
  positive and the resulting dimensions must be between 2 and 8192 pixels.
  For example, 2880x1800 at `0.5` produces 1440x900. A smaller RDP output request
  may reduce the output further. Scaling does not apply to capture-card or
  compressed network sources.
- `1920x1080@59.94:nv12`: request size, rate and input format.
- `auto` / `auto@30`: follow client size where the source supports it.

Formats include NV12, full-range NV12, YUYV/UYVY, MJPEG and BGRA, depending on
the device. macOS AVFoundation, Windows Media Foundation and Linux V4L2 all
provide mode discovery. Explicit unsupported modes fail rather than silently
substituting another format/rate. Fractional rates retain rational timing.

`video.cursor: client` (default) excludes the local screen cursor and uses
separate cursor rendering where supported; `remote` includes it in screen video.
Capture cards use the RDP client's default cursor. Relative mouse mode hides
that client cursor. Cursors already embedded in HDMI/remote video remain part
of the pixels; GameStream cursor visibility is client-controlled.

`hid.wheel_scale` multiplies scrolling across services: 1=normal, 0=off,
negative=reversed, fractional values accumulate. Screen capture/input permissions
are OS/backend-specific. [RDP display/input](rdp-server.md#video-display-and-flow-control)
and [GameStream source sizing](gamestream.md#video-and-recovery) describe client
geometry and letterboxing.

## macOS local screens

`screen` / `screen:N` requires macOS 12.3 or later and Screen Recording permission
for the executable or launching terminal. Local input also needs Accessibility
permission. VideoToolbox supplies native H.264/HEVC without FFmpeg.

`audio.source: auto` captures system audio on macOS 13 or later, excluding
AnyKVM's own audio. An explicit device overrides it; an empty source disables
sound. Third-party loopback drivers require manual installation and OS routing.

Physical screen capture never changes desktop resolution, refresh rate or DPI.
Requested dimensions scale capture output, preserving aspect ratio with black
borders if needed. Empty mode retains backing pixels, including Retina pixels.
Without `@FPS`, capture follows the display's cadence.

If H.264 initialization fails with `-12902`, AnyKVM retries without low-latency
rate control. You can disable **General → Encoder → Low latency** and reconnect.
Hardware encoding remains required for the native screen video path.

### Automatic display selection (`screen`)

`screen` is the default `video.source` for new targets and omitted sources on
all platforms. Explicit physical selectors (`screen:0`, `screen:1`, ...) capture
only that physical display, and `screen:virtual` always uses a virtual desktop.

```yaml
targets:
  - name: Default
    video:
      source: screen
    hid:
      device: auto
```

When capture starts for a new session with `video.source: screen`, AnyKVM
selects the active physical main display, or the first active physical display
if the main display is virtual. If no physical display is active:

- On macOS (with `CGVirtualDisplay`) and Windows (with the installed AnyKVM
  display driver), AnyKVM falls back to a virtual desktop for that session.
- If the host cannot create a virtual display (for example Linux, Windows
  without the AnyKVM driver, or an unsupported macOS version) or display
  enumeration fails, startup fails with an error instead of falling back.

The selection stays fixed across codec and size changes and resets after
disconnect. On hosts confirmed to have neither an active physical display nor
virtual display support, `screen` is hidden from the discovered video device
list.

Leave `video.mode` empty or use `auto` to let RDP set the virtual fallback
resolution and DPI; on a physical screen RDP scales the video and leaves the
desktop unchanged. Proportional scaling (such as `0.5`) and explicit Windows
`video.backend: dxgi` apply when a physical display is selected and are ignored
during virtual fallback.

## Windows virtual desktop

`video.source: screen:virtual` requires the separately built and installed
AnyKVM display driver. No prebuilt driver is included. A connection makes the
virtual display primary and disables physical outputs; disconnect restores the
saved layout. Windows DPI scaling stays under OS control.

See [driver build, installation and removal](windows-virtual-display.md).

## macOS virtual desktop

`video.source: screen:virtual` creates a remote display in the current login
session. It requires a running WindowServer and Screen Recording/Accessibility
permissions. The private display API may be unavailable on some macOS versions.

```yaml
targets:
  - name: Virtual desktop
    video:
      source: screen:virtual
      mode: ""  # Follow client dimensions.
    hid:
      device: auto
    audio:
      source: auto
```

With empty, `@FPS` or `auto[@FPS]` mode, RDP follows client resolution and DPI;
GameStream follows client resolution and refresh rate. An explicit `@FPS`
overrides refresh and caps capture cadence. A fixed mode such as `2560x1440@60`
keeps that resolution. Without client geometry, the default is 1920x1080 at 60 Hz.
Proportional modes such as `0.5` are unsupported for virtual displays.

Supported dimensions are 2..8192 pixels and refresh rates up to 240 Hz, subject
to OS support. macOS selects 1x or 2x density from client DPI; 2x requires even
pixel dimensions. Requests below 1080 rows use 1x. Output uses backing pixels.

Physical screens go dark during the remote session by default. Enable
**Preferences → Mirror virtual display** or top-level
`mirror_virtual_display: true` to keep physical screens on and mirror the
primary virtual display onto them instead (applies to new connections after
saving and applying). Disconnect and target switch restore available physical
displays and release the virtual display automatically. When no physical
display is available (headless hosts, unplugged monitors, or a closed laptop
lid with no external display), AnyKVM retains the virtual display across
disconnect for reconnect and automatically restores and releases it once a
physical display connects. Retained displays are also released on program exit
or when the last virtual target is removed. Only one target can use the display
at a time. If a laptop lid is closed, restoring the built-in display may wait
until the lid opens. Check restoration errors in the log if physical outputs do
not return. Forced termination may rely on OS display recovery.

## Windows screens and audio

`screen` / `screen:N` captures attached desktop outputs. Native NVENC/AMF/QSV
encoding requires a compatible GPU and driver. Desktop JPEG can use D3D11 with
CPU fallback; `ANYKVM_WINDOWS_GPU_JPEG=0` disables that path. Local input uses
Windows input injection. Windows Graphics Capture is unsupported.

For physical-console access including the Windows login desktop, install the
[Windows service](service.md#windows). Its SYSTEM worker follows the active
physical console session and restarts on input-desktop transitions.

On Intel HD Graphics 2000/3000-class hardware, H.264 requires a matching Intel
driver and a D3D11-compatible Media SDK 1.x runtime. Use the installed driver
runtime, place its complete directory under `runtime/MediaSDK` beside
`anykvm.exe`, or set `ANYKVM_QSV_RUNTIME_DLL` to an absolute local DLL path.
Start at 1280×720, 30 FPS, 8-bit 4:2:0. Check the startup log for the selected
encoder if the session fails.

`audio.source: auto` uses WASAPI system-audio loopback. Use `wasapi` for the
current playback device, `wasapi:<name>` for a named output, or
`wasapi:id:<endpoint ID>` for an exact endpoint. The default follows output
changes. No playback produces no audio packets. Microphone and capture-card
inputs are selected separately through Media Foundation.

See [codec dependencies](build.md#native-and-optional-codecs).

## Capture cards and cameras

Generate a local configuration with `anykvm -gen-config /path/to/config.yaml`
and replace its `targets` block, using the actual device/mode from discovery:

```yaml
targets:
  - name: Capture card
    video:
      source: /dev/video0
      mode: "1920x1080@60:nv12"
      cursor: client
    audio:
      source: ""
    hid:
      device: ""
```

This source is a Linux example. On Windows, use the device name or numeric index,
such as `"0"`; on macOS, use the AVFoundation device name. Keep audio/input
disabled until the card's separate audio input and external target's HID backend
are selected. Input resolution/format is separate from the output codec.
The generated Web listener is sufficient for viewing; enable [RDP](rdp-server.md)
or [GameStream](gamestream.md) separately when needed.

- **Windows:** Media Foundation provides video/audio and PCM conversion without
  FFmpeg. Metadata discovery may fail while another application exclusively
  owns the device. Native MJPEG can pass through and NV12 can feed compatible
  encoders directly; other formats may need Windows decoders/processors.
- **Linux:** single-planar V4L2 video and ALSA audio are native CGO backends.
  `/dev/video*` and stable `/dev/v4l/by-id/...` paths are supported. Metadata-only
  and codec M2M nodes are excluded; multi-planar camera pipelines are unsupported.
  libv4lconvert handles supported raw formats. H.264 passthrough needs no decoder;
  pixel/JPEG output from H.264 needs optional FFmpeg. `plughw:CARD=...,DEV=0`
  permits ALSA conversion to 48 kHz stereo PCM. Device permissions are required.
- **macOS:** AVFoundation handles device capture and native media conversion.
  USB iPhone video is covered in [CoreDevice/USB setup](iphone-coredevice.md).

## JPEG decoding for video output

Windows and Linux can use GPU decoding for baseline JPEG/MJPEG before native
video encoding, without FFmpeg. Unsupported JPEG formats or GPU failures use
the fallback decoder. macOS uses its system decoder. GPU decoding still involves
copies and does not guarantee lower latency.

## Linux desktops and hardware encoding

`screen` / `screen:N` captures active DRM/KMS primary planes, including under
Wayland. It requires access to `/dev/dri/card*` and effective CAP_SYS_ADMIN;
render-node access alone is insufficient. AnyKVM does not grant these permissions.
X11, Portal and PipeWire screen capture are unsupported.

Native desktop video needs compatible Vulkan 1.3 and Vulkan Video drivers with
DMA-BUF import and the selected codec's encode support. Capture and video
encoding must use the same GPU. Desktop JPEG uses Vulkan Compute with CPU
fallback; `ANYKVM_LINUX_GPU_JPEG=0` disables it. See
[codec dependencies](build.md#native-and-optional-codecs).

Only SDR 8888 primary planes are supported. HDR/10-bit, separate framebuffer
memory objects, overlay/cursor composition and some transformed planes are
unsupported. A display mode change or disconnect can stop capture; reconnect
and enumerate the source again.

Raspberry Pi 4/5 GPU conversion and JPEG require compatible Vulkan/DMA-BUF
drivers. H.264 encoding additionally requires an available `bcm2835-codec` V4L2
M2M device accepting NV12 and permission to access it. Devices without that
encoder need another supported backend or an optional FFmpeg build.
