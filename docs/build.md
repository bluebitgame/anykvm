# Build and media runtime

Use [GitHub Releases](https://github.com/bluebitgame/anykvm/releases) for the
standard build. Build from source for FFmpeg, the SDL2 viewer or Linux SPICE.

## Requirements

Use Go 1.24.5 or later, Python 3 and a target C compiler. AnyKVM requires
`CGO_ENABLED=1`; builds with CGO disabled are rejected. Both desktop build
scripts enable CGO automatically. Direct `go build` and `go test` commands must
also enable CGO and select the target C compiler. The desktop builder
prepares its native dependencies, CMake, Ninja and supported shader tools in
`build/toolchains/`. NASM enables x86 SIMD for TurboJPEG.

- **macOS** — Install the Xcode Command Line Tools. Screen capture requires
  macOS 12.3+, and system audio requires macOS 13+. FFmpeg builds also need
  Make and pkg-config. Use a macOS host for automatic macOS runtime packaging.
- **Linux** — Install a C toolchain, pkg-config, V4L2 and ALSA headers. On
  Debian or Ubuntu, install `build-essential pkg-config libv4l-dev libasound2-dev`.
  Add `libsdl2-dev` for the viewer. For the optional SPICE client, follow the
  [Linux SPICE guide](spice-source.md#build).
- **Windows** — The builder prepares LLVM-MinGW. Install the Windows SDK with
  `fxc.exe` to compile Direct3D shaders on a Windows host. Set `FXC` to its
  full path if discovery fails. Windows cross-builds from Linux or macOS
  compile these shaders at runtime. For `screen:virtual`, build and install
  the [separate Windows display driver](windows-virtual-display.md).

## Desktop build script

Run from the repository root. On Windows, use `python` if needed.

```sh
python3 tools/build.py --targets native
python3 tools/build.py --targets darwin/amd64 darwin/arm64
python3 tools/build.py --targets linux/arm64 windows/arm64
python3 tools/build.py --targets native --tags viewer,ffmpeg
python3 tools/build.py --targets all --dry-run
```

With no arguments, the builder prompts for targets and features. The executable
and runtime files are under `build/releases/<os>-<arch>/`. Use `--output` to
change the output root. Rebuilding preserves your configuration and certificates.
The two `darwin-<arch>/` directories contain architecture-specific command-line
builds. Building both macOS architectures in one invocation also creates
`build/releases/macOS/AnyKVM.app`, containing a universal executable and universal
runtime libraries. A single-architecture build updates only its command-line
release. To package two existing matching builds, run
`python3 tools/package_macos_app.py`.

Use `--no-bootstrap` to build with installed or cached dependencies. Set
target-specific overrides with `ANYKVM_BUILD_<OS>_<ARCH>_<VARIABLE>`, for example:

```sh
export ANYKVM_BUILD_LINUX_ARM64_CC=aarch64-linux-gnu-gcc
export ANYKVM_BUILD_LINUX_ARM64_PKG_CONFIG_SYSROOT_DIR=/opt/linux-arm64
python3 tools/build.py --no-bootstrap --targets linux/arm64
```

Overrides include C/C++ compilers, CGO flags, pkg-config paths, Apple SDK and
deployment target, and `FFMPEG_LIBDIR` or `TURBOJPEG_LIBDIR`. For a native
Windows amd64 build with an existing MinGW compiler, `tools/build_windows.ps1`
also accepts `-Tags ffmpeg -FFmpegBin C:\ffmpeg9\bin` and `-Output`.

## GitHub Actions and Releases

Pushes to `main`, pull requests and manual runs build Linux, Windows and macOS
for amd64 and arm64. To publish, create an annotated version tag on the release
commit and push both the branch and the tag. For example:

```sh
git tag -a v0.1.2 -m "AnyKVM v0.1.2"
git push origin main refs/tags/v0.1.2
```

The tag push starts a separate **Build and Release** run. After all six builds
and any required firmware jobs pass, it publishes the release. A tag containing
a hyphen, such as `v0.1.2-beta.1`, creates a prerelease.

Release archives contain the standard native build, runtime libraries and
licenses. Windows uses ZIP, Linux and macOS use tar.gz. Linux jobs also package
`AnyKVM-x86_64.AppImage` and `AnyKVM-aarch64.AppImage` from the same release
files, without rebuilding. Regular workflow runs include these files in their
build artifacts; version-tag runs upload them to GitHub Releases. `SHA256SUMS`
covers all release downloads. FFmpeg, the SDL2 viewer and SPICE are optional source
builds. The bundled Debian 12 Linux runtime requires glibc 2.36+. macOS
archives are unnotarized. The `darwin-amd64` and `darwin-arm64` archives contain
only the respective command-line build, runtime libraries and licenses.
`anykvm-macOS.tar.gz` contains the universal `AnyKVM.app`, with its runtime
libraries and licenses inside the bundle. Local macOS builds create and reuse a self-signed code-signing identity
in `build/signing/macos/`, with a dedicated keychain registered for the current
user and locked after signing. No administrator access or Apple developer
account is required. Keep this directory across rebuilds so
macOS can recognize updates and retain privacy permissions. It contains private
keys and is ignored by Git; back it up privately before cleaning `build/`.
Changing from an older ad-hoc build requires granting permissions once again.

For desktop screen capture and input, launch the signed `AnyKVM.app` through
Finder or `open build/releases/macOS/AnyKVM.app`, rather than invoking
its internal executable. Quit the app before replacing its bundle, then reopen
it through Launch Services. Keep local backups as archives rather than extra
`.app` bundles with the same Bundle ID, which can confuse application discovery
and the names shown in Privacy & Security.

This local identity does not provide Developer ID signing or notarization.
Set `ANYKVM_CODESIGN_IDENTITY` to use an existing signing identity, or `-` to
request ad-hoc signing explicitly. See
[desktop startup](service.md#direct-desktop-startup) for configuration locations,
menu bar controls and optional login startup. [Firmware archives](../firmware/README.md#release-packages)
are included when firmware inputs have changed since the last published
ancestor release containing firmware.

To package an existing local build, run
`python3 tools/package_release.py --target linux/arm64`. The archive and
checksum are written to `build/dist/`.

## Linux AppImage packaging

`tools/package_appimage.py` packages an existing Linux release without compiling
or downloading dependencies. It reads `build/releases/linux-amd64/` or
`build/releases/linux-arm64/`, including the `.runtime-files.json` manifest.
Only the executable, listed runtime files and project license are included;
user configuration, certificates and other unlisted files are excluded.

On Linux, install [appimagetool](https://github.com/AppImage/appimagetool/releases)
and make it executable, then run:

```sh
python3 tools/package_appimage.py --target linux/amd64 --appimagetool /absolute/path/to/appimagetool
python3 tools/package_appimage.py --target linux/arm64 --appimagetool /absolute/path/to/appimagetool
```

Outputs are `build/dist/AnyKVM-x86_64.AppImage` or
`build/dist/AnyKVM-aarch64.AppImage`, with adjacent SHA-256 files. Each image
has a single architecture. Cross-packaging requires appimagetool to support
selecting the target runtime through `ARCH`. Use `--source` for another existing
release directory or `--output` for another destination.

To inspect the AppDir on Linux or macOS without invoking appimagetool:

```sh
python3 tools/package_appimage.py --target linux/amd64 --appdir-only
```

AppDir staging refuses to overwrite an existing destination. Remove the old
AppDir or choose another output directory before staging again.

Run an image with `chmod +x AnyKVM-x86_64.AppImage` followed by
`./AnyKVM-x86_64.AppImage`. Linux console and AppImage launches use the same XDG defaults,
keeping user files outside the application directory:

- Configuration: `${XDG_CONFIG_HOME:-$HOME/.config}/anykvm/config.yaml`.
- Generated certificate and private key:
  `${XDG_DATA_HOME:-$HOME/.local/share}/anykvm/tls/{cert,key}.pem`.
- GameStream identity and pairing data:
  `${XDG_DATA_HOME:-$HOME/.local/share}/anykvm/state.json`.
- Logs: `${XDG_STATE_HOME:-$HOME/.local/state}/anykvm/logs/anykvm.log`,
  also written to the terminal.

Relative XDG environment values are ignored. Private application directories use
mode `0700`, and generated private keys and log files use `0600`. Explicit
`-config`, `tls_cert`, `tls_key` and `gamestream.state` paths retain priority;
relative explicit paths resolve from the working directory. A missing explicitly
selected configuration is an error. These defaults apply to all Linux builds.
This does not add a system tray or install a service.
Do not register a system service using an executable in a temporary AppImage
mount; use a permanently extracted console release instead.

For AppImage portable mode, create a directory beside the image with its full
filename plus `.home` or `.config`, for example `AnyKVM-x86_64.AppImage.home`.
The AppImage runtime redirects `HOME` or `XDG_CONFIG_HOME`, respectively.
A `.home` directory changes fallback paths; explicitly set absolute XDG variables
still take precedence. A `.config` directory redirects configuration only;
set `XDG_DATA_HOME` and `XDG_STATE_HOME` as well when those files must travel
with the image. The launcher preserves these environment variables.

The packager never rebuilds an old release. Build a release containing this
Linux XDG path support before packaging it; wrapping an older executable does
not add XDG storage behavior. Moving or replacing the AppImage leaves user
files intact. To reuse existing console settings or pairing identity, copy the
configuration, certificate/key and `state.json` into their new locations, or
select existing files explicitly. No automatic migration is performed.

Packaging preserves the existing binary's system requirements, including the
standard release's glibc 2.36+ baseline. Device permissions and GPU drivers must
be provided by the Linux host. Validate capture, audio and input on the target
Linux system before distributing an image.

## Native and optional codecs

- **Standard builds** use TurboJPEG. Hardware video encoding uses VideoToolbox
  on macOS, NVENC/AMF/QSV or Media Foundation on Windows, and Vulkan Video on
  Linux. Supported Raspberry Pi systems can also use V4L2 H.264.
- **FFmpeg builds** use FFmpeg 9 in place of TurboJPEG and support additional
  media formats. Available encoders depend on the platform,
  GPU, driver and linked libraries. See [capture setup](capture.md).
- **JPEG and audio libraries** can be selected with `ANYKVM_JPEG_LIBDIR` and
  `ANYKVM_OPUS_LIBDIR`. Native Windows packages include `lib/opus.dll`.

Windows desktop hardware video encoding consumes GPU textures from the capture
adapter directly. CPU readback followed by hardware upload is disabled, including
unbound compatibility encoders. Media Foundation hardware remains a fallback
through a D3D11-aware transform, a DXGI device manager bound to the capture
adapter, and GPU NV12 surface samples. It cannot fall back to CPU pixel uploads.
FFmpeg builds retain native desktop GPU encoding
and may use `libx264` software encoding as a final H.264 fallback. Native builds
fail explicitly when texture encoding is unavailable. System-memory camera input
and protocols that explicitly require pixels retain their existing paths.
Windows desktop GameStream 444 is unavailable while it requires CPU-pixel
transcoding; it must gain a direct texture path before being advertised again.

## Direct Go builds

For macOS, prepare the source inputs before building. Substitute the actual
architecture in the output path:

```sh
python3 tools/prepare_sources.py --platforms darwin
go build -o build/releases/darwin-arm64/anykvm ./cmd/anykvm
```

For other platforms, pass `linux` or `windows` and use the matching output path
(`anykvm.exe` on Windows). Linux CGO builds also require
`python3 tools/build_shaders.py`. For Windows builds with embedded D3D11
shaders, run `python tools/build_dxbc.py` and add `-tags d3d11_precompiled`
to `go build`. Add `--ffmpeg` to source preparation when building with the
`ffmpeg` tag. Source and Vulkan shader preparation support `--offline`.

## FFmpeg libraries and packaging

`tools/build.py --tags ffmpeg --targets native` prepares FFmpeg 9 headers and
shared libraries. For custom builds, supply matching OS and CPU libraries in
`ANYKVM_FFMPEG_LIBDIR`, the executable's `lib/` directory or a system library
path. An FFmpeg command-line executable alone is insufficient.

```sh
python3 tools/package_ffmpeg.py /path/to/ffmpeg9/lib /path/to/app/lib
```

On Windows, use the DLL directory as the source. On macOS, the packager copies
and signs dependent dylibs. Use `--dependency-dir` for extra dependencies.
Stage Linux dependencies separately. To build a smaller macOS runtime, supply
FFmpeg 9 sources and static x264/Opus prefixes (plus NASM on Intel):

```sh
bash tools/build_ffmpeg_macos.sh /path/to/ffmpeg9 /path/to/x264 /path/to/opus
python3 tools/package_ffmpeg.py build/ffmpeg-macos/lean/lib /path/to/app/lib
```

Set `ANYKVM_FFMPEG_X265_PREFIX` to a static x265 prefix to include x265 in that runtime.
