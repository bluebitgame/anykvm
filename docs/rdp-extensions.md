# Private RDP feature channels

AnyKVM's RDP client and server support three independently negotiated dynamic
virtual channels. They are general RDP features; GameStream forwarding is one
consumer. No Microsoft plugin or private protocol compatibility is required.

| Channel | Capabilities |
| --- | --- |
| `gamestream.gamepad` | Controller snapshots and two-motor vibration |
| `gamestream.cursor` | Session-scoped requests/results for cursor composition |
| `gamestream.video` | Session-scoped target FPS and video payload bitrate |

Names are lowercase and matched exactly. Both peers need the `gamestream.*`
names to negotiate these optional channels. The server initiates each DVC Create,
sends a server hello, and waits for the client hello. Only common capabilities
are enabled. A missing or rejected channel leaves standard RDP usable. A bad
message disables its channel, without disabling the other channel or graphics,
audio, keyboard/mouse, clipboard or drives. There is no RdpGamepad fallback.

## Version 1 framing

All integers are little-endian. The 12-byte message header contains ASCII
`AKRD`, u8 framing version (1), u8 message type, u16 flags (zero), and u32 total
size including the header. Maximum size is 1024 bytes. DVC fragments are bounded
and reassembled before validation. Unknown message types are ignored after
successful negotiation; malformed framing, repeated hellos and wrong-direction
messages disable that channel.

| Type | Value | Payload |
| --- | --- | --- |
| Server hello | 1 | u16 minimum version, u16 maximum version, u32 capabilities, u16 slots, u16 zero |
| Client hello | 2 | Same layout, agreed version/capabilities/slot limit |
| Controller snapshot | 16 | u16 count, u16 zero, one 16-byte record per slot |
| Vibration | 17 | u16 index, u16 left motor, u16 right motor, u16 zero |
| Cursor request | 32 | u32 request ID, u32 enabled (0/1) |
| Cursor result | 33 | u32 request ID, u32 result |
| Video request | 48 | u32 request ID, u32 FPS, u32 bitrate (kbps), u32 zero |
| Video result | 49 | u32 request ID, u32 result, u32 effective FPS, u32 effective bitrate (kbps) |

Capability bits are controller snapshots=1, vibration=2, cursor composition=4,
and video encoding=8.
The gamepad channel allows bits 1/2 and negotiated controller extension bits
(described below); the cursor channel allows bit 4. Client hello
selects their intersection and a maximum of 16 controller slots. No unnegotiated
feature is sent. Cursor results are applied=0, unsupported=1, failed=2. Results
echo their request ID so a delayed response cannot confirm a newer request.

## Video encoding policy

The video channel negotiates only capability 8 with zero controller slots.
Requests accept FPS 1..240 and video payload bitrate 100..1000000 kbps. The
server applies Target FPS and configured RDP bitrate ceilings and reports the
accepted values. Result codes are applied=0, unsupported=1 and failed=2; failed
results carry zero FPS/bitrate. Request IDs correlate results, and an applied
result cannot exceed the corresponding requested FPS or bitrate. Unknown or
unsupported peers retain normal RDP operation.

Policies affect only the controlling session. Native capture is reopened with
its accepted FPS/bitrate outside the protocol reader; fallback video encoding
uses the same bitrate. Saved configuration is unchanged. A closed video channel
restores the session defaults; a new session starts without an old override.
Only locally controlled desktop encoders support application in this version;
remote capture sources, capture cards and bitmap codecs report unsupported.
The accepted values are encoder targets, not a constant-frame-rate guarantee or
a strict cap on every individual VBR picture. Audio, FEC and headers are extra.

GameStream forwards its negotiated video budget through its RDP capture source.
When no budget has been accepted (legacy, pending, unsupported or failed), it
preserves the source's encoded pictures/timestamps without applying the
client's preferred FPS or automatic bitrate pacing. Explicit GameStream
`pacing_mbps` still limits sending. Codec/chroma compatibility, encryption,
packetization and FEC remain negotiated and validated. This fallback can exceed
the client's requested bandwidth; it does not transcode or discard reference
pictures. An accepted policy restores normal client-budget pacing.

## Controller extension records

