// SPDX-License-Identifier: MIT
import { textureOptions, textureKey, openTextureCache, packDecoded, unpackDecoded } from './texture-cache.js';
const caches = new Map();
self.onmessage = async ({ data: { id, bytes, options, cache: backend } }) => {
  try {
    const start = performance.now(), normalized = textureOptions(options);
    if (!caches.has(backend)) caches.set(backend, openTextureCache(backend));
    const cache = await caches.get(backend), key = await textureKey(bytes, normalized);
    let result = await unpackDecoded(await cache.get(key), normalized.maxPixels);
    const hit = !!result;
    let stored = hit;
    if (!result) {
      let bitmap;
      try {
        bitmap = await createImageBitmap(new Blob([bytes]), { colorSpaceConversion: 'none', premultiplyAlpha: 'none' });
      } catch { throw Object.assign(new Error('Browser cannot decode this image; retain the original PNG/JPEG fallback'), { code: 'texture.decode' }); }
      try {
        const { width, height } = bitmap;
        if (width * height > normalized.maxPixels) throw Object.assign(new Error('Decoded image exceeds maxPixels'), { code: 'texture.budget' });
        const ctx = new OffscreenCanvas(width, height).getContext('2d', { willReadFrequently: true });
        ctx.drawImage(bitmap, 0, 0);
        result = { width, height, data: new Uint8Array(ctx.getImageData(0, 0, width, height).data.buffer) };
      } finally { bitmap.close(); }
      if (cache.backend !== 'none') stored = await cache.put(key, await packDecoded(result));
    }
    self.postMessage({ id, result: { ...result, key, colorSpace: normalized.colorSpace, role: normalized.role,
      cache: { backend: cache.backend, hit, stored }, decodeMs: performance.now() - start } }, [result.data.buffer]);
  } catch (e) { self.postMessage({ id, error: { code: e.code ?? 'texture.internal', message: e.message } }); }
};
