# AnyKVM Display Driver

An AnyKVM-owned, on-demand UMDF/IddCx monitor for `screen:virtual`. The control
interface publishes one exact client mode, returns the OS-assigned adapter LUID
and target ID, and ties the monitor's lifetime to its owning file handle.
No third-party VDD installation or configuration is used.

See [installation, signing and validation](../../../docs/windows-virtual-display.md).
Build with `tools/build_windows_display.ps1` on a Windows WDK development machine.
The Go application's cross-build does not build or sign this driver.

`Driver.cpp` and `Driver.h` adapt Direct3D and swap-chain handling from Microsoft's
[IndirectDisplay sample](https://github.com/microsoft/Windows-driver-samples/tree/f4c1ff842b6a0001152f44cb61788b216a1c7627/video/IndirectDisplay).
These sources are distributed under the included
[Microsoft Public License](LICENSE-MS-PL.txt), with Microsoft copyright notices
retained. The AnyKVM monitor lifecycle and control protocol replace the sample's
fixed EDID monitors and automatic monitor creation.
The shared `Protocol.h` is dual-licensed under GPL-3.0-or-later or MS-PL so the
application and the separate driver can use their respective licenses.