Additional capability bits are 0x40 controller identity, 0x80 controller touch,
0x100 motion, 0x200 battery, 0x400 trigger rumble, 0x800 sensor reporting control,
0x1000 RGB LED and 0x2000 adaptive triggers. Each is negotiated separately.
Bits 0x10/0x20 are reserved in AKRD; touch/pen use standard MS-RDPEI instead.

Types 64 (client input), 65 (server feedback), and 66 (client reset, empty)
carry these capabilities on `gamestream.gamepad` only. Types 64/65 start with a u8
record kind and three zero bytes followed by the following little-endian data.
Floats are IEEE-754 binary32. Normalized coordinates and pressure are 0..1;
non-finite values, wrong lengths/reserved bits and wrong directions are rejected.

| Kind | Data |
| --- | --- |
| 3 identity | u8 controller, u8 type (unknown/Xbox/PlayStation/Nintendo/Steam), u16 device capabilities, u32 supported buttons |
| 4 touchpad | u8 controller, u8 event, u8 zero, u8 touchpad (0/1), u32 pointer ID, float x/y/pressure |
| 5 motion | u8 controller, u8 type (1 accel m/s², 2 gyro deg/s), u16 zero, float x/y/z |
| 6 battery | u8 controller, u8 state (0..5), u8 percentage (0..100, 255 unknown), u8 zero |
| 7 trigger rumble | u16 controller, u16 left/right amplitude |
| 8 sensor control | u16 controller, u16 reporting Hz (0 stops, maximum 1000), u8 type (1/2) |
| 9 LED | u16 controller, u8 red/green/blue |
| 10 adaptive triggers | u16 controller, u8 flags (right=4/left=8), u8 left/right effect types, 10-byte left/right opaque effect payloads |

Controller indices are 0..15. Device capability bits follow the logical
Moonlight controller description (analog triggers=1, rumble=2, trigger rumble=4,
touchpad=8, accel=16, gyro=32, battery=64, RGB LED=128, second touchpad=256).
Touch event values are hover=0, down=1, up=2, move=3, cancel=4,
button-only=5, hover-leave=6, cancel-all=7. Adaptive feedback is sent only to
PlayStation-type clients; motor effects also honor client haptics enablement.
Sensor requests do not depend on motor enablement. Feedback is bounded and
fenced against stale Target/session callbacks. Input queues retain transitions.

The internal HID digitizer records (kinds 1/2) are not AKRD messages. Their
28-byte touch/pen layouts preserve source normalized parameters before standard
RDPEI conversion. See [capability mapping](rdp-capability-mapping.md) for the
standard/private split and representational limits.

Controller records contain u8 index, u8 connected (0/1), u8 left trigger, u8
right trigger, u32 button flags and four i16 stick axes (left X/Y, right X/Y).
Each snapshot contains all negotiated slots in ascending index order. Disconnect
records release that slot and ignore control values. No XInput button filtering
or four-controller limit is imposed by this transport.

Snapshots are pushed on changes; connected controllers refresh at least once
per second. Queues are bounded at 128 snapshots. Only adjacent motion/trigger
updates with unchanged buttons and connection flags may coalesce. A receiver
releases controllers after 2.5 seconds without snapshots. Transport close, DVC
close and Target changes release held controllers and detach feedback callbacks.

## Cursor behavior and limits

The client can request that a capable server include the cursor in its captured
pixels. The server changes a session override, applies it through its capture
backend, and acknowledges the result. Saved Target configuration is unchanged.
The separate RDP pointer is hidden while the local capture override is active;
release/disconnect restores the configured policy. Capture restarts run outside
the protocol reader and keyboard/mouse input queue.

An RDP capture source forwards this request through its own cursor DVC. For
example, GameStream requests cursor inclusion on an AnyKVM RDP source without
requiring local video decoding/re-encoding. Ordinary Windows RDP servers do not
automatically gain this capability: both ends need an implementation of the
private channel. Unsupported capture backends return no composition capability.
Linux KMS currently omits the cursor plane and does not advertise composition.

The channels carry data and requests. Actual gamepad injection into a local OS
still needs a capable HID backend/virtual-device implementation. This feature
does not install a kernel driver or software on saved remote Targets.
