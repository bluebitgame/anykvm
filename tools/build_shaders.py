"""Compile shared compute HLSL to local SPIR-V build assets."""
import argparse
import hashlib
import json
import platform
from pathlib import Path
import shutil
import subprocess
import tempfile

import cross_toolchain

ROOT = Path(__file__).resolve().parent.parent
JPEG_SOURCE = ROOT / "internal/jpegcodec/shaders/jpeg420.hlsl"
JPEG_DECODE_SOURCE = ROOT / "internal/jpegcodec/shaders/jpeg_decode.hlsl"
PROGRESSIVE_SOURCE = ROOT / "internal/gpuconv/shaders/progressive.hlsl"
PROGRESSIVE_SURFACE_SOURCE = ROOT / "internal/gpuconv/shaders/frame_surface.hlsl"
SOURCES = (
    ROOT / "internal/gpuconv/shaders/desktop.hlsl",
    JPEG_SOURCE,
    JPEG_DECODE_SOURCE,
    PROGRESSIVE_SOURCE,
    PROGRESSIVE_SURFACE_SOURCE,
    PROGRESSIVE_SURFACE_SOURCE.with_name("frame_surface_nv12.hlsl"),
)
GLSLANG_VERSION = "16.6.0"
GLSLANG_OPTIMIZATION = ("-O",)
DXC_OPTIMIZATION = ("-O3",)
GLSLANG_PACKAGES = {
    "darwin": ("macos-universal-release.tar.gz", "4f8c05f2888a73ed0b7b274bc524af9130e09ae94b43c0f3f9ed83cfae852834"),
    "linux-amd64": ("linux-x86_64-release.tar.gz", "2c34071f56ecf39d16233294d3739cf43f981fd39080f2fd9dccb782101191ce"),
    "windows-amd64": ("windows-x86_64-release.zip", "82bf434e69b9bb4829de7e2b4bc2c5e7a7861e53d66cf75e5cc70f5f694a8d9b"),
}


def pinned_compiler(allow_download):
    system = platform.system().lower()
    cpu = {"x86_64": "amd64", "AMD64": "amd64"}.get(platform.machine(), platform.machine())
    host = system if system == "darwin" else f"{system}-{cpu}"
    if host not in GLSLANG_PACKAGES:
        raise ValueError(f"install DXC or glslang on PATH for shader build host {host}")
    ending, checksum = GLSLANG_PACKAGES[host]
    name = f"glslang-{GLSLANG_VERSION}-{ending}"
    directory = cross_toolchain.CACHE / f"glslang-{GLSLANG_VERSION}-{host}"
    compiler = directory / "bin" / ("glslang.exe" if system == "windows" else "glslang")
    if not compiler.is_file() or not (directory / ".ready").is_file():
        archive = cross_toolchain.CACHE / "downloads" / name
        if not allow_download:
            if not archive.is_file() or cross_toolchain.digest(archive) != checksum:
                raise ValueError("Pinned glslang is not cached; install DXC/glslang or run without --offline/--no-bootstrap")
        else:
            archive = cross_toolchain.download(
                f"https://github.com/KhronosGroup/glslang/releases/download/{GLSLANG_VERSION}/{name}", checksum)
        cross_toolchain.install_archive(archive, directory)
    if not compiler.is_file():
        raise ValueError(f"Shader compiler is missing from {directory}")
    return str(compiler)


def shader_output(source, entry):
    suffix = "" if entry == "main" else "_" + entry
    return source.with_name(source.stem + suffix + ".spv")


