# Linux SPICE upstream (experimental)

AnyKVM receives SPICE consoles through a local socket or a remote TCP listener:

- `spice:/absolute/path.sock` uses a local SPICE GL socket and a compatible GPU.
- `spice://host:port` receives a remote desktop over TCP.

Both support guest playback audio, input and cursor updates.

## Build

SPICE requires Linux, CGO and the optional `spice` build tag. Install the usual
[build requirements](build.md), then on Debian/Ubuntu:

```sh
sudo apt install libspice-client-glib-2.0-dev libegl1-mesa-dev libgbm-dev libdrm-dev
python3 tools/build.py --targets native --tags spice
```

Use a source build for SPICE. The builder packages the Linux runtime libraries.
Cross-builds also need the target's development headers and libraries.

Local GL capture additionally needs access to a render node whose GPU/driver
supports EGL/Vulkan DMA-BUF interoperability and the requested GPU processing
path (Vulkan Video for video encoding, Vulkan Compute for JPEG or GPU surfaces).
Use the same physical GPU for QEMU and AnyKVM initially. Remote TCP capture uses
the host/port connection and does not open a render node.

## Remote TCP configuration

Connect to the VM's SPICE listener using its host and explicit port:

```yaml
targets:
  - name: Remote VM
    video:
      source: spice://192.0.2.10:5900
      mode: "@30"
      cursor: client
    spice:
      password_env: VM_SPICE_PASSWORD
      timeout: 30s
    hid:
      device: auto
    audio:
      source: auto
```

IPv6 addresses use brackets, for example `spice://[2001:db8::10]:5900`.

The Web settings Target editor exposes Password after Source and Mode. SPICE
does not use a username. An unchanged or empty password field keeps the saved
value; `password_env` remains available through YAML as an alternative. Save &
Apply updates authentication for subsequent opens without restarting the service.

Remote TCP capture follows guest resolution changes and uses the configured
maximum FPS. No render node is required for this connection.

## Local GL configuration

Add these options to a complete QEMU command, adjusting the socket and GPU paths:

```sh
-device virtio-vga-gl,hostmem=4G,blob=true,venus=true \
-spice unix=on,addr=/run/user/1000/anykvm-vm.spice,gl=on,rendernode=/dev/dri/renderD128 \
-device qemu-xhci -device usb-tablet
```

For guest playback audio, also add:

```sh
-audiodev spice,id=spiceaudio -device intel-hda -device hda-output,audiodev=spiceaudio
```

Use a private socket directory and configure SPICE ticket authentication. The
guest needs compatible virtio-gpu and Mesa Venus drivers; see the [QEMU guide](https://www.qemu.org/docs/master/system/devices/virtio/virtio-gpu.html)
and [Mesa requirements](https://docs.mesa3d.org/drivers/venus.html).

Point AnyKVM at that socket and render node:

```yaml
targets:
  - name: Local VM
    video:
      source: spice:/run/user/1000/anykvm-vm.spice
      mode: "@30"
      cursor: client
    spice:
      render_node: /dev/dri/renderD128
      timeout: 60s
      password_env: VM_SPICE_PASSWORD
    hid:
      device: auto
    audio:
      source: auto
```

Local video and JPEG output require compatible Vulkan GPU/driver support, even
in FFmpeg builds. GameStream supplies output size, FPS and bitrate. GPU failures
stop the capture session; check driver support before retrying.

## Settings and channels

- **Authentication:** set `VM_SPICE_PASSWORD` before starting AnyKVM. Choose
  either `password_env` or `password`; the environment is resolved on each open.
- **Timeout:** defaults to 15 seconds and accepts up to 5 minutes. It waits for
  the first usable frame; remote display removal starts a new wait window.
- **Render node:** used only for local GL capture. Match it to QEMU's `rendernode`.
- **Audio:** `audio.source: auto` receives guest playback. Set it to `""` to
  disable playback. Audio failure does not stop video; microphone redirection
  is not part of this source.
- **Input:** keyboard, three mouse buttons and wheel. Absolute input requires
  client mouse mode and a guest tablet. Pause is not implemented.
- **Cursor:** use `video.cursor: client`. VNC and RDP receive source cursor
  shapes; Web, Moonlight and the local viewer do not consume this cursor API.
  GPU cursor composition is not implemented.

Both modes select display channel 0 and one desktop. Local GL starts at the
first usable GPU scanout; remote TCP follows the primary framebuffer, including
boot displays. VM management, multi-monitor selection, clipboard, USB redirection
and migration remain outside this source.
