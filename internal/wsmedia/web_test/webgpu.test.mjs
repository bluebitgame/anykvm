import test from 'node:test';
import assert from 'node:assert/strict';
import { RemoteFXWebGPU } from '../web/remotefx-webgpu.js';
import { VideoDisplay } from '../web/display.js';

function setNavigator(t,value){const before=Object.getOwnPropertyDescriptor(globalThis,'navigator');Object.defineProperty(globalThis,'navigator',{configurable:true,value});t.after(()=>{if(before)Object.defineProperty(globalThis,'navigator',before);else delete globalThis.navigator;});}

test('production rejects a fallback adapter before allocating its device', async t => {
  let requested = 0;
  setNavigator(t, { gpu: { requestAdapter: async () => ({
    info: { isFallbackAdapter: true }, requestDevice() { requested++; },
  }) } });
  await assert.rejects(RemoteFXWebGPU.create({}), /Hardware WebGPU adapter unavailable/);
  assert.equal(requested, 0);
});

test('missing adapters and insufficient compute limits reject safely', async t => {
  let adapter = null;
  setNavigator(t, { gpu: { requestAdapter: async () => adapter } });
  await assert.rejects(RemoteFXWebGPU.create({}), /adapter unavailable/);
  adapter = { info: { isFallbackAdapter: false }, limits: { maxComputeWorkgroupStorageSize: 8192, maxComputeInvocationsPerWorkgroup: 256 } };
  await assert.rejects(RemoteFXWebGPU.create({}), /limits unsupported/);
});

test('WebGPU display keeps asynchronous diagnostic readback separate from Canvas2D', async () => {
  const root = { append() {} }, canvas = { hidden: false }, gpuCanvas = {};
  const expected = new Uint8Array([11, 22, 33, 255]);
  const gpu = { kind: 'webgpu', canvas: gpuCanvas, readMarker: async () => expected };
  const display = new VideoDisplay(root, canvas, { getImageData() { assert.fail('Unexpected cross-canvas readback'); } });
  display.attachRenderer(gpu); display.show(gpuCanvas);
  assert.equal(display.kind, 'webgpu'); assert.equal(gpuCanvas.id, 'screen-webgpu');
  assert.equal(await display.readMarker(), expected); assert.equal(canvas.hidden, true);
  display.show(canvas); assert.equal(display.kind, 'canvas2d'); assert.equal(gpuCanvas.hidden, true);
});
