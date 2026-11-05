# AnyKVM HID firmware

## Firmware directories

All maintained microcontroller application sources live here:

- [`pico-common/`](pico-common/README.md): shared Pico 1/2 application, UART/CDC
  transports, pin plan and wiring for twelve connection combinations.
- [`pico-hid/`](pico-hid/README.md): native USB CDC + HID; UART control or
  same-computer CDC self-control (`pico`, `pico2`).
- [`pico-pio-usb/`](pico-pio-usb/README.md): UART/CDC control and GPIO PIO USB HID
  output (`pico-pio-usb`, `pico2-pio-usb`).
- [`pico-ps2/`](pico-ps2/README.md): UART/CDC control and GPIO PS/2 keyboard/mouse
  output (`pico-ps2`, `pico2-ps2`), relative mouse only.
- [`rp2350-usb-a/`](rp2350-usb-a/README.md): Waveshare RP2350-USB-A, with USB-C CDC
  control and PIO USB-A keyboard/mouse output.
- [`nrf52840-ble/`](nrf52840-ble/README.md): USB CDC control and BLE HID output,
  using Zephyr / nRF Connect SDK.
- [`esp32s3-ble/`](esp32s3-ble/README.md): USB CDC control and BLE HID output,
  using the ESP32 Arduino core.

Pico is a board name: Pico 1 uses RP2040; Pico 2 uses RP2350. SDK board names
remain `pico` and `pico2`. The RP2350-USB-A firmware has a different USB topology
and a separate build from `pico-hid`.

Maintainer hardware acceptance is complete for RP2350-USB-A. The six Pico 1/2 builds
pass; physical acceptance of their twelve connection paths remains pending.
See the board-specific guides for the recorded compatibility limits.

Build products, toolchains and local test reports belong in the Git-ignored
`build/` tree.

## Build

From the repository root, with Python 3.9+ (including venv/pip), Git and a host
C/C++ compiler installed:

```sh
python3 tools/build_firmware.py --list-targets
python3 tools/build_firmware.py --targets pico pico2 pico-pio-usb pico2-pio-usb pico-ps2 pico2-ps2
python3 tools/build_firmware.py --targets rp2350-usb-a
python3 tools/build_firmware.py --targets nrf52840-xiao esp32s3-ble
python3 tools/build_firmware.py --targets all
```

The eleven targets are `pico`, `pico2`, `pico-pio-usb`, `pico2-pio-usb`,
`pico-ps2`, `pico2-ps2`, `rp2350-usb-a`, `nrf52840-xiao` (XIAO),
`nrf52840-feather`, `nrf52840-dongle` and `esp32s3-ble` (XIAO). Omitting `--targets`
builds all eleven. The script compiles firmware without flashing a board.

SDKs are prepared only for selected targets. Versions are pinned in
[`tools/build_firmware.py`](../tools/build_firmware.py): Pico SDK 2.3.1, ARM GNU
13.3.Rel1, nRF Connect SDK 2.5.3, Arduino CLI 1.3.1 and ESP32 Arduino Core 3.3.2.
Downloads are checksum-verified; Git dependencies use fixed revisions.
SDK setup does not install packages into the user's Arduino or Nordic workspace.

- `build/firmware/sdk/`: Pico, PIO USB, Nordic and Arduino SDKs.
- `build/firmware/toolchains/` and `python/`: ARM compiler and local Python tools.
- `build/firmware/cache/`: package caches and temporary files. Verified archives
  share `build/toolchains/downloads/` with the desktop builder.
- `build/firmware/work/<target>/`: intermediate build files.
- `build/firmware/releases/<target>/`: firmware images and SHA-256 metadata.

All of these paths are ignored by Git. The host compiler is used to build Pico
SDK utilities: Apple Command Line Tools on macOS, GCC/G++ on Linux, or MinGW-w64
on Windows. The script prepares CMake, Ninja, west and the ARM cross compiler.

Use `--dry-run` to preview commands without downloading or writing files,
`--prepare-only` to prepare dependencies, and `--offline` to reuse a prepared
environment. `--fresh` reconfigures the selected builds; `--jobs N` limits build
parallelism. Failed targets return a nonzero exit status while other targets
continue, and their previously published images remain available.

## Release packages

GitHub Actions builds all eleven targets when firmware sources or build/package
scripts differ from the previous published ancestor Release containing firmware.
The first firmware release builds every target; unchanged firmware is omitted
from later Releases.

Firmware is grouped by board: `firmware-pico1.zip` and `firmware-pico2.zip`
each contain native USB, PIO USB and PS/2 variants in target-named subdirectories.
`firmware-nrf52840.zip` contains XIAO, Feather and Dongle images in
`nrf52840-xiao/`, `nrf52840-feather/` and `nrf52840-dongle/`.
Other boards retain separate `firmware-<target>.zip` attachments. Packages come
with images, SHA-256 metadata, source revision and licenses. Use the package
for your exact board and follow the flashing instructions in this repository. Release publication
waits for all required desktop and firmware builds to pass.

## Host connection

Update the host application and firmware together. The host checks adapter
version and capabilities before use. Select USB/PS2 adapters with `hid:DEVICE`
and BLE adapters with `ble:DEVICE[:SLOT]`. Typical serial devices are
`cu.usbmodemXXXX` on macOS, `COM5` on Windows and `ttyACM0` on Linux; Linux also
accepts `/dev/serial/by-id/...` paths. The process needs serial-port permission.
UART wiring uses 115200 baud, 8N1. See each board's guide for wiring and pairing.
