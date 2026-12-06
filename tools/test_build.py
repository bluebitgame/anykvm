import contextlib
import io
import json
from pathlib import Path
import tempfile
import unittest
import subprocess
from unittest.mock import patch

import build


class BuildTests(unittest.TestCase):
    def setUp(self):
        for name, value in (("system", "Linux"), ("machine", "x86_64")):
            patcher = patch.object(build.platform, name, return_value=value)
            patcher.start()
            self.addCleanup(patcher.stop)

    def test_universal_app_requires_both_successful_architecture_builds(self):
        for failed in (None, "darwin/amd64"):
            with self.subTest(failed=failed), tempfile.TemporaryDirectory() as temporary, \
                    patch.object(build.subprocess, "check_output", return_value=json.dumps({
                        "GOHOSTOS": "darwin", "GOHOSTARCH": "arm64", "CC": "clang"})), \
                    patch.object(build.prepare_sources, "prepare"), \
                    patch.object(build.prepare_sources, "notice_files", return_value=[]), \
                    patch.object(build.prepare_runtime, "prepare", return_value=[]), \
                    patch.object(build.package_macos_app, "package_universal") as package, \
                    patch.dict(build.os.environ, {}, clear=False), \
                    contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
                def compile(target, *args):
                    if target == failed:
                        raise ValueError("compile failed")
                with patch.object(build, "build_target", side_effect=compile):
                    result = build.main(["--targets", "darwin/arm64", "darwin/amd64",
                                         "--no-bootstrap", "--output", temporary])
                self.assertEqual(result, int(failed is not None))
                self.assertEqual(package.call_count, int(failed is None))

    def test_all_release_targets_enable_o3_for_c_and_cxx(self):
        prefix_flag = f"-ffile-prefix-map={build.ROOT.as_posix()}=."
        if " " in prefix_flag:
            prefix_flag = f'"{prefix_flag}"'
        with patch.dict(build.os.environ, {}, clear=True):
            for target in build.TARGETS:
                with self.subTest(target=target):
                    env = build.target_environment(target, "darwin/amd64", "clang")
                    for name in ("CGO_CFLAGS", "CGO_CXXFLAGS"):
                        self.assertEqual(env[name], f"-g -O3 {prefix_flag}")

    def test_release_o3_preserves_target_flags_and_overrides_lower_optimization(self):
        flags = '-I"/sdk with spaces/include" -O0 -DKEEP_ABI=1'
        prefix_flag = f"-ffile-prefix-map={build.ROOT.as_posix()}=."
        if " " in prefix_flag:
            prefix_flag = f'"{prefix_flag}"'
        with patch.dict(build.os.environ, {
                "CGO_CFLAGS": flags, "CGO_CXXFLAGS": "-O1 -std=c++17",
                "ANYKVM_BUILD_WINDOWS_ARM64_CGO_CFLAGS": flags + " -DARM64_TARGET=1"}, clear=True):
            native = build.target_environment("darwin/amd64", "darwin/amd64", "clang")
            cross = build.target_environment("windows/arm64", "darwin/amd64", "clang")
            self.assertEqual(native["CGO_CFLAGS"], f"{flags} -O3 {prefix_flag}")
            self.assertEqual(native["CGO_CXXFLAGS"], f"-O1 -std=c++17 -O3 {prefix_flag}")
            self.assertEqual(cross["CGO_CFLAGS"], f"{flags} -DARM64_TARGET=1 -O3 {prefix_flag}")
            self.assertEqual(cross["CGO_CXXFLAGS"], f"-g -O3 {prefix_flag}")

    def test_only_linux_builds_require_shader_compilation(self):
        for target in ("darwin/amd64", "windows/arm64", "linux/arm64"):
            with self.subTest(target=target), tempfile.TemporaryDirectory() as temporary, \
                    patch.object(build.subprocess, "check_output", return_value=json.dumps({
                        "GOHOSTOS": "darwin", "GOHOSTARCH": "amd64", "CC": "clang"})), \
                    patch.object(build.prepare_sources, "prepare"), \
                    patch.object(build, "prepare_windows_cross_headers"), \
                    patch.object(build.prepare_sources, "notice_files", return_value=[]) as notices, \
                    patch.object(build.build_shaders, "prepare") as shaders, \
                    patch.object(build.cross_toolchain, "prepare", return_value=[]), \
                    patch.object(build.prepare_runtime, "prepare", return_value=[]) as runtimes, \
                    patch.object(build, "build_target"), \
                    patch.dict(build.os.environ, {}, clear=False), \
                    contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(build.main(["--targets", target, "--output", temporary]), 0)
                self.assertEqual(shaders.call_count, int(target.startswith("linux/")))
                notices.assert_called_once_with({target.split("/")[0]}, False)
                self.assertEqual(runtimes.call_args.args[0:2], (target, "darwin/amd64"))
                self.assertEqual(runtimes.call_args.args[3:5], ("", False))
                self.assertTrue(runtimes.call_args.kwargs["allow_download"])

    def test_dxbc_is_enabled_only_for_windows_host_building_windows(self):
        for host in ("darwin", "linux", "windows"):
            for target in ("windows/amd64", "windows/arm64", "darwin/amd64"):
                with self.subTest(host=host, target=target), tempfile.TemporaryDirectory() as temporary, \
                        patch.object(build.subprocess, "check_output", return_value=json.dumps({
                            "GOHOSTOS": host, "GOHOSTARCH": "amd64", "CC": "clang"})), \
                        patch.object(build.prepare_sources, "prepare"), \
                        patch.object(build, "prepare_windows_cross_headers"), \
                        patch.object(build.prepare_sources, "notice_files", return_value=[]), \
                        patch.object(build.build_dxbc, "prepare") as dxbc, \
                        patch.object(build.prepare_runtime, "prepare", return_value=[]), \
                        patch.object(build, "build_target") as compile, \
                        patch.dict(build.os.environ, {}, clear=False), \
                        contextlib.redirect_stdout(io.StringIO()):
                    self.assertEqual(build.main(["--targets", target, "--output", temporary,
                                                 "--no-bootstrap", "--tags", "viewer,ffmpeg"]), 0)
                    native_windows = host == "windows" and target.startswith("windows/")
                    self.assertEqual(dxbc.call_count, int(native_windows))
                    expected = "viewer,ffmpeg,d3d11_precompiled" if native_windows else "viewer,ffmpeg"
                    self.assertEqual(compile.call_args.args[-1], expected)

    def test_dxbc_failure_stops_windows_build_before_go_compilation(self):
        with tempfile.TemporaryDirectory() as temporary, \
                patch.object(build.subprocess, "check_output", return_value=json.dumps({
                    "GOHOSTOS": "windows", "GOHOSTARCH": "amd64", "CC": "gcc"})), \
                patch.object(build.prepare_sources, "prepare"), \
                patch.object(build.build_dxbc, "prepare", side_effect=ValueError("FXC failed")), \
                patch.object(build, "build_target") as compile, \
                patch.dict(build.os.environ, {}, clear=False), \
                contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(build.main(["--targets", "windows/amd64", "--output", temporary]), 1)
            compile.assert_not_called()

    def test_windows_header_adjustment_only_for_cross_builds(self):
        original = b"#include <Ws2tcpip.h>\n"
        for host, targets, dry_run, changed in (
                ("windows/amd64", ["windows/arm64"], False, False),
                ("linux/amd64", ["linux/arm64"], False, False),
                ("linux/amd64", ["windows/amd64"], True, False),
                ("linux/amd64", ["windows/arm64"], False, True),
                ("darwin/arm64", ["linux/arm64", "windows/amd64"], False, True)):
            with self.subTest(host=host, targets=targets, dry_run=dry_run), \
                    tempfile.TemporaryDirectory() as temporary, \
                    patch.object(build, "ROOT", Path(temporary)):
                header = build.ROOT / "internal/gamestream/native/third_party/enet/include/enet/win32.h"
                header.parent.mkdir(parents=True)
                header.write_bytes(original)
                build.prepare_windows_cross_headers(host, targets, dry_run)
                expected = original.replace(b"Ws2tcpip", b"ws2tcpip") if changed else original
                self.assertEqual(header.read_bytes(), expected)
                build.prepare_windows_cross_headers(host, targets, dry_run)
                self.assertEqual(header.read_bytes(), expected)

    def test_missing_required_runtime_fails_target_before_publishing(self):
        with tempfile.TemporaryDirectory() as temporary, \
                patch.object(build.subprocess, "check_output", return_value=json.dumps({
                    "GOHOSTOS": "darwin", "GOHOSTARCH": "amd64", "CC": "clang"})), \
                patch.object(build.prepare_sources, "prepare"), \
                patch.object(build.prepare_runtime, "prepare", side_effect=ValueError("runtime is not cached")) as runtime, \
                patch.object(build, "build_target") as compile, \
                patch.dict(build.os.environ, {}, clear=False), \
                contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            result = build.main(["--targets", "darwin/amd64", "--tags", "ffmpeg",
                                 "--no-bootstrap", "--output", temporary])
            self.assertEqual(result, 1)
            self.assertEqual(runtime.call_args.args[3:5], ("ffmpeg", False))
            self.assertFalse(runtime.call_args.kwargs["allow_download"])
            compile.assert_not_called()

    def test_interactive_media_choice_follows_existing_menus(self):
        for choice, tags in (("0", ""), ("1", "ffmpeg")):
            with self.subTest(choice=choice), patch("builtins.input", side_effect=["1", "2", "0", choice]), \
                    contextlib.redirect_stdout(io.StringIO()):
                targets, actual = build.interactive_selection()
                self.assertEqual((targets, actual), (["linux/arm64"], tags))

    def test_interactive_viewer_combines_with_ffmpeg(self):
        with patch("builtins.input", side_effect=["1", "2", "1", "1"]), \
                contextlib.redirect_stdout(io.StringIO()):
            targets, tags = build.interactive_selection()
        self.assertEqual(targets, ["linux/arm64"])
        self.assertEqual(tags, "viewer,ffmpeg")

    def test_optional_feature_numbers_and_labels(self):
        for viewer, media, tags in (("0", "0", ""), ("0", "1", "ffmpeg"),
                                    ("1", "0", "viewer"), ("1", "1", "viewer,ffmpeg"),
                                    ("", "", ""), (" ", "1", "ffmpeg"),
                                    ("1", "", "viewer")):
            output = io.StringIO()
            with self.subTest(viewer=viewer, media=media), \
                    patch("builtins.input", side_effect=["1", "2", viewer, media]), \
                    contextlib.redirect_stdout(output):
                targets, actual = build.interactive_selection()
            self.assertEqual((targets, actual), (["linux/arm64"], tags))
            self.assertEqual(output.getvalue().count("0) No (default)"), 2)
            self.assertEqual(output.getvalue().count("1) Yes"), 2)
        output = io.StringIO()
        with patch("builtins.input", side_effect=["", "", "", ""]), \
                contextlib.redirect_stdout(output):
            self.assertEqual(build.interactive_selection(), (["linux/amd64"], ""))
        titles = ("Select target platform", "Select target architecture", "Include viewer", "Include FFmpeg")
        positions = [output.getvalue().index(title) for title in titles]
        self.assertEqual(positions, sorted(positions))

    def test_default_and_ffmpeg_commands(self):
        for tags in ("", "ffmpeg", "viewer", "viewer,ffmpeg"):
            with self.subTest(tags=tags), tempfile.TemporaryDirectory() as temporary:
                commands = []
                notices = []
                for dependency in ("go-ios", "rootshell-vnc"):
                    notice = Path(temporary) / f"{dependency}-LICENSE"
                    notice.write_bytes(f"{dependency} license\n".encode())
                    notices.append((notice, Path(f"licenses/{dependency}/LICENSE")))

                def compile(args, **kwargs):
                    commands.append(args)
                    Path(args[args.index("-o") + 1]).write_bytes(b"compiled")

                with patch.object(build.shutil, "which", return_value="cc"), \
                        patch.object(build.subprocess, "run", side_effect=compile), \
                        contextlib.redirect_stdout(io.StringIO()):
                    build.build_target("linux/arm64", Path(temporary),
                                       {"CC": "cc"}, tags=tags,
                                       runtime_files=notices)
                for args in commands:
                    if tags:
                        self.assertEqual(args[args.index("-tags") + 1], tags)
                    else:
                        self.assertNotIn("-tags", args)
                self.assertEqual(len(commands), 1)
                self.assertEqual(commands[0][-1], "./cmd/anykvm")
                self.assertTrue((Path(temporary) / "linux-arm64" / "anykvm").is_file())
                for notice, relative in notices:
                    self.assertEqual((Path(temporary) / "linux-arm64" / relative).read_bytes(), notice.read_bytes())

    def test_windows_launcher_is_packaged_and_failed_rebuild_preserves_both_binaries(self):
        with tempfile.TemporaryDirectory() as temporary, \
                patch.object(build.shutil, "which", return_value="cc"), \
                contextlib.redirect_stdout(io.StringIO()):
            output = Path(temporary)
            commands = []

            def compile(args, **kwargs):
                commands.append(args)
                Path(args[args.index("-o") + 1]).write_bytes(b"original")

            with patch.object(build.subprocess, "run", side_effect=compile):
                build.build_target("windows/amd64", output, {"CC": "cc"})
            self.assertIn("-ldflags=-s -w -H=windowsgui", commands[1])
            self.assertEqual(commands[1][-1], "./cmd/launcher")

            def fail_launcher(args, **kwargs):
                if args[-1] == "./cmd/launcher":
                    raise subprocess.CalledProcessError(1, "go")
                Path(args[args.index("-o") + 1]).write_bytes(b"replacement")

            with patch.object(build.subprocess, "run", side_effect=fail_launcher):
                with self.assertRaises(subprocess.CalledProcessError):
                    build.build_target("windows/amd64", output, {"CC": "cc"})
            for name in ("anykvm.exe", "launcher.exe"):
                self.assertEqual((output / "windows-amd64" / name).read_bytes(), b"original")

    def test_rebuild_removes_only_previous_managed_files_and_failure_preserves_bundle(self):
        with tempfile.TemporaryDirectory() as temporary, \
                patch.object(build.shutil, "which", return_value="cc"), \
                contextlib.redirect_stdout(io.StringIO()):
            root = Path(temporary)
            output = root / "output"
            output.mkdir()
            destination = output / "linux-arm64"
            old_lib, jpeg = root / "libavcodec.so.63", root / "libturbojpeg.so.0"
            old_lib.write_bytes(b"ffmpeg")
            jpeg.write_bytes(b"jpeg")

            def compile(args, **kwargs):
                Path(args[args.index("-o") + 1]).write_bytes(b"compiled")

            with patch.object(build.subprocess, "run", side_effect=compile):
                build.build_target("linux/arm64", output, {"CC": "cc"},
                                   runtime_files=[(old_lib, Path("lib") / old_lib.name)])
                custom = destination / "lib/custom.so"
                custom.write_bytes(b"user library")
                build.build_target("linux/arm64", output, {"CC": "cc"},
                                   runtime_files=[(jpeg, Path("lib") / jpeg.name)])
            self.assertFalse((destination / "lib" / old_lib.name).exists())
            self.assertEqual(custom.read_bytes(), b"user library")
            manifest = (destination / ".runtime-files.json").read_bytes()
            with patch.object(build.subprocess, "run", side_effect=subprocess.CalledProcessError(1, "go")):
                with self.assertRaises(subprocess.CalledProcessError):
                    build.build_target("linux/arm64", output, {"CC": "cc"}, runtime_files=[])
            self.assertEqual((destination / "anykvm").read_bytes(), b"compiled")
            self.assertEqual((destination / "lib" / jpeg.name).read_bytes(), b"jpeg")
            self.assertEqual((destination / ".runtime-files.json").read_bytes(), manifest)

    @unittest.skipIf(build.os.name == "nt", "Unix library symlinks")
    def test_runtime_aliases_are_preserved_and_duplicate_entries_are_deduplicated(self):
        with tempfile.TemporaryDirectory() as temporary, \
                patch.object(build.shutil, "which", return_value="cc"), \
                contextlib.redirect_stdout(io.StringIO()):
            root = Path(temporary)
            library = root / "libcodec.so.1.0"
            library.write_bytes(b"shared library")
            alias = root / "libcodec.so.1"
            alias.symlink_to(library.name)

            def compile(args, **kwargs):
                Path(args[args.index("-o") + 1]).touch()

            files = [(library, Path("lib") / library.name), (alias, Path("lib") / alias.name)]
            with patch.object(build.subprocess, "run", side_effect=compile):
                build.build_target("linux/arm64", root, {"CC": "cc"}, runtime_files=files * 2)
            packaged = root / "linux-arm64/lib" / alias.name
            self.assertTrue(packaged.is_symlink())
            self.assertEqual(packaged.read_bytes(), b"shared library")


if __name__ == "__main__":
    unittest.main()
