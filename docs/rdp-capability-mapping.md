# GameStream forwarding over RDP

Use standard RDP wire protocols wherever they express the required behavior.
The following audit covers the GameStream-to-RDP forwarding path, including
Moonlight/Sunshine input messages. Codec implementation is a separate concern.

| Capability | Transport | Status in this change |
| --- | --- | --- |
| Physical keyboard | RDP scancode input | Existing |
| Committed UTF-8 text | Convert to standard RDP UTF-16 Unicode input | Added |
| Absolute/relative mouse | Standard RDP pointer/relative input | Existing |
| Side mouse buttons | Standard extended pointer input, capability 0x0004 | Added |
| Horizontal/high-resolution wheel | Standard pointer input, capability 0x0100; 120-unit detents | Added |
| Multitouch and pen | MS-RDPEI v1.0/1.0.1/2.0 on Microsoft::Windows::RDS::Input | Added |
| Resolution, scaling and display layout | MS-RDPEDISP | Existing, no new private message |
| Stereo audio and encoded Opus | RDPSND format negotiation, FreeRDP-compatible 0x704F | Existing |
| H.264/HEVC graphics and recovery | RDPGFX and existing standard refresh requests | Existing |
| Network estimates, frame/queue/QoE feedback | RDP Auto-Detect and RDPGFX ACK/QoE | Existing standard mechanisms; not an exact encoder-budget API |
| Abstract controller reports and device feedback | gamestream.gamepad | Extended |
| Explicit server cursor composition | gamestream.cursor | Existing |
| Explicit session FPS/video-payload bitrate targets | gamestream.video | Added |

There is no anykvm.input private channel. Unicode, mouse and digitizer events
must never be placed on the private gamepad channel.

MS-RDPEUSB redirects actual USB device transactions. Moonlight supplies logical
controller events, including Bluetooth/OS-provided controllers, rather than USB
descriptors and URBs. USB redirection is therefore not a direct replacement for
the abstract controller transport. This change does not install a virtual
controller driver. A final HID backend must implement each advertised feature.

MS-RDPEI supports pressure, orientation, contact rectangles and pen tilt. It
does not carry every source-specific pen attribute (for example hover distance
and pen contact-area axes), or three independent pen buttons: map supported
fields and retain standard compatibility. Only one simultaneous pen is enabled;
touch contacts are bounded at 32 and IDs are remapped without truncation.
Unsupported/pending digitizers use primary-pointer mouse fallback. Disconnect,
DVC close, cancellation and Target changes release injected contacts and buttons.
Windows service input stays in the active desktop worker, not session 0.

Unsupported horizontal wheels are not turned into vertical scrolling. Backends
without high-resolution scrolling retain complete vertical detents. Saved Target
mouse policy remains authoritative when a pointer is represented as a mouse.

HDR/10-bit and additional AV1 implementation are outside the selected forwarding
scope. Multichannel audio remains outside the previously selected stereo scope.

## References

- [Moonlight input records](https://github.com/moonlight-stream/moonlight-common-c/blob/master/src/Input.h)
- [Moonlight client capabilities and callbacks](https://github.com/moonlight-stream/moonlight-common-c/blob/master/src/Limelight.h)
- [MS-RDPEI overview](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-rdpei/eff22485-b00b-4483-95c4-9253cfa36dd8)
- [RDP input capabilities](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-rdpbcgr/b3bc76ae-9ee5-454f-b197-ede845ca69cc)
- [MS-RDPEUSB overview](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-rdpeusb/4d28161d-a4c7-4951-873a-a7d969a4cd00)
