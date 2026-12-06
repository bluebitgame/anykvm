// Bound decoding work and retained pictures when the browser falls behind.
export class JPEGPlayer {
  constructor(draw, decode = (bytes) => createImageBitmap(new Blob([bytes], { type: 'image/jpeg' })), onError = () => {}, options = {}) {
    this.draw = draw;
    this.decode = decode;
    this.onError = onError;
    this.pending = null;
    this.busy = false;
    this.generation = 0;
    this.profile = !!options.timing;
    this.pendingAt = 0;
  }

  push(bytes) {
    this.pending = bytes;
    if (this.profile) this.pendingAt = performance.now();
    if (!this.busy) this.run();
  }

  reset() {
    this.generation++;
    this.pending = null;
  }

  async run() {
    this.busy = true;
    try {
      while (this.pending !== null) {
        const bytes = this.pending, generation = this.generation;
        const timing = this.profile ? { receivedAt: this.pendingAt, startedAt: performance.now() } : null;
        if (timing) timing.inputQueueMs = timing.startedAt - timing.receivedAt;
        this.pending = null;
        let bitmap;
        try {
          bitmap = await this.decode(bytes);
          if (timing) timing.jpegDecodeMs = performance.now() - timing.startedAt;
          if (generation === this.generation) this.draw(bitmap, timing);
        } catch (error) {
          // A damaged JPEG must not stop subsequent pictures.
          if (generation === this.generation) this.onError(error);
        } finally {
          if (bitmap) bitmap.close();
        }
      }
    } finally {
      this.busy = false;
    }
  }
}
