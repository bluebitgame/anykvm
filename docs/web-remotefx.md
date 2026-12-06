# Browser RemoteFX

RDP targets can send classic RemoteFX (CAVIDEO) and RemoteFX Progressive
(codec 9) directly to the Web client.
The browser uses the project's independent C RLGR decoder compiled to
WebAssembly, then reconstructs pixels with WebGPU compute or WebGL 2 integer shaders. The source
does not decode tiles or re-encode JPEG while this path is active. No FreeRDP
code or library is used.

Open a target normally to negotiate this path, or add `?codec=remotefx` to
prefer RemoteFX with JPEG fallback. Use `?codec=jpeg` for the existing JPEG
path. Other capture sources retain their existing codec selection. Capability
advertisement follows successful WASM initialization and integer framebuffer
and shader setup. Hardware WebGPU is preferred; otherwise WebGL 2 is used.
WebGL 1 is insufficient for the reconstruction fallback.

Unsupported browser capabilities, missing WASM, context loss, invalid drawing
data and bounded-queue overflow fall back to JPEG. The source reconnects with
its normal decoder when the upstream uses an unsupported codec or graphics
command. Rejection is latched until the Web capability is reset, preventing
repeated reconnect loops. Classic RLGR1/RLGR3, raw updates, fills, overlapping
copies, bitmap caches, surface mapping and scaled mapping are supported.
Progressive SIMPLE, FIRST and UPGRADE updates, difference references and
reduce-extrapolate reconstruction are supported. Progressive V2 (codec 13)
and AVC are not decoded by this browser module.

The WebSocket message type is `0x13`, followed by a little-endian 64-bit stream
epoch, a 64-bit server send timestamp in Unix microseconds, and ordered RDPGFX
commands. Epoch changes discard the old browser surface/cache state. Messages
remain ordered with backpressure; dependent updates are never discarded to
catch up. The browser queue is bounded to 16 MiB and 128 messages. Surface and
cache textures share a 33,554,432-pixel budget. An unsupported GPU limit
triggers fallback instead of partially rendering the desktop.

The entropy module shares `source_remotefx_entropy.h` with the native decoder.
It performs bounded RLGR decoding and the LL3 differential prefix. Six
compile-time specialized horizontal/vertical shader passes perform inverse
DWT at sizes 8, 16 and 32, with dequantization fused into the first pass.
Integer wrapping, widened lifting sums and color conversion match the native C
decoder, including extreme coefficients. Up to 64 tiles share one transform
batch; components are packed into integer RGBA textures. Surface/cache work
stays on the GPU. The final WebGL canvas is displayed directly inside a stable
input/layout container; RemoteFX frames do not copy through Canvas2D. Keyboard,
pointer, rotation and fullscreen use that container across renderer changes.
JPEG and other video codecs use a separate alpha-backed Canvas2D, switched into
view only after a complete fallback frame. Alpha backing also preserves the
legacy cross-canvas control on Intel D3D11 drivers.

Progressive uses a separate import-free `progressive.wasm` built from the same
C entropy and coefficient-state kernel as the native decoder. Each tile is
decoded immediately; there is no entropy batching wait. Persistent coefficient
references and context-specific sign histories share a 128 MiB session budget.
Context deletion preserves difference references; surface deletion and stream
epoch changes release them. Surface and cache copies change pixels without
changing this codec history.

WebGL uses signed 32-bit coefficient textures and fixed normal/reduced lifting
passes. WebGPU reconstructs each tile in one workgroup using 16 KiB of shared
memory. Both perform exact widened integer color conversion. Missing Progressive
WASM or reconstruction failure enters the existing JPEG recovery path. Native
Progressive decode failures reconnect once with Progressive disabled and retain
classic RemoteFX support. Neither native decoder has a Go implementation.

## Rebuilding WASM

The two classic modules implement the same per-tile ABI. Both are
freestanding, import-free and fixed at 2 MiB. Normal source preparation checks
their source/binary SHA-256 manifests offline. Entropy changes require WASI SDK:

```text
python tools/build_remotefx_wasm.py --check
python tools/build_remotefx_wasm.py --cc <WASI-SDK>/bin/clang
python tools/build_progressive_wasm.py --check
python tools/build_progressive_wasm.py --cc <WASI-SDK>/bin/clang
```

