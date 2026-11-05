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

## GameStream

- [ ] Fix immediate relaunch after quitting when the client has not yet reflected
  the stopped session state; launching again during this window currently fails.
- [ ] Recover from encoded IDR frames exceeding four FEC blocks without ending
  the session.
