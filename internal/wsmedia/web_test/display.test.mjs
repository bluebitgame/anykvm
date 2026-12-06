import test from 'node:test';
import assert from 'node:assert/strict';
import { VideoDisplay } from '../web/display.js';

function setup() {
  const root = { children: [], hidden: false, append(c) { this.children.push(c); } };
  const canvas = { hidden: false }, glCanvas = { hidden: false };
  let reads = 0;
  const pixels = new Uint8Array(64 * 8 * 4).fill(127);
  const context = { getImageData() { reads++; return { data: pixels }; } };
  const calls = [], gl = { FRAMEBUFFER: 1, RGBA: 2, UNSIGNED_BYTE: 3, NO_ERROR: 0, drawingBufferHeight: 512,
    bindFramebuffer(...a) { calls.push(['bind', ...a]); },
    readPixels(...a) { calls.push(['read', ...a.slice(0, 6)]); a[6].set(pixels); }, getError: () => 0 };
  const display = new VideoDisplay(root, canvas, context);
  display.attachGL(glCanvas, gl);
  return { root, canvas, glCanvas, gl, display, calls, pixels, reads: () => reads };
}

test('direct display switches completed renderer without replacing the input root', () => {
  const { root, canvas, glCanvas, display } = setup();
  assert.equal(glCanvas.hidden, true);
  display.show(glCanvas);
  assert.equal(canvas.hidden, true); assert.equal(glCanvas.hidden, false);
  assert.equal(display.root, root); assert.deepEqual(root.children, [glCanvas]);
  display.show(glCanvas); display.show(canvas);
  assert.equal(display.direct, false); assert.equal(canvas.hidden, false); assert.equal(glCanvas.hidden, true);
});

test('media visibility preserves the chosen renderer for resumption', () => {
  const { root, glCanvas, display } = setup();
  display.show(glCanvas); root.hidden = true; display.show(glCanvas);
  assert.equal(root.hidden, true); root.hidden = false;
  assert.equal(display.direct, true); assert.equal(glCanvas.hidden, false);
});

test('direct marker uses the top WebGL rows and never copies into Canvas2D', () => {
  const { glCanvas, display, calls, pixels, reads } = setup();
  display.show(glCanvas); assert.deepEqual(display.readMarker(), pixels);
  assert.equal(reads(), 0); assert.deepEqual(calls, [['bind', 1, null], ['read', 0, 504, 64, 8, 2, 3]]);
  display.show(display.canvas); assert.equal(display.readMarker(), pixels); assert.equal(reads(), 1);
});

test('invalid renderer and failed GPU readback are visible errors', () => {
  const { display, glCanvas, gl } = setup();
  assert.throws(() => display.show({}), /Unknown video display/);
  assert.throws(() => display.attachGL({}, {}), /already attached/);
  display.show(glCanvas); gl.getError = () => 1282;
  assert.throws(() => display.readMarker(), /readback failed/);
});
