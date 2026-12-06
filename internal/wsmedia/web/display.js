// Keep input, focus and layout on one stable element while renderers switch.
export class VideoDisplay {
  constructor(root, canvas, context) {
    this.root = root;
    this.canvas = canvas;
    this.context = context;
    this.active = canvas;
    this.glCanvas = null;
    this.gl = null;
  }
  attachGL(canvas, gl) {
    if (this.glCanvas) throw Error('WebGL display already attached');
    this.glCanvas = canvas;
    this.gl = gl;
    canvas.id = 'screen-gl';
    canvas.hidden = true;
    this.root.append(canvas);
  }
  attachRenderer(renderer) {
    this.attachGL(renderer.canvas, renderer.gl);
    this.renderer = renderer;
    if(renderer.kind==='webgpu')renderer.canvas.id='screen-webgpu';
  }
  get kind() { return this.direct ? (this.renderer?.kind || 'webgl') : 'canvas2d'; }
  show(canvas) {
    if (canvas !== this.canvas && canvas !== this.glCanvas) throw Error('Unknown video display');
    if (this.active === canvas) return;
    this.active.hidden = true;
    canvas.hidden = false;
    this.active = canvas;
  }
  get direct() { return this.active === this.glCanvas; }
  readMarker() {
    if (!this.direct) return this.context.getImageData(0, 0, 64, 8).data;
    // Called inside the presentation callback, before the compositor consumes
    // the default framebuffer. Production display never performs a readback.
    if(this.renderer?.kind==='webgpu')return this.renderer.readMarker();
    const gl = this.gl, pixels = new Uint8Array(64 * 8 * 4);
    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    gl.readPixels(0, gl.drawingBufferHeight - 8, 64, 8, gl.RGBA, gl.UNSIGNED_BYTE, pixels);
    if (gl.getError() !== gl.NO_ERROR) throw Error('WebGL marker readback failed');
    return pixels;
  }
}
