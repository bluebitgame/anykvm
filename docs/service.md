# Automatic startup and services

## Direct desktop startup

Windows direct launches show a system tray icon by default. Use `-tray=false`
for a console-only run. On macOS, the `anykvm` console executable keeps its
terminal behavior without a tray; `AnyKVM.app` shows a menu bar icon. The
`-tray=true` / `-tray=false` option overrides either default. Linux has no tray.

The Windows tray uses a dual-display outline matching the macOS `display.2`
motif, drawn independently for Windows. It follows the taskbar's light/dark
theme and renders at the taskbar DPI without changing capture DPI awareness.
Both Windows executables also embed the macOS application's blue dual-display
artwork for Explorer and shortcuts. After changing `tools/assets/AnyKVM.icns`,
run `tools/generate_windows_icon.py` with LLVM windres and cvtres to regenerate
the shared ICO and architecture-specific COFF source resources. Normal builds
link those resources without requiring either LLVM utility.

Windows releases include `launcher.exe` beside `anykvm.exe`. Double-click
`launcher.exe` to start the tray application without creating a console window.
Keep both files together. The launcher forwards arguments, uses its own directory
as the working directory, and exits after starting AnyKVM. Startup failures to
create the process appear in a dialog; application logs are available through
the tray menu's **Open log** action. Continue using `anykvm.exe` for command-line
output, redirection, waiting, exit codes and service registration.

The menu provides **Start at login**, **Open log**, **Settings**, and
**Quit**. Settings (Command-comma on macOS) requires an enabled Web listener. Quit
stops listeners and releases capture/input resources before exiting.

Login startup is off until explicitly enabled in the menu or terminal:

```sh
anykvm -autostart enable -config /absolute/path/to/config.yaml
anykvm -autostart status
anykvm -autostart disable
```

These commands exit after updating the current user's next-login startup entry.
The entry retains the executable, absolute configuration path, tray selection,
and `-info` / `-debug` flags. On macOS, use
`/Applications/AnyKVM.app/Contents/MacOS/anykvm -autostart enable` to register
the app, or enable it from the app menu. Enabling from the console executable
keeps the console's no-tray default. Move the executable/app to its permanent
location before enabling startup; enable again after moving it.

Windows stores the entry in `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
as `AnyKVM`. On macOS 13 and later, the app registers itself under **Open at Login** and launches with its default configuration. Remove any old app LaunchAgent manually before enabling Open at Login. The standalone console uses `~/Library/LaunchAgents/com.anykvm.desktop.plist`.
Neither entry restarts an instance after Quit. Service startup remains separate;
disable/uninstall it before using direct startup on the same ports and devices.
Service processes and desktop workers never create a tray.

The macOS app stores its default config in
`~/Library/Application Support/AnyKVM/config.yaml`; console launches retain
`config.yaml` beside the executable. `-config` overrides either location.
The app keeps generated TLS certificates and GameStream pairing state beside
its configuration, and resolves relative paths from that directory. The signed
app bundle contains only application code, libraries and resources.
Tray logs are in `~/Library/Caches/AnyKVM/logs/desktop.log` on macOS and
`%LocalAppData%\AnyKVM\logs\desktop.log` on Windows. Grant macOS screen,
microphone, camera and Accessibility permissions to the app as required by
your selected sources. The app and console executable may need separate grants.

Before starting its listeners, the macOS app checks Screen Recording and
Accessibility permissions. Missing permissions trigger the macOS authorization
requests and a guide with buttons to the corresponding Privacy & Security
settings. Enable AnyKVM there, then quit and reopen the app yourself. Continue
allows configuration or other capture sources without granting these permissions.
The app does not reset existing permissions or relaunch itself. Console-only
runs and services do not show this startup guide.

Client connection/disconnection counts and virtual-desktop restoration results
are recorded even without `-info`. If the physical screen stays dark after a
disconnect, check `desktop.log` for `restoring physical desktop` and the ensuing
restore result; include its timestamp and any `CGError` when reporting the issue.

## Service startup

Keep the executable and runtime libraries in a permanent location, then:

```sh
anykvm -service install -config /absolute/path/to/config.yaml
anykvm -service status
anykvm -service restart
anykvm -service uninstall
```

Omit `-config` to use the platform default (the XDG configuration directory on
Linux, beside the executable on Windows and macOS console builds); see
[configuration files](configuration.md#configuration-files-and-device-discovery).
Installation records executable/configuration/working-directory paths, starts
the service and updates an existing installation. Uninstall retains
configuration, certificates, pairing state and logs.

Stop a background instance before starting a console instance with the same
ports/devices. Service actions cannot perform interactive pairing; complete
[GameStream pairing](gamestream.md#pairing-and-access) in a terminal first.

## macOS

Install as the logged-in user without sudo. A LaunchAgent runs after GUI login;
grant capture/input permissions to the executable.

Logs: `~/Library/Logs/AnyKVM/`.

macOS builds automatically request `USER_INTERACTIVE` QoS for the shared
capture/audio workers and the VNC, RDP, Web and GameStream input/media output
workers, including RDP parallel encoding and native capture/encoding dispatch
queues. This also applies to console runs and needs no sudo or configuration.
Go workers stay on an OS thread and restore its previous QoS before releasing
it. System-managed codec/GPU scheduling remains under macOS control; this
reduces CPU scheduling contention but does not guarantee frames under overload.

## Linux

Install as the desktop user on systemd. The user service follows
`graphical-session.target`; the desktop must provide its environment. This does
not create a headless desktop.

Linux console and service launches use the XDG directories described in
[configuration files](configuration.md#configuration-files-and-device-discovery).
Installation records the current `HOME` and XDG base-directory environment
variables so the service uses the same storage as the installing user. Reinstall
the service to record subsequent environment changes. Existing user files are
not migrated automatically.

Logs: `${XDG_STATE_HOME:-$HOME/.local/state}/anykvm/logs/anykvm.log` and
`journalctl --user -u anykvm.service`.

## Windows

Extract the complete Windows release and double-click `install-service.bat`
beside `anykvm.exe`, then approve the Windows administrator prompt. It installs
the executable and bundled runtime libraries into `%ProgramFiles%\AnyKVM`,
registers and starts the automatic LocalSystem service, and preserves an existing
service's configuration path and contents. New installations use
`%ProgramData%\AnyKVM\config.yaml`: a supplied package `config.yaml` is used if
present; otherwise a physical-desktop configuration with localhost Web access
on port 8080 is created. Open `http://127.0.0.1:8080/settings/` on that machine
to configure access. Installation logs are in
`%ProgramData%\AnyKVM\logs\install-service.log`.

