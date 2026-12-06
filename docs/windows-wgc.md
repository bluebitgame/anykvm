# Windows Graphics Capture

`video.backend` selects the capture API for a Windows screen:

```yaml
targets:
  - name: Desktop
    video:
      source: screen:0
      backend: wgc
      cursor: client
```

Omit `backend` to prefer WGC with DXGI fallback for every output codec,
including JPEG, raw pixels and GameStream. Physical and virtual screens use
the same default. `backend: dxgi` retains its existing explicit Desktop
Duplication selection; `backend: wgc` retains its explicit WGC preference.
WGC does not provide DXGI dirty/move metadata. WGC requires Windows 10 version 2004 (build 19041)
or newer because cursor exclusion is mandatory for `cursor: client`. WGC is
not available for cameras or network sources. For `screen:virtual`, the SYSTEM
worker owns the display and passes its identity to the login-user helper;
interactive capture opens that same virtual display locally.
Restart the service after enabling WGC or changing its helper encoding settings.

## Service architecture

The service continues to own protocol listeners in session 0. Its SYSTEM
desktop worker retains input, clipboard, audio and DXGI fallback capture.
On the Default desktop, the supervisor additionally starts a capture-only
helper with the console user's token from `WTSQueryUserToken` and that user's
environment. It never substitutes the service's SYSTEM token for the user.

The helper receives a separate loopback RPC endpoint and random capability,
plus an explicit set of encoding flags. It receives no service configuration
path or authentication passwords. Its RPC surface exposes only `Video`,
`CloseVideo` and `Keyframe`. The capability is replaced before each launch;
the old connection is revoked. A kill-on-close job ties the helper to the
supervisor. The shutdown event grants the selected user synchronization access
only, while SYSTEM retains control.

Only requests selecting WGC use the helper. The service may create an idle
helper before codec negotiation; this does not start capture. Input stays on the SYSTEM
broker, including input to elevated windows. On a lock/UAC desktop transition,
the user helper exits when it loses access to the input desktop; the supervisor
also stops it before starting the Winlogon worker. Video falls back to the
SYSTEM DXGI worker without intentionally replacing the remote protocol
connection. On return to Default, a user helper is started again. Backend
changes close the old capture and allocate a new capture ID/encoder.

A missing login user or helper, WGC initialization failure, initial-frame
timeout, capture error or RPC timeout selects DXGI. Helper capture errors use
a ten-second retry cooldown. The first-frame timeout is five seconds; a helper
RPC is bounded at three seconds. These are recovery bounds, not promises of
instantaneous visual transitions. Repeated helper startup failure is retried
after ten seconds.

## Native path

The backend creates a monitor capture item and a two-frame free-threaded WGC
pool on a dedicated native MTA thread. Frame notifications wake a bounded wait;
the consumer drains stale buffered frames. `cursor: client` disables WGC cursor
capture, while `cursor: remote` includes the system cursor in the video.
GameStream temporarily always includes the cursor, ignoring `video.cursor`,
until Moonlight supports explicit local-cursor selection. Switching to another
protocol restores the configured cursor mode.
Frame surfaces feed the existing D3D11 shared-texture and encoding path rather
than adding a CPU readback. As with the existing service path, encoded data (or
requested raw pixels) crosses IPC; GPU handles do not cross the worker boundary.

WGC does not use DXGI move/dirty metadata. A monitor size change causes capture
reopen. System-relative frame timestamps are converted to the existing QPC
time base. Windows may display a capture border; this implementation does not
request border suppression.

## Interactive launches

An interactive non-service launch follows the same WGC-first default and
also honors `video.backend: wgc`, using WGC
inside the current process under the launching user's identity. It does not
spawn a second helper. WGC initialization failure falls back locally to DXGI;
a WGC frame error causes capture reopen with a ten-second WGC retry cooldown.
Before opening WGC, the native backend checks the OS version, process identity,
input desktop and thread desktop. Old OSes, SYSTEM and non-Default or
inaccessible input desktops go directly to DXGI without attempting WGC.
The capture-only service helper instead reports failure to its parent, which
owns the privileged DXGI fallback. An ordinary interactive user cannot be
assumed to capture the lock/UAC secure desktop even with DXGI.
An active WGC capture checks input-desktop availability before consuming frames
and requests capture reopen when the desktop becomes unsuitable. Interactive
DXGI fallback periodically checks eligibility and retries WGC after the cooldown
when the normal desktop is available again. An explicit DXGI setting never
performs these WGC retries.

## Frame-ready notifications

WGC FrameArrived signals the existing CaptureReady interface through a coalescing
channel. Early arrivals schedule a cadence-deadline wake so the final desktop
update is not lost when the source becomes idle. Service video requests consume
these notifications in the login-user helper, with a bounded 100 ms idle wait
for close/keyframe and desktop recovery responsiveness. Native callback removal
is synchronized before releasing its Go handle.

For controlled comparison, `ANYKVM_WGC_NOTIFY=0` retains the previous polling
path; the default enables notifications. `ANYKVM_QSV_ASYNC=0` selects synchronous
QSV independently. These controls and explicit video timing controls are passed
to the isolated helper without forwarding service credentials.

FrameArrived runs natively (SetEvent only), while a separate interruptible
waiter relays notifications to Go so acquisition and notification events stay
independent. Service idle waits release the video state lock and can be
interrupted by keyframe or close requests.
