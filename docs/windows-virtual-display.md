# Windows virtual desktop

For `video.source: screen:virtual`, build, sign and install the experimental
[AnyKVM display driver](../drivers/windows/AnyKVMDisplay) separately on Windows.
The application release does not include a signed driver package.

## Connection and restoration

On connection, AnyKVM creates a virtual monitor, makes it primary and disables
physical outputs. Disconnect restores the saved desktop layout. Only one target
or process can own the virtual monitor at a time. This uses the existing Windows
login session, not a separate user session.

Dimensions are 2..8192 pixels and refresh rates 1..240 Hz, subject to GPU/OS
support. Use even dimensions for video encoding. Empty `video.mode` follows
RDP/GameStream client dimensions, otherwise defaults to 1920x1080 at 60 Hz.
A fixed mode overrides client size. Windows DPI scaling stays unchanged.
Forced termination relies on Windows to recover a remaining display; normal
disconnect is preferred when restoring the exact previous layout.

## Build a test driver

On a Windows development machine install Visual Studio with C++ desktop tools,
the matching Windows SDK and WDK integration, and the Spectre-mitigated C++
libraries for the target architecture. The project targets UMDF 2.25 / IddCx 1.4
(Windows 10 1903 or later). Use a current Windows 10/11 test system.

From the repository root in Developer PowerShell:

```powershell
.\tools\build_windows_display.ps1 -Architecture amd64
# For an ARM64 host:
.\tools\build_windows_display.ps1 -Architecture arm64
```

Output goes to `build/drivers/windows-amd64/Release` or
`build/drivers/windows-arm64/Release`, including the WDK-produced INF, DLL,
catalog, and test certificate. The default MSBuild signing mode is `TestSign`.
The application remains a separate build in `build/releases/windows-<arch>`:

```powershell
python tools/build.py --targets windows/amd64
```

Release signing is separate from test signing. Build with `-SignMode Off` when
preparing a package for a controlled release signing pipeline; do not modify the
INF or DLL after signing its catalog. Production distribution should use an appropriate release signing process;
a development certificate does not provide Microsoft verification.

## Install a self-signed test package

Safe Mode is not required. Start with normal Windows and explicit trust of the
self-signed certificate. UMDF user-mode drivers and kernel-mode drivers have
different signing requirements; do not assume that every UMDF test package needs
Secure Boot disabled or Windows test mode. Whether local certificate trust is
sufficient for this IDD must be verified on the target Windows version and policy.

1. Copy the entire built driver package and its `.cer` test certificate to the
   test computer. Locate `devcon.exe` of the test computer's architecture in the
   WDK tools. `pnputil /add-driver /install` alone does not create the root device.

2. Run the installation script in administrator PowerShell, supplying the actual
   package, DevCon and certificate paths:

   ```powershell
   .\tools\install_windows_display.ps1 `
     -DriverDirectory .\build\drivers\windows-amd64\Release `
     -DevconPath 'C:\path\to\x64\devcon.exe' `
     -TestCertificate 'C:\path\to\AnyKVMDisplay.cer'
   ```

   The certificate argument explicitly imports that public certificate into
   `LocalMachine\Root` and `LocalMachine\TrustedPublisher`. Do not copy a signing
   private key to the test machine. The script installs `Root\AnyKVMDisplay`, or
   updates it if already present. It does not change boot settings or reboot.
   Restart if Windows requests it.

3. Verify that Device Manager lists **AnyKVM Virtual Display** under Display
   adapters without an error. No additional screen should exist until a remote
   client connects to a virtual target.

If installation or loading fails because the signature is rejected, inspect
`%windir%\inf\setupapi.dev.log` and the Windows Code Integrity event log. For a
development test system that requires the Windows test-signing policy, enable it
from an administrator terminal and restart:

```powershell
bcdedit /set testsigning on
```

Test mode still boots the normal desktop. If Secure Boot policy blocks that
command, changing Secure Boot in UEFI may be required for this test workflow.
Before changing firmware/boot settings, account for BitLocker protection and
have its recovery key available. These changes are conditional test-machine
setup steps, not actions performed by the installer.

```yaml
targets:
  - name: Windows virtual desktop
    video:
      source: screen:virtual
      mode: "" # Follow RDP/GameStream client dimensions.
    hid:
      device: auto
    audio:
      source: auto
```

After installation the Web source picker exposes **Virtual display (AnyKVM IDD)**.
The driver stays installed between connections; clients create/remove monitors
through the AnyKVM control interface without reinstalling the package.

## Check the installation

Connect with RDP or GameStream, then disconnect and confirm that the physical
displays, primary display and layout return. Check resizing and reconnecting on
the intended GPU before relying on virtual-display access remotely.

## Remove the device

Disconnect clients and stop AnyKVM before removing the driver device:

```powershell
.\tools\install_windows_display.ps1 `
  -DriverDirectory .\build\drivers\windows-amd64\Release `
  -DevconPath 'C:\path\to\x64\devcon.exe' -Uninstall
```

This removes the root device and leaves its package in the Driver Store. Device
Manager can also uninstall **AnyKVM Virtual Display**. To remove the package,
identify its exact `oemNN.inf` using `pnputil /enum-drivers`, then run
`pnputil /delete-driver oemNN.inf /uninstall`. Once no test drivers are needed,
disable test mode if it was enabled with `bcdedit /set testsigning off` and restart. Restore Secure
Boot if it was disabled for testing. Remove the specific test certificate from
the two local-machine certificate stores when it is no longer needed.
