// Binary scene arrays are little-endian. Every view references the chunk's
// transferable data buffer; quantized positions retain their decode metadata.
const constructors = { f32: Float32Array, f64: Float64Array, u32: Uint32Array, u16: Uint16Array, i16: Int16Array, u8: Uint8Array, i8: Int8Array };
const littleEndian = new Uint8Array(new Uint16Array([1]).buffer)[0] === 1;

export function unpackSceneChunk(raw) {
  const json = raw.json;
  const chunk = JSON.parse(json);
  let data = raw.data instanceof Uint8Array ? raw.data : new Uint8Array(raw.data);
  // jco normally returns an aligned standalone buffer. Normalize subviews
  // before making typed views (and before a worker transfers ownership).
  if (data.byteOffset !== 0 || data.byteLength !== data.buffer.byteLength) data = data.slice();
  const arrays = {};
  for (const [name, descriptor] of Object.entries(chunk.buffers ?? {})) {
    const Type = constructors[descriptor.type];
    const { offset, count } = descriptor;
    if (!Type || !Number.isSafeInteger(offset) || !Number.isSafeInteger(count) || offset < 0 || count < 0 ||
        offset % Type.BYTES_PER_ELEMENT || offset + count * Type.BYTES_PER_ELEMENT > data.byteLength) {
      throw new Error(`invalid scene buffer descriptor: ${name}`);
    }
    if (littleEndian || Type.BYTES_PER_ELEMENT === 1) {
      arrays[name] = new Type(data.buffer, data.byteOffset + offset, count);
    } else {
      const copy = data.slice(offset, offset + count * Type.BYTES_PER_ELEMENT);
      for (let i = 0; i < copy.length; i += Type.BYTES_PER_ELEMENT) {
        copy.subarray(i, i + Type.BYTES_PER_ELEMENT).reverse();
      }
      arrays[name] = new Type(copy.buffer);
    }
  }
  return { ...chunk, json, data, arrays };
}
