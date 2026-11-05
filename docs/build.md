# Build and media runtime

Use [GitHub Releases](https://github.com/bluebitgame/anykvm/releases) for the
standard build. Build from source for FFmpeg, the SDL2 viewer or Linux SPICE.

## Requirements

Use Go 1.24.5 or later, Python 3 and a target C compiler. The desktop builder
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
python3 tools/build.py --targets linux/arm64 windows/arm64
python3 tools/build.py --targets native --tags viewer,ffmpeg
python3 tools/build.py --targets all --dry-run
```

With no arguments, the builder prompts for targets and features. The executable
and runtime files are under `build/releases/<os>-<arch>/`. Use `--output` to
change the output root. Rebuilding preserves your configuration and certificates.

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
licenses. Windows uses ZIP, Linux and macOS use tar.gz, and `SHA256SUMS`
covers the downloads. FFmpeg, the SDL2 viewer and SPICE are optional source
builds. The bundled Debian 12 Linux runtime requires glibc 2.36+. macOS
archives are unnotarized. [Firmware archives](../firmware/README.md#release-packages)
are included when firmware inputs have changed since the last published
ancestor release containing firmware.

To package an existing local build, run
`python3 tools/package_release.py --target linux/arm64`. The archive and
checksum are written to `build/dist/`.

## Native and optional codecs

- **Standard builds** use TurboJPEG. Hardware video encoding uses VideoToolbox
  on macOS, NVENC/AMF/QSV or Media Foundation on Windows, and Vulkan Video on
  Linux. Supported Raspberry Pi systems can also use V4L2 H.264.
- **FFmpeg builds** use FFmpeg 9 in place of TurboJPEG and support additional
  media formats. Available encoders depend on the platform,
  GPU, driver and linked libraries. See [capture setup](capture.md).
- **JPEG and audio libraries** can be selected with `ANYKVM_JPEG_LIBDIR` and
  `ANYKVM_OPUS_LIBDIR`. Native Windows packages include `lib/opus.dll`.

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