def shader_source(source):
    text = source.read_bytes().decode("utf-8")
    text=text.replace("// ANYKVM_FRAME_SURFACE", PROGRESSIVE_SURFACE_SOURCE.read_text())
    if "// ANYKVM_ICT8_" in text:
        module = (ROOT / "internal/gpuconv/ict8_export.h").read_text()
        for section in module.split("BK_ICT8_SHADER(")[1:]:
            name, body = section.split(",\n", 1)
            text = text.replace("// ANYKVM_ICT8_" + name, body.split("\n)", 1)[0])
    if "// ANYKVM_PLANAR_" in text:
        module = (ROOT / "internal/gpuconv/planar_export.h").read_text()
        for section in module.split("BK_PLANAR_SHADER(")[1:]:
            name, body = section.split(",\n", 1)
            text = text.replace("// ANYKVM_PLANAR_" + name, body.split("\n)", 1)[0])
    if "// ANYKVM_FRAME_EXPORT" in text:
        body = (ROOT / "internal/gpuconv/frame_export.h").read_text().split("BK_FRAME_EXPORT_SHADER(", 1)[1].strip().removesuffix(")")
        text = text.replace("// ANYKVM_FRAME_EXPORT", body)
    if "// ANYKVM_FRAME_" in text:
        module = (ROOT / "internal/gpuconv/frame_analyzer_shader.h").read_text()
        for section in module.split("BK_FRAME_SHADER(")[1:]:
            name, body = section.split(",\n", 1)
            text = text.replace("// ANYKVM_FRAME_" + name, body.split("\n)", 1)[0])
    if "// ANYKVM_TILE_SOLID" in text:
        solid = (ROOT / "internal/gpuconv/shaders/tile_solid.h").read_text()
        solid = solid.split("BK_TILE_SOLID_SHADER(", 1)[1].strip().removesuffix(")")
        text = text.replace("// ANYKVM_TILE_SOLID", solid)
    if "// ANYKVM_TILE_COMPARE" in text:
        kernel = (ROOT / "internal/gpuconv/shaders/tile_compare.hlsl").read_bytes().decode("utf-8")
        entry = "compareTiles" if source == JPEG_SOURCE else "main"
        kernel = kernel.replace("void compareTile(", "void " + entry + "(", 1)
        text = text.replace("// ANYKVM_TILE_COMPARE", kernel)
    if "ANYKVM_COMPARE_BODY" in text:
        body = (ROOT / "internal/gpuconv/tile_compare.h").read_text()
        body = body.split("BK_TILE_COMPARE_SHADER(", 1)[1].strip().removesuffix(")")
        text = text.replace("// ANYKVM_COMPARE_BODY", body).replace("ANYKVM_COMPARE_BODY", body)
    if "// ANYKVM_PIXEL_SAMPLER" in text:
        body = (ROOT / "internal/gpuconv/pixel_sampler.h").read_text()
        body = body.split("BK_PIXEL_SAMPLER_SHADER(", 1)[1].strip().removesuffix(")")
        text = text.replace("// ANYKVM_PIXEL_SAMPLER", body)
    return text.encode()


def compiler_options(backend):
    if backend == "dxc":
        return ("-spirv", "-T", "cs_6_0", "-D__spirv__=1",
                "-fspv-target-env=vulkan1.1", "-fvk-use-dx-layout", *DXC_OPTIMIZATION)
    if backend == "glslang":
        return ("-D", "-D__spirv__=1", "-V", "--target-env", "vulkan1.1", "-S", "comp",
                *GLSLANG_OPTIMIZATION)
    raise ValueError(f"unknown SPIR-V compiler backend: {backend}")


def current(source, entry="main"):
    output = shader_output(source, entry)
    try:
        manifest = json.loads(output.with_suffix(".json").read_text())
        return (manifest.get("entry_point") == entry
                and manifest["compiler_options"] == list(compiler_options(manifest["compiler_backend"]))
                and manifest["source_sha256"] == hashlib.sha256(shader_source(source)).hexdigest()
                and manifest["spirv_sha256"] == hashlib.sha256(output.read_bytes()).hexdigest())
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        return False


