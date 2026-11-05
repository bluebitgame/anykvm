# RDP graphics server

AnyKVM's Go RDP server publishes the active target through TLS and RDPGFX.
It supports AVC420 H.264, RemoteFX Progressive, Planar YCoCg420 and ClearCodec,
plus keyboard/mouse, cursor, audio, clipboard and client-drive access.
Authentication and graphics negotiation complete before control takeover.
For the upstream RDP capture source, see [network sources](network-sources.md).

## Connection and configuration

RDP is disabled by default. Add the listener to a
[configured target setup](configuration.md#local-desktop-example), with a
nonempty account/password:

```yaml
rdp:
  addr: ":3389"
  username: anykvm
  password: REPLACE_WITH_A_PRIVATE_PASSWORD
  codecs:
    avc: true
    progressive: true
    planar: true
    clearcodec: true
    hevc: false
  profile: balanced
```

After [build preparation](build.md), run
`anykvm -config /path/to/config.yaml` and connect to port 3389. Listener and
account settings come from YAML. Credentials are AnyKVM credentials, independent
of OS login and VNC/Web accounts. Certificate selection follows the shared
[authentication and TLS settings](configuration.md#authentication-and-tls).

The server supports NLA/CredSSP and TLS clients with password authentication.
Kerberos, smart cards, Remote Credential Guard, an interactive Windows logon
screen, and unencrypted RDP are unsupported.

## Codec selection

H.264, RemoteFX Progressive, Planar and ClearCodec are enabled by default, in
that priority order. Disable other entries under `rdp.codecs` to force a codec.
Only codecs supported by the connected client can be selected. If capture or
encoding fails to initialize, AnyKVM tries the next enabled, compatible codec.
A configuration allowing only one codec has no fallback.

- H.264 uses 8-bit 4:2:0 video. `rdp.bitrate` sets host encoding kbps; 0 lets the
  encoder choose. Passthrough retains the source bitrate.
- RemoteFX Progressive sends lossy tiles. Set `rdp.profile` to `balanced`
  (default) to refine the picture in stages, or `simple` to send it in one update.
  Reconnect after changing the profile. `rdp.quant` accepts 6–15 (0 uses 6).
  Higher values reduce quality. Replace the obsolete `rdp.refine` key with
  `rdp.profile` when upgrading.
- Planar uses lossy YCoCg420. ClearCodec preserves RGB pixels. Both use RLE by
  default. Set `rdp.rle: false` to disable it for subsequent updates, which can
  increase bandwidth.
- To enable GPU Progressive or 4:4:4 output, open the
  [encoder settings](configuration.md#web-settings-editor) and reconnect.

### HEVC

`rdp.codecs.hevc: true` enables experimental 8-bit HEVC. Enable another codec
as a fallback. For HEVC444 also set `yuv444: true`. Selection prefers HEVC444,
HEVC420, H.264, Progressive, Planar, then ClearCodec according to client and
encoder support. Native HEVC444 requires compatible VideoToolbox hardware on
macOS or NVENC on Windows. HDR, 10-bit video and AVC444 are unsupported.

## Video, display and flow control

Physical screen capture does not change the host desktop mode. `video.mode`
dimensions limit output resolution; omitted dimensions add no configured ceiling.
Content is fitted to the client while preserving aspect ratio. Compatible
compressed sources can pass through; other formats need a matching decoder and
encoder. H.264 output requires even dimensions.

`screen:virtual` follows client resolution when `video.mode` has no fixed size.
RDP does not provide a refresh rate, so set `@FPS` when the default 60 Hz is
unsuitable. macOS virtual desktops also follow client DPI using 1x/2x density.
See [capture setup](capture.md). Only one monitor is supported.

In Windows App for Windows, enable **Update the resolution on resize** under
**Single display**. **Fit session to window** only scales the existing desktop.
Slow network connections or client decoding can reduce delivered frame rate;
source capture FPS is not the same as displayed FPS.

## Input and cursor

Slow/fast-path input supports scan codes, Unicode (including surrogate pairs),
three mouse buttons and vertical wheel. Local macOS/Windows inject Unicode
text; other HID backends fall back to US-layout ASCII. Held keys/buttons are
released on disconnect or takeover. Horizontal scrolling and extra buttons are
unsupported.

On macOS, `rdp.auto_shortcut_mapping: true` maps left-Control C/X/V/A/Z/F/W/+/-
back to Command for clients reporting Mac/iOS. Other known client OS values
swap left Alt and left Win to Command/Option positions. Right modifiers and
unspecified client OS values retain their meanings. Set the option to `false`
and restart/reconnect to disable mapping. Other server OSes do not apply it.

Use `video.cursor: client` to display the cursor separately from the video.
RDP clients support cursor sizes up to 96×96.

## Audio, clipboard and client drives

Enable local sound playback in the viewer to receive 48 kHz stereo PCM.
Select the audio source in the [target configuration](configuration.md#local-desktop-example).
Microphone redirection is unsupported.

### Clipboard and file transfer

Enable Clipboard in the viewer and reconnect. macOS supports text, HTML/RTF,
images and files. Other hosts require a clipboard backend. Set
`rdp.clipboard: false` to disable sharing. For each of `rdp.clipboard_options`
(`text`, `richtext`, `images`, `files`), set 0 for off, 1 for client to server,
2 for server to client or 3 for both (default). Restart after changing policy.

Copy files between Finder and the client's file manager using copy and paste.
The client must support streaming file transfers. A selection can contain up
to 1,024 entries, each file up to 2,147,483,647 bytes. Use ordinary files and
directories with Windows-compatible names. Client-to-Mac paste requires an app
that supports coordinated file reads, such as Finder.

### Redirected drive mounts

Select drives or folders in the viewer before connecting. `rdp.drive.permissions`
accepts 0 (off), 1 (read client files), 2 (write client files) or 3 (both,
default). Clipboard policy is independent. Redirected drives support files
larger than the clipboard limit.

With `rdp.drive.auto_mount: true`, macOS mounts a Finder network volume.
Linux needs rclone/FUSE and a writable mount root. Graphical sessions use
`$XDG_RUNTIME_DIR/anykvm/drives/<computer-name>` or a private temporary
directory. Headless sessions use `/mnt/<computer-name>`. The session log also
gives the loopback WebDAV URL. Disconnecting closes the mount. For random-access
editing on Linux, copy files locally first. Interrupted uploads can leave
partial files on the client.

## Connection troubleshooting

- Check the listener address, account/password, firewall and TLS settings.
  `authenticated RDPGFX session (codec=...)` confirms successful activation.
- If no usable codec is advertised, enable a compatible bitmap codec. Some
  mobile clients do not advertise H.264; changing bitrate cannot enable it.
- If an encoder fails, check native hardware support and media dependencies.
  On macOS, try disabling **Encoder → Low latency** and reconnecting when
  H.264 initialization reports `-12902`.
- Use `-info` or `-debug` for capture, encoding, send and ACK diagnostics.
  High send waits can indicate network pressure; ACK waits can indicate a slow
  client. Idle desktops naturally send fewer updates.
- Video loss after sleep/wake remains a known
  [session recovery issue](../TODO.md#session-recovery).

The legacy `rdp.codecs.h264` key remains accepted; `avc` wins if both are present.
Saving configuration writes `avc`.
