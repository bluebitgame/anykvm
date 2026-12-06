# Windows virtual desktop

For `video.source: screen:virtual`, build, sign and install the experimental
[AnyKVM display driver](../drivers/windows/AnyKVMDisplay) separately on Windows.
The application build does not build or sign the driver package automatically.

## Combined service and driver installer

To distribute a previously built and signed driver with the service installer,
place these files in the extracted Windows application package:

```text
anykvm.exe
install-service.bat
install-windows-display.ps1
drivers/
  AnyKVMDisplay/
    AnyKVMDisplay.inf
    AnyKVMDisplay.dll
    AnyKVMDisplay.cat
    AnyKVMDisplay.cer       (public certificate for a test-signed package only)
```

Include the application's runtime folders and the driver's license files too.
The Windows application build copies the BAT and PowerShell helper, but driver
building/signing remains separate. Copy the complete signed package from the
driver build output; never modify its INF or DLL after signing the catalog.
Do not ship a signing private key.

Double-click `install-service.bat` and approve Windows elevation. A public test
certificate requires typing `YES` before the installer trusts it. The installer
creates the root device through SetupAPI and installs the package through the
in-box PnPUtil, so target machines need neither WDK nor DevCon. Existing AnyKVM
devices are updated without creating duplicates. A new configuration uses
`screen:virtual` at `@30` when a driver is bundled; existing/supplied configurations
are preserved. No monitor is created until a client connects. Restart manually
if Windows requests it. Driver loading remains subject to Windows signing policy;
the BAT never changes Secure Boot, test mode or other boot settings.

The PowerShell helper also needs an Authenticode signature. On the build machine,
after copying the final helper and driver package, run:

```powershell
.\tools\sign_windows_installer.ps1 -ReleaseDirectory .\build\releases\windows-amd64
```

This uses the installed private key matching the bundled public test certificate.
For production, supply `-CertificateThumbprint` for the release code-signing
certificate instead. Sign again after rebuilding or changing the helper. Never
copy its private key to the destination machine. The BAT establishes the approved
certificate trust before loading the signed helper; otherwise AllSigned could
block the helper before its own certificate-import code runs. The installer does
not change the destination's execution policy or Group Policy.

## Connection and restoration

On connection, AnyKVM creates a virtual monitor, makes it primary and disables
physical outputs. Disconnect restores the saved desktop layout. Only one target
or process can own the virtual monitor at a time. This uses the existing Windows
login session, not a separate user session.

Dimensions are 2..8192 pixels and refresh rates 1..240 Hz, subject to GPU/OS
support. Use even dimensions for video encoding. Empty `video.mode` follows
RDP/GameStream client dimensions, otherwise defaults to 1920x1080 at 60 Hz.
A fixed mode overrides client size. Windows DPI scaling stays unchanged.
For Moonlight, Target `@FPS` is a ceiling. The virtual refresh rate and screen
capture cadence follow the negotiated client FPS up to that ceiling: `@60` with
a 30 FPS client uses 30 Hz, and `@30` with a 60 FPS client uses 30 Hz. Without a
Target FPS limit, 30/60 FPS clients select 30/60 Hz. Fixed dimensions still use
the negotiated, bounded refresh rate.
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
   test computer. `pnputil /add-driver /install` alone does not create the root
   device; the helper creates it through SetupAPI. An optional `-DevconPath`
   can still select DevCon from the WDK instead.

2. Run the installation script in administrator PowerShell, supplying the actual
   package and certificate paths:

   ```powershell
   .\tools\install_windows_display.ps1 `
     -DriverDirectory .\build\drivers\windows-amd64\Release `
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

On Windows 10 the INF explicitly registers the in-box `WUDFRd.sys` reflector
service. `WUDFRD.inf` Include/Needs directives require newer Windows versions
and must not be used as the only registration path for Windows 10. WDK INF
verification can emit warning 2084 for the in-box reflector reference; the
reflector is supplied by Windows and is not copied in the driver package.

The build helper discovers 64-bit MSBuild to load the matching WDK INF
verification library.

Keep `ClassVer=2.0` in the INF. On this Windows 10 host, omitting it allowed the
UMDF DLL to load with PnP Code 0 while leaving `IndirectKmd` out of the actual
device stack. Adapter initialization then remained incomplete and control
requests returned Win32 21. Check `DEVPKEY_Device_Stack` for `IndirectKmd` and
verify real monitor creation and frame processing; Device Manager status alone
does not establish that the display works.

During monitor removal, stop the swap-chain worker before departing the monitor.
Custom control requests move to a manual queue and a passive work item; monitor
changes wait for delivered IddCx queue requests to finish before departure. File
cleanup uses the same queue barrier. Keep device synchronization set to None:
WDF class-extension file callbacks do not support inheriting device-level
synchronization. Callback-local locks alone do not cover class-extension work
before or after the driver's assign/unassign callbacks.

Virtual activation verifies the current adapter/target, source mode and origin
against the active display topology on every open. It requires the virtual
output to remain the only active output at (0,0) for a short settling interval,
reapplying takeover if asynchronous Windows restoration changes the layout.
The cached active flag alone does not establish that the virtual output is
still primary after a reconnect.

Each active mode commit enables the IddCx hardware cursor plane. Otherwise
Windows defaults to software cursor composition, baking the pointer into the
desktop texture so the capture hide-cursor option cannot remove it. Cursor
shapes remain on AnyKVM's separate User32/protocol cursor path. The driver owns
the cursor notification event for the monitor lifetime and reapplies the setup
after mode changes.

Connect with RDP or GameStream, then disconnect and confirm that the physical
displays, primary display and layout return. Check resizing and reconnecting on
the intended GPU before relying on virtual-display access remotely.

After deploying the intended driver, the opt-in secondary-monitor regression can
exercise mode changes and both removal paths without taking over physical
outputs. Run it from an interactive Windows console while no virtual target is
in use:

```powershell
$env:ANYKVM_TEST_WINDOWS_IDD_STRESS='1'
go test ./internal/capture -run '^TestIDDDriverSecondaryMonitorLifecycle$' -count=1 -v
Remove-Item Env:ANYKVM_TEST_WINDOWS_IDD_STRESS
```

It creates 48 modes across 24 connect/disconnect cycles, requires new rendered
frames after each mode change, and verifies the physical layout after removal.
It paints only a small fixture window on the secondary output and does not read
desktop pixels back to the CPU. Normal test runs compile this fixture without
running its display-changing operations.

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