def prepare(compiler=None, dry_run=False, allow_download=True):
    jobs = [(source, entry) for source in SOURCES
            for entry in (("compareTiles", "prepareWork", "main", "selectEntropy", "prepareEntropy", "encodeMCUs", "indexSegments", "scanSegmentGroups", "addSegmentOffsets", "packJPEG") if source == JPEG_SOURCE else ("main", "inverseDCT", "packNV12") if source == JPEG_DECODE_SOURCE else ("main", "encodeTiles", "indexSegments", "packSegments", "encodeIndependent", "encodeIndependentSparse", "prepareUpgrade", "encodeUpgrade", "encodeUpgradeSparse") if source == PROGRESSIVE_SOURCE else ("main", "framePlan", "idlePlan", "selectTiles", "exportTiles", "exportPlanarTiles", "exportICT8Tiles") if source == PROGRESSIVE_SURFACE_SOURCE else ("main", "framePlan", "idlePlan", "selectTiles", "exportTiles") if source == PROGRESSIVE_SURFACE_SOURCE.with_name("frame_surface_nv12.hlsl") else ("main",))]
    prepare_progressive_variants(compiler, dry_run, allow_download)
    pending = [(source, entry) for source, entry in jobs if compiler is not None or not current(source, entry)]
    if not pending:
        return
    if dry_run:
        print("  Would generate compute SPIR-V (DXC/glslang, or a pinned glslang download).")
        return
    compiler = compiler or shutil.which("dxc") or shutil.which("glslangValidator") or shutil.which("glslang")
    if not compiler:
        compiler = pinned_compiler(allow_download)
    for source, entry in pending:
        compile_shader(source, compiler, entry)


def compile_shader(source, compiler, entry="main"):
    output = shader_output(source, entry)
    backend = "dxc" if Path(compiler).stem.lower() == "dxc" else "glslang"
    options = compiler_options(backend)
    entry_flag, output_flag = ("-E", "-Fo") if backend == "dxc" else ("-e", "-o")
    command = [compiler, *options, entry_flag, entry, output_flag, str(output), str(source)]
    # Runtime D3D and SPIR-V must see identical expanded shared source.
    expanded_source = shader_source(source)
    if expanded_source == source.read_bytes():
        subprocess.run(command, check=True)
    else:
        with tempfile.TemporaryDirectory() as temporary:
            expanded = Path(temporary) / source.name
            expanded.write_bytes(expanded_source)
            command[-1] = str(expanded)
            subprocess.run(command, check=True)

    manifest = {"entry_point": entry, "compiler_backend": backend, "compiler_options": list(options),
                "source_sha256": hashlib.sha256(shader_source(source)).hexdigest(),
                "spirv_sha256": hashlib.sha256(output.read_bytes()).hexdigest()}
    output.with_suffix(".json").write_text(json.dumps(manifest, indent=2) + "\n")


# Fixed RemoteFX variants share the HLSL implementation and descriptor ABI.
PROGRESSIVE_NATIVE_ENTRIES = ("main", "encodeTiles", "indexSegments", "packSegments", None,
                              "mainResident", "encodeIndependent", "encodeIndependentSparse",
                              "prepareUpgrade", "encodeUpgrade", "encodeUpgradeSparse")