When a complete signed driver package is supplied in `drivers\AnyKVMDisplay`
beside the executable, the same BAT also installs or updates the virtual display
driver using the bundled `install-windows-display.ps1` helper. No WDK or DevCon
installation is required on the destination machine. For a new configuration
without a supplied `config.yaml`, a bundled driver selects `screen:virtual` with
`@30`; existing and supplied configurations remain unchanged. A bundled public
test certificate requires explicit `YES` confirmation before it is trusted in
the machine Root and TrustedPublisher stores. The script does not change boot
policy, Secure Boot or test mode, and never reboots automatically. Windows policy
may still reject a test-signed package; use an appropriately release-signed driver
for distribution. See [driver packaging](windows-virtual-display.md).

The installer creates no firewall rules. Configure the intended listeners and
authentication before enabling LAN access.

Windows processes automatically request AboveNormal CPU priority at startup.
The service also creates desktop and login-user capture workers with this
priority, including replacements after desktop/session transitions. Startup
logs record the PID and actual priority class (0x8000 means AboveNormal);
failures are logged without preventing startup. This policy survives service
restarts and requires no configuration changes.

Install from an Administrator terminal. The LocalSystem service owns the
protocol listeners and authenticated connections. A separate SYSTEM worker in
the active physical console session handles screen capture, input, audio and
cursor capture. The supervisor replaces only that worker when the console
session changes or the input desktop switches between Default and Winlogon.
Existing RDP and Web sessions wait for fresh frames without reconnecting.
Windows login credentials are entered by the remote user through the login
screen. Input that cannot be delivered during a transition is discarded rather
than replayed on the new desktop.

The worker connects through a loopback-only RPC endpoint authenticated by a
random service-lifetime token supplied in the SYSTEM worker's environment.
GPU pointers never cross the process boundary: compressed output is transferred
as access units, and bitmap codecs transfer CPU pixel buffers. This can add
copying overhead to bitmap capture. Ordinary interactive launches and other
operating systems do not use this transport. Desktop clipboard support remains
subject to the platform backend's capabilities.

Logs: `%ProgramData%\AnyKVM\logs\service.log`.

Include `-info` when installing the Windows service to retain connection-stage
diagnostics in worker logs. This records protocol progress and errors without
logging passwords.
