"""Exercise the real macOS audio worker using deterministic OS substitutes.

Requires a C compiler (CC, cc, or the cached Windows LLVM-MinGW compiler).
Outputs stay in build; this does not launch AnyKVM or access the service.
"""
import os
from pathlib import Path
import shutil
import subprocess
import unittest


class NativeAudioPacerTests(unittest.TestCase):
    def test_native_sender_faults(self):
        root = Path(__file__).resolve().parents[1]
        output = root / "build" / "gamestream-audio-platform-recovery" / "native-fixture"
        output.mkdir(parents=True, exist_ok=True)
        shim = output / "include"
        for name in ("pthread.h", "pthread/qos.h", "mach/mach.h", "mach/mach_time.h",
                     "mach/thread_policy.h", "sys/socket.h", "netinet/in.h", "unistd.h"):
            path = shim / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("/* Platform declarations supplied by audio_pacer_platform.h. */\n")
        compiler = os.environ.get("CC") or shutil.which("cc")
        if not compiler and os.name == "nt":
            compiler = str(root / "build/toolchains/llvm-mingw-20260616-windows-amd64/bin/gcc.exe")
        self.assertTrue(compiler, "A C compiler is required for native sender regression coverage")
        source = root / "internal/gamestream"
        fixture = root / "internal/gamestream/testdata"
        executable = output / ("audio-pacer-faults.exe" if os.name == "nt" else "audio-pacer-faults")
        command = [compiler, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
                   "-I" + str(shim), "-I" + str(fixture), "-I" + str(source),
                   str(fixture / "audio_pacer_faults.c"), "-o", str(executable)]
        compiled = subprocess.run(command, capture_output=True, text=True, timeout=60)
        (output / "compile.log").write_text(compiled.stdout + compiled.stderr)
        self.assertEqual(compiled.returncode, 0, compiled.stdout + compiled.stderr)
        result = subprocess.run([str(executable)], capture_output=True, text=True, timeout=10)
        (output / "run.log").write_text(result.stdout + result.stderr)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("PASS: 9 native audio sender fault scenarios", result.stdout)


if __name__ == "__main__":
    unittest.main()
