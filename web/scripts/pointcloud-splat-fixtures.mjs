// SPDX-License-Identifier: MIT OR Apache-2.0
// Original two-splat fixtures, generated in memory. No downloaded model data.
export async function splatFixture(format) {
  if (format === 'ply') {
    const properties = ['x','y','z','scale_0','scale_1','scale_2','rot_0','rot_1','rot_2','rot_3','f_dc_0','f_dc_1','f_dc_2','opacity'];
    return new TextEncoder().encode(`ply\nformat ascii 1.0\nelement vertex 2\n${properties.map(p => `property float ${p}`).join('\n')}\nend_header\n-0.2 0 0 -1.6 -1.6 -1.6 1 0 0 0 1 -1 -1 4\n0.2 0 -0.3 -1.6 -1.6 -1.6 1 0 0 0 -1 -1 1 4\n`);
  }
  if (format === 'splat') {
    const bytes = new Uint8Array(64), view = new DataView(bytes.buffer);
    for (let i = 0; i < 2; i++) {
      const p = i * 32;
      view.setFloat32(p, i ? 0.2 : -0.2, true); view.setFloat32(p+8, i ? -0.3 : 0, true);
      for (const j of [12,16,20]) view.setFloat32(p+j, 0.2, true);
      bytes.set(i ? [40,40,255,250] : [255,40,40,250],p+24); bytes.set([255,128,128,128],p+28);
    }
    return bytes;
  }
  if (format === 'ksplat') {
    const bytes = new Uint8Array(5120 + 88), view = new DataView(bytes.buffer);
    bytes[1] = 1;
    for (const offset of [4,8]) view.setUint32(offset,1,true);
    for (const offset of [12,16,4096,4100,4104]) view.setUint32(offset,2,true);
    view.setUint32(4128,1,true);
    for (let i = 0; i < 2; i++) {
      const p = 5120 + i * 44;
      view.setFloat32(p,i ? 0.2 : -0.2,true); view.setFloat32(p+8,i ? -0.3 : 0,true);
      for (const j of [12,16,20]) view.setFloat32(p+j,0.2,true);
      view.setFloat32(p+24,1,true); bytes.set(i ? [40,40,255,250] : [255,40,40,250],p+40);
    }
    return bytes;
  }
  if (format === 'spz') {
    const bytes = new Uint8Array(16 + 2 * 19), view = new DataView(bytes.buffer);
    view.setUint32(0,0x5053474e,true); view.setUint32(4,2,true); view.setUint32(8,2,true); bytes[13] = 12;
    const pos = [-819,0,0,819,0,-1229];
    for (let i = 0; i < pos.length; i++) { bytes[16+i*3] = pos[i] & 255; bytes[17+i*3] = (pos[i] >> 8) & 255; bytes[18+i*3] = (pos[i] >> 16) & 255; }
    bytes.set([250,250],34); bytes.set([200,70,70,70,70,200],36); bytes.fill(134,42,48); bytes.fill(128,48,54);
    const stream = new Blob([bytes]).stream().pipeThrough(new CompressionStream('gzip'));
    return new Uint8Array(await new Response(stream).arrayBuffer());
  }
  throw Error(`Unknown fixture ${format}`);
}
