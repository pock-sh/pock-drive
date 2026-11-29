// Transport envelopes contain unchanged wire chunks. One lookahead is retained
// if adding it would exceed the byte budget; production remains pull bounded.
export class SceneBatcher {
  constructor(iterator, { maxChunks = 256, maxBytes = 4194304, maxMs = 32 } = {}) {
    this.iterator = iterator; this.maxChunks = maxChunks; this.maxBytes = maxBytes; this.maxMs = maxMs;
    this.pending = null; this.firstPlacement = false;
  }
  async next() {
    const start = performance.now(), items = [];
    let bytes = 0, done = false;
    while (items.length < this.maxChunks) {
      const item = this.pending ?? await this.iterator.next(); this.pending = null;
      if (item.done) { done = true; break; }
      const chunk = item.value;
      const size = new TextEncoder().encode(chunk.json).byteLength + chunk.data.byteLength;
      if (items.length && bytes + size > this.maxBytes) { this.pending = item; break; }
      // Do not structured-clone the parsed JSON and typed views as well as the
      // canonical wire bytes. The receiver creates its own views without copies.
      items.push({ json: chunk.json, data: chunk.data, ...(chunk.host ? { host: chunk.host } : {}) }); bytes += size;
      if (chunk.kind === "instances" && !this.firstPlacement) { this.firstPlacement = true; break; }
      if (bytes >= this.maxBytes || performance.now() - start >= this.maxMs) break;
    }
    return { items, done, produceMs: performance.now() - start };
  }
}
