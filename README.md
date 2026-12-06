# AnyKVM

AnyKVM lets you view and control computers, capture cards and mobile devices from
a browser, VNC, RDP, GameStream/Moonlight or an optional SDL2 viewer. It runs on
macOS, Windows and Linux. Capture, audio and input support depend on the host
and connected hardware.

## Quick start

1. Download the archive for your OS and CPU from [GitHub Releases](https://github.com/bluebitgame/anykvm/releases).
   Extract the entire archive so the executable can find its runtime libraries.
   To compile it yourself, follow the [build guide](docs/build.md).
2. For a first run, launch `anykvm` (`anykvm.exe` on Windows). It creates
   its default configuration and starts the Web viewer on
   [127.0.0.1:8080](http://127.0.0.1:8080/).
   Linux uses `~/.config/anykvm/config.yaml` (or `XDG_CONFIG_HOME`);
   Windows and macOS console builds keep `config.yaml` beside the executable.
   On macOS, you can also launch `AnyKVM.app`; it keeps its configuration in
   `~/Library/Application Support/AnyKVM/config.yaml` and provides a menu bar icon.
   Windows direct launches provide a system tray icon. Login startup is optional;
   see [desktop startup](docs/service.md#direct-desktop-startup).
3. Run `anykvm -list-devices` to find your capture and input devices. Update
   Targets in Web Settings and choose **Save & Apply**; Target changes take
   effect on reconnect. Direct edits to `config.yaml` require a restart. See
   [configuration and authentication](docs/configuration.md) before enabling LAN access.

## Guides

- **Local sources** — [Screens, cameras, capture cards, audio and input](docs/capture.md) · [Windows virtual display driver](docs/windows-virtual-display.md)
- **Mobile sources** — [Android](docs/android.md) · [iPhone/iPad over USB](docs/iphone-coredevice.md) · [AirPlay](docs/iphone-airplay.md)
- **Network sources** — [VNC, RTSP and RDP](docs/network-sources.md) · [Apple Screen Sharing](docs/ard-client.md) · [Linux SPICE](docs/spice-source.md)
- **Viewers** — [Web, VNC and local viewer](docs/viewing.md) · [RDP](docs/rdp-server.md) · [GameStream/Moonlight](docs/gamestream.md)
- **Installation** — [Builds and releases](docs/build.md) · [Automatic startup](docs/service.md) · [HID firmware and wiring](firmware/README.md)