def progressive_variants():
    for entry in ("framePlan", "exportTiles", "exportICT8Tiles"):
        yield (PROGRESSIVE_SURFACE_SOURCE, entry, "retained_"+entry,
               {"BK_FRAME_RETAINED": 1, "BK_SAMPLE_DIRECT": 1, "BK_FRAME_FULLSCREEN": 0})
    yield (PROGRESSIVE_SURFACE_SOURCE, "framePlanRectangle", "retained_rect_framePlan",
           {"BK_FRAME_RETAINED": 1, "BK_SAMPLE_DIRECT": 1, "BK_FRAME_RECTANGLE": 1})
    for reduce in range(2):
        for quality, (pass_, bits) in enumerate(((0, 0), (1, 256), (2, 257), (2, 258))):
            for index, entry in enumerate(PROGRESSIVE_NATIVE_ENTRIES):
                if entry is None or (quality >= 2 and index in (0, 5)):
                    continue
                yield (PROGRESSIVE_SOURCE, entry, f"r{reduce}q{quality}_{entry}",
                       {"BK_COEFFICIENT_TILED": 1, "BK_STAGE_PASS": pass_, "BK_QUALITY_STAGE": bits,
                        "BK_PROGRESSIVE_REDUCE": reduce, "BK_RESIDENT_FLOAT": 1,
                        "BK_TRANSFORM_INPUT": 0, "BK_FIRST_SEGMENT_BYTES": 16384})
    for entry in ("main", "framePlan", "idlePlan", "selectTiles"):
        yield (PROGRESSIVE_SURFACE_SOURCE, entry, "float_" + entry, {"BK_FRAME_FLOAT_PIXELS": 1})
    yield (PROGRESSIVE_SURFACE_SOURCE, "framePlan", "float_direct_framePlan",
           {"BK_FRAME_FLOAT_PIXELS": 1, "BK_SAMPLE_DIRECT": 1})

    for prefix, macros in (("", {}), ("float_", {"BK_FRAME_FLOAT_PIXELS": 1}),
                           ("float_direct_", {"BK_FRAME_FLOAT_PIXELS": 1, "BK_SAMPLE_DIRECT": 1})):
        yield (PROGRESSIVE_SURFACE_SOURCE, "framePlanRectangle", prefix + "rect_framePlan",
               {**macros, "BK_FRAME_RECTANGLE": 1})

    for prefix, macros in (("", {}), ("float_", {"BK_FRAME_FLOAT_PIXELS": 1})):
        yield (PROGRESSIVE_SURFACE_SOURCE, "mainRectangle", prefix + "rect_main",
               {**macros, "BK_FRAME_RECTANGLE": 1})


def prepare_progressive_variants(compiler=None, dry_run=False, allow_download=True):
    jobs = [job for job in progressive_variants() if job[0] in SOURCES]
    pending = []
    for source, entry, key, macros in jobs:
        output = shader_output(source, key)
        expanded = ("".join(f"#define {k} {v}\n" for k,v in macros.items()).encode() + shader_source(source))
        try:
            manifest = json.loads(output.with_suffix(".json").read_text())
            valid = (manifest["source_sha256"] == hashlib.sha256(expanded).hexdigest()
                     and manifest["spirv_sha256"] == hashlib.sha256(output.read_bytes()).hexdigest())
        except (OSError, ValueError, KeyError):
            valid = False
        if compiler or not valid: pending.append((source, entry, key, expanded))
    if not pending: return
    if dry_run:
        print(f"  Would generate {len(pending)} fixed Float CS SPIR-V variants.")
        return
    compiler = compiler or shutil.which("dxc") or shutil.which("glslangValidator") or shutil.which("glslang") or pinned_compiler(allow_download)
    backend = "dxc" if Path(compiler).stem.lower() == "dxc" else "glslang"
    options = compiler_options(backend)
    entry_flag, output_flag = ("-E", "-Fo") if backend == "dxc" else ("-e", "-o")
    with tempfile.TemporaryDirectory() as directory:
        for source, entry, key, expanded in pending:
            temporary = Path(directory) / source.name
            temporary.write_bytes(expanded)
            output = shader_output(source, key)
            subprocess.run([compiler, *options, entry_flag, entry, output_flag, str(output), str(temporary)], check=True)
            manifest = {"entry_point": entry, "compiler_backend": backend, "compiler_options": list(options),
                        "source_sha256": hashlib.sha256(expanded).hexdigest(),
                        "spirv_sha256": hashlib.sha256(output.read_bytes()).hexdigest()}
            output.with_suffix(".json").write_text(json.dumps(manifest, indent=2) + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--compiler", help="DXC or glslang executable; forces recompilation when supplied")
    parser.add_argument("--offline", action="store_true", help="use installed or cached shader compilers only")
    args = parser.parse_args()
    try:
        prepare(args.compiler, allow_download=not args.offline)
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        parser.error(str(exc))


if __name__ == "__main__":
    main()