`remotefx.wasm` is the original scalar implementation; `remotefx-simd.wasm`
adds explicit SIMD128 clearing, LL3 prefix and coefficient-interleave kernels.
Both retain the same adaptive RLGR reader and one reused 32 KiB tile output.
A decoded tile uploads immediately through the same 2D texture path. GPU draw
aggregation remains unchanged; it is independent of the removed entropy batch
ABI. No expanded batch arena or integer texture-array upload is shipped.

`&rfxEntropy=scalar` or `simd` pins the kernel. Automatic selection tries SIMD,
then scalar on unsupported engines or module failure. The old `legacy` URL is
an alias for scalar, not a separate implementation. Both use `fx_tile`; there
is no `fx_tiles` export.

## Scheduling, display and diagnostics

`TestWebRemoteFXFixtures` exports scalar C reference pixels when
`ANYKVM_REMOTEFX_FIXTURES` points to an output JSON file. Run
`node tools/test_web_remotefx.cjs` with a Playwright Chromium installation to
compare actual shader output against that oracle. Set
`ANYKVM_WEB_REMOTEFX_ARTIFACTS`, `ANYKVM_TEST_PLAYWRIGHT` and
`PLAYWRIGHT_BROWSERS_PATH` as needed. The default artifact directory is
`build/web-remotefx`, with Playwright loaded from its `playwright/package`
subdirectory. `ANYKVM_TEST_ANGLE=d3d11` selects a hardware probe; the default
correctness run uses SwiftShader.

Use `?measure=video` only for measurement diagnostics. Add `&latency=video`
to enable a small visual-marker readback that measures completed canvas
presentation. CPU/bandwidth runs omit that readback. These timestamps exclude
monitor scanout and do not measure input-response latency.

RemoteFX packets decode and submit reconstruction immediately in receive
order. Completed desktops are staged independently on the GPU; only presenting
the latest completed desktop waits for requestAnimationFrame. Intermediate
commands are never discarded. `&rfxSchedule=legacy` retains the previous
decode-in-requestAnimationFrame behavior for controlled comparisons.
Add `&timing=video` to `?measure=video` for optional CPU stage timings and
asynchronous GPU elapsed queries; omit it from CPU/bandwidth measurements.

Direct WebGL display is the default. `&rfxDisplay=copy` retains the previous
receive-time Canvas2D copy path for comparison. Production performs no canvas
readback.

## WebGPU backend

Hardware WebGPU adapters use a fused tile compute pipeline. One workgroup
reconstructs one tile, sequentially handling its three components in 16 KiB of
shared memory. Dequantization, the six compile-time specialized lifting stages
and exact integer color conversion share one dispatch. Only final RGBA enters
an output atlas; an instanced pass applies clipped tiles to GPU surfaces.
Coefficient and quantization uploads are batched, rather than submitted once
per tile. Surface copies, overlap snapshots, caches and completed desktops stay
on the GPU. Final presentation uses the WebGPU canvas directly.

`?codec=remotefx` selects hardware WebGPU automatically when its limits and
pipelines validate. `&rfxBackend=webgl` pins WebGL. `&rfxBackend=webgpu` requires
hardware WebGPU and uses JPEG if initialization fails. The explicit diagnostic
`&rfxBackend=webgpu-test` permits a software adapter for correctness checks;
automatic selection never promotes software WebGPU over hardware WebGL.
Device loss, uncaptured validation errors and bounded-resource failures stop
the current player and renegotiate JPEG with a fresh source baseline. Pending
dependent deltas are never replayed onto a new empty backend.

Optional timestamp queries separate fused compute, clipped tile rendering,
desktop snapshot and final presentation. Readback is asynchronous and used
only by diagnostics. Transient uploads, submissions, timestamp jobs and
readbacks have explicit bounds and are released after queue completion.

Progressive reconstruction groups REGIONs within the current bitmap command,
flushing at 64 tiles, layout changes and command completion. Each REGION
uploads its reference snapshot before the next REGION modifies state; entropy
decoding remains per tile without waiting for another message. Progressive
WebGL uploads use signed 16-bit inputs when every coefficient fits, while
references and inverse lifting remain 32-bit; overflow selects wide uploads for
the rest of that bitmap command.
