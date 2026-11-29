// SPDX-License-Identifier: MIT
import { textureOptions, textureBytes } from './texture-cache.js';
export { mipDimensions, textureBytes, textureKey, openTextureCache } from './texture-cache.js';
export { TextureGPU, compressionDecision } from './texture-gpu.js';

/** Decode and cache only in page-owned module workers. Caller retains source bytes. */
export function createTextureLoader({ workers = Math.min(4, globalThis.navigator?.hardwareConcurrency ?? 1), cache = 'auto' } = {}) {
  if (!Number.isInteger(workers) || workers < 1 || workers > 256 || !['auto', 'opfs', 'idb', 'none'].includes(cache)) throw new Error('Invalid worker/cache options');
  const slots = [], queue = []; let next = 0, disposed = false;
  function pump() {
    for (const slot of slots) if (!slot.job && queue.length) {
      slot.job = queue.shift(); const { id, bytes, options } = slot.job;
      slot.worker.postMessage({ id, bytes, options, cache }, [bytes.buffer]);
    }
  }
  function fail(error) {
    if (disposed) return;
    disposed = true;
    for (const slot of slots) { slot.worker.terminate(); slot.job?.reject(error); slot.job = null; }
    for (const job of queue.splice(0)) job.reject(error);
  }
  for (let i = 0; i < workers; i++) {
    const worker = new Worker(new URL('./texture-worker.js', import.meta.url), { type: 'module' });
    const slot = { worker, job: null }; slots.push(slot);
    worker.onmessage = ({ data }) => {
      if (!slot.job || data.id !== slot.job.id) return;
      const job = slot.job; slot.job = null;
      if (data.error) job.reject(Object.assign(new Error(data.error.message), { code: data.error.code }));
      else job.resolve({ ...data.result, gpuBytes: textureBytes(data.result.width, data.result.height), totalMs: performance.now() - job.start });
      pump();
    };
    worker.onerror = () => fail(Object.assign(new Error('Texture worker failed'), { code: 'texture.worker' }));
  }
  return {
    async load(source, options) {
      if (disposed) throw Object.assign(new Error('Texture loader disposed'), { code: 'texture.disposed' });
      const normalized = textureOptions(options), start = performance.now();
      // Copy owned bytes; never detach a caller's input or the PNG/JPEG fallback.
      const bytes = source instanceof Blob ? new Uint8Array(await source.arrayBuffer())
        : source instanceof ArrayBuffer ? new Uint8Array(source.slice(0))
        : new Uint8Array(source.buffer.slice(source.byteOffset, source.byteOffset + source.byteLength));
      if (disposed) throw Object.assign(new Error('Texture loader disposed'), { code: 'texture.disposed' });
      return new Promise((resolve, reject) => { queue.push({ id: ++next, bytes, options: normalized, resolve, reject, start }); pump(); });
    },
    dispose() { fail(Object.assign(new Error('Texture loader disposed'), { code: 'texture.disposed' })); },
  };
}

/** Caller owns/disposes the resulting three texture. GPU mips generated at upload. */
export function toThreeTexture(THREE, result) {
  const compressed = !!result.mipmaps;
  const formats = { bc7: 'RGBA_BPTC_Format', bc5: 'RED_GREEN_RGTC2_Format', bc4: 'RED_RGTC1_Format', etc2: 'RGB_ETC2_Format', astc4x4: 'RGBA_ASTC_4x4_Format' };
  if (compressed && THREE[formats[result.format]] === undefined) throw Object.assign(new Error('Renderer namespace lacks this compressed texture format'), { code: 'texture.compression_unavailable' });
  const texture = compressed
    ? new THREE.CompressedTexture(result.mipmaps, result.width, result.height, THREE[formats[result.format]], THREE.UnsignedByteType)
    : new THREE.DataTexture(result.data, result.width, result.height, THREE.RGBAFormat, THREE.UnsignedByteType);
  texture.colorSpace = result.colorSpace === 'srgb' ? THREE.SRGBColorSpace : THREE.NoColorSpace;
  texture.generateMipmaps = !compressed; texture.minFilter = THREE.LinearMipmapLinearFilter;
  texture.userData.normalReconstructZ = result.normalReconstructZ ?? false;
  texture.magFilter = THREE.LinearFilter; texture.flipY = false; texture.needsUpdate = true;
  return texture;
}
