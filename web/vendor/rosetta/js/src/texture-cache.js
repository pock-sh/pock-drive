// SPDX-License-Identifier: MIT
// Optional, origin-local cache. No network and no service worker.
export async function sha256(bytes) {
  return [...new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))]
    .map(v => v.toString(16).padStart(2, '0')).join('');
}
export function textureOptions(options = {}) {
  const { colorSpace, role = 'color', maxPixels = 4096 * 4096 } = options;
  if (!['srgb', 'linear'].includes(colorSpace) || !['color', 'normal', 'scalar', 'data'].includes(role)
      || !Number.isSafeInteger(maxPixels) || maxPixels < 1
      || (role !== 'color' && colorSpace !== 'linear')) {
    throw Object.assign(new Error('Explicit colorSpace and a compatible role/pixel budget are required'), { code: 'texture.options' });
  }
  return { version: 1, colorSpace, role, maxPixels };
}
export async function textureKey(bytes, options) {
  return sha256(new TextEncoder().encode(`${await sha256(bytes)}:${JSON.stringify(textureOptions(options))}`));
}
export function mipDimensions(width, height) {
  if (![width, height].every(n => Number.isSafeInteger(n) && n > 0)) throw new Error('Invalid texture dimensions');
  const levels = [];
  for (;;) {
    levels.push({ width, height });
    if (width === 1 && height === 1) return levels;
    width = Math.max(1, Math.floor(width / 2)); height = Math.max(1, Math.floor(height / 2));
  }
}
export function textureBytes(width, height, format = 'rgba8') {
  const bytes = { rgba8: 4, bc7: 16, bc5: 16, bc4: 8, etc2: 8, astc4x4: 16 }[format];
  if (!bytes) throw new Error('Unknown texture format');
  return mipDimensions(width, height).reduce((n, l) => n + (format === 'rgba8'
    ? l.width * l.height : Math.ceil(l.width / 4) * Math.ceil(l.height / 4)) * bytes, 0);
}
export async function openTextureCache(backend = 'auto', name = 'texture-decoded-v1') {
  if (!['auto', 'opfs', 'idb', 'none'].includes(backend)) throw new Error('Unknown cache backend');
  if (backend === 'auto' || backend === 'opfs') {
    try {
      const root = await navigator.storage.getDirectory();
      const dir = await root.getDirectoryHandle(name, { create: true });
      return {
        backend: 'opfs',
        async get(key) { try { return await (await (await dir.getFileHandle(key)).getFile()).arrayBuffer(); } catch { return null; } },
        async put(key, bytes) {
          let stream;
          try { stream = await (await dir.getFileHandle(key, { create: true })).createWritable(); await stream.write(bytes); await stream.close(); return true; }
          catch { try { await stream?.abort(); } catch {} return false; }
        },
        async clear() { for await (const key of dir.keys()) await dir.removeEntry(key); },
        close() {},
      };
    } catch { /* Private mode / denied storage: continue to IndexedDB. */ }
  }
  if (backend !== 'none') {
    try {
      const db = await new Promise((resolve, reject) => {
        const request = indexedDB.open(name, 1);
        request.onupgradeneeded = () => request.result.createObjectStore('textures');
        request.onsuccess = () => resolve(request.result); request.onerror = () => reject(request.error);
      });
      const transaction = (mode, action) => new Promise((resolve, reject) => {
        const tx = db.transaction('textures', mode), req = action(tx.objectStore('textures'));
        tx.oncomplete = () => resolve(req.result); tx.onerror = tx.onabort = () => reject(tx.error);
      });
      return { backend: 'idb',
        get: key => transaction('readonly', store => store.get(key)).catch(() => null),
        put: (key, bytes) => transaction('readwrite', store => store.put(bytes, key)).then(() => true, () => false),
        clear: () => transaction('readwrite', store => store.clear()), close: () => db.close() };
    } catch { /* Storage is an optimization, never an admission requirement. */ }
  }
  return { backend: 'none', get: async () => null, put: async () => false, clear: async () => {}, close() {} };
}
export async function packDecoded(result) {
  const { width, height, data } = result;
  const header = new TextEncoder().encode(JSON.stringify({ width, height, digest: await sha256(data) }));
  const out = new Uint8Array(4 + header.length + data.byteLength);
  new DataView(out.buffer).setUint32(0, header.length, true); out.set(header, 4); out.set(data, 4 + header.length);
  return out.buffer;
}
export async function unpackDecoded(bytes, maxPixels) {
  try {
    const length = new DataView(bytes).getUint32(0, true);
    if (length > 1024) return null;
    const h = JSON.parse(new TextDecoder().decode(new Uint8Array(bytes, 4, length)));
    if (![h.width, h.height].every(v => Number.isSafeInteger(v) && v > 0) || h.width * h.height > maxPixels) return null;
    const data = new Uint8Array(bytes, 4 + length);
    if (data.length !== h.width * h.height * 4 || await sha256(data) !== h.digest) return null;
    return { width: h.width, height: h.height, data };
  } catch { return null; }
}
