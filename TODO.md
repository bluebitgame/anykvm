# AnyKVM TODO

## Session recovery

- [ ] Fix video loss after sleep/wake during RDP use, covering upstream-source
  and downstream-server sessions.

## Capture sources: RDP client

- [ ] Fix compatibility with servers requiring a licensing challenge exchange
  beyond STATUS_VALID_CLIENT.
- [ ] Fix decoded source rendering for legacy bitmap,
  ClearCodec/Planar/Progressive and AVC444/AVC444v2 updates, and missing
  graphics/cache commands.

## Windows virtual display and capture

- [ ] Resolve runtime FXC compilation failures/stalls on the Windows GPU JPEG
  path.
- [ ] Complete installed-driver acceptance for UMDF crash recovery and
  client-sized virtual desktop resizing through the Windows service.
- [ ] Reduce virtual-display drag latency spikes and investigate missing native
  MoveRects under DXGI duplication.

## Configuration and runtime apply

- [ ] Apply every Target setting through Save & Apply to the in-memory runtime
  without requiring a full service restart.

## GameStream

- [ ] Fix immediate relaunch after quitting when the client has not yet reflected
  the stopped session state; launching again during this window currently fails.
- [ ] Recover from encoded IDR frames exceeding four FEC blocks without ending
  the session.
