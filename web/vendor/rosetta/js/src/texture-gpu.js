// SPDX-License-Identifier: MIT
import { mipDimensions, textureBytes } from './texture-cache.js';
const formats = {
  bc7: ['texture-compression-bc', 'bc7-rgba-unorm', 16],
  bc5: ['texture-compression-bc', 'bc5-rg-unorm', 16],
  bc4: ['texture-compression-bc', 'bc4-r-unorm', 8],
  etc2: ['texture-compression-etc2', 'etc2-rgb8unorm', 8],
  astc4x4: ['texture-compression-astc', 'astc-4x4-unorm', 16],
};
export function compressionDecision(features, { role = 'color', alpha = false } = {}) {
  const has = name => features.has ? features.has(name) : features.includes(name);
  if (has('texture-compression-bc')) return { format: role === 'normal' ? 'bc5' : role === 'scalar' ? 'bc4' : 'bc7' };
  if (has('texture-compression-astc')) return { format: 'astc4x4' };
  if (has('texture-compression-etc2') && !alpha && role === 'color') return { format: 'etc2' };
  return { format: 'rgba8', diagnostic: 'texture.compression_unavailable' };
}
async function shader(name) {
  const response = await fetch(new URL(`./texture-shaders/${name}.wgsl`, import.meta.url));
  if (!response.ok) throw new Error(`Shader unavailable: ${name}`);
  return response.text();
}
export class TextureGPU {
  constructor(device) { this.device = device; this.pipelines = new Map(); }
  async pipeline(name, constants = {}) {
    const key = name + JSON.stringify(constants);
    if (!this.pipelines.has(key)) this.pipelines.set(key, (async () => {
      let code = await shader(name === 'bc4' ? 'bc5' : name);
      if (name === 'bc4') code = code.replace('let o = bi * 4u;', 'let o = bi * 2u;')
        .replace(/  dst\[o \+ [23]u\].*\n/g, '');
      const module = this.device.createShaderModule({ code });
      return this.device.createComputePipelineAsync({ layout: 'auto', compute: { module, entryPoint: name === 'mips' ? 'main' : 'encode', constants } });
    })());
    return this.pipelines.get(key);
  }
  /** RGBA8 upload + GPU mip generation. Caller destroys returned GPUTexture. */
  async upload(result) {
    const { device } = this, { width, height, data } = result;
    if (width > device.limits.maxTextureDimension2D || height > device.limits.maxTextureDimension2D || data.length !== width * height * 4) {
      throw Object.assign(new Error('Texture dimensions exceed device limits or byte length is invalid'), { code: 'texture.budget' });
    }
    const levels = mipDimensions(width, height);
    const pipeline = await this.pipeline('mips', { SRGB: result.colorSpace === 'srgb', NORMAL: result.role === 'normal' });
    const texture = device.createTexture({ size: [width, height], mipLevelCount: levels.length, format: 'rgba8unorm',
      viewFormats: ['rgba8unorm-srgb'], usage: GPUTextureUsage.COPY_DST | GPUTextureUsage.COPY_SRC | GPUTextureUsage.TEXTURE_BINDING | GPUTextureUsage.STORAGE_BINDING });
    try {
      device.queue.writeTexture({ texture }, data, { bytesPerRow: width * 4 }, [width, height]);
      const commands = device.createCommandEncoder();
      for (let i = 1; i < levels.length; i++) {
        const pass = commands.beginComputePass(); pass.setPipeline(pipeline);
        pass.setBindGroup(0, device.createBindGroup({ layout: pipeline.getBindGroupLayout(0), entries: [
          { binding: 0, resource: texture.createView({ baseMipLevel: i - 1, mipLevelCount: 1 }) },
          { binding: 1, resource: texture.createView({ baseMipLevel: i, mipLevelCount: 1 }) },
        ] }));
        pass.dispatchWorkgroups(Math.ceil(levels[i].width / 8), Math.ceil(levels[i].height / 8)); pass.end();
      }
      device.queue.submit([commands.finish()]); await device.queue.onSubmittedWorkDone();
      return texture;
    } catch (e) { texture.destroy(); throw e; }
  }
  /** Explicit lossy path. Returns CPU-visible GPU-ready blocks for three. */
  async compress(result, format = compressionDecision(this.device.features, { role: result.role,
    alpha: result.data.some((v, i) => i % 4 === 3 && v !== 255) }).format) {
    if (format === 'rgba8') return { ...result, diagnostic: 'texture.compression_unavailable' };
    const spec = formats[format];
    if (!spec) throw Object.assign(new Error('Unknown block format'), { code: 'texture.options' });
    if ( !this.device.features.has(spec[0])) return { ...result, diagnostic: 'texture.compression_unavailable' };
    // WebGL immutable BPTC/RGTC storage and WebGPU compressed base extents
    // require block-aligned dimensions. Preserve pixels rather than resize them.
    if (result.width % 4 || result.height % 4) return { ...result, diagnostic: 'texture.block_alignment' };
    if (format === 'etc2' && result.data.some((v, i) => i % 4 === 3 && v !== 255)) {
      return { ...result, diagnostic: 'texture.alpha_unsupported' };
    }
    if ((format === 'bc4' && result.role !== 'scalar') || (format === 'bc5' && result.role !== 'normal') ||
        (['bc4', 'bc5'].includes(format) && result.colorSpace !== 'linear')) {
      throw Object.assign(new Error('BC4 requires scalar data; BC5 requires a linear XY normal map'), { code: 'texture.options' });
    }
    if (format === 'bc5' && result.data.some((v, i) => i % 4 === 2 && v < 128)) {
      return { ...result, diagnostic: 'texture.normal_z_unsupported' };
    }
    const start = performance.now(), pipeline = await this.pipeline(format), device = this.device;
    const source = await this.upload(result), levels = mipDimensions(result.width, result.height), buffers = [];
    try {
      let total = 0;
      for (const level of levels) {
        level.offset = total; level.bytes = Math.ceil(level.width / 4) * Math.ceil(level.height / 4) * spec[2];
        total += Math.ceil(level.bytes / 256) * 256;
      }
      if (total > device.limits.maxBufferSize || levels.some(level => level.bytes > device.limits.maxStorageBufferBindingSize)) {
        throw Object.assign(new Error('Compressed output exceeds device buffer limits'), { code: 'texture.budget' });
      }
      const output = device.createBuffer({ size: total, usage: GPUBufferUsage.STORAGE | GPUBufferUsage.COPY_SRC });
      const readback = device.createBuffer({ size: total, usage: GPUBufferUsage.COPY_DST | GPUBufferUsage.MAP_READ }); buffers.push(output, readback);
      const commands = device.createCommandEncoder();
      for (const [i, level] of levels.entries()) {
        const uniform = device.createBuffer({ size: 32, usage: GPUBufferUsage.UNIFORM | GPUBufferUsage.COPY_DST }); buffers.push(uniform);
        device.queue.writeBuffer(uniform, 0, new Uint32Array([Math.ceil(level.width / 4), Math.ceil(level.height / 4), level.width, level.height, 0, 0, 0, 0]));
        const entries = [{ binding: 0, resource: source.createView({ baseMipLevel: i, mipLevelCount: 1 }) },
          { binding: 1, resource: { buffer: output, offset: level.offset, size: level.bytes } }, { binding: 2, resource: { buffer: uniform } }];
        if (['bc4', 'bc5', 'etc2'].includes(format)) entries.push({ binding: 3, resource: device.createSampler() });
        const pass = commands.beginComputePass(); pass.setPipeline(pipeline);
        pass.setBindGroup(0, device.createBindGroup({ layout: pipeline.getBindGroupLayout(0), entries }));
        pass.dispatchWorkgroups(Math.ceil(level.width / 32), Math.ceil(level.height / 32)); pass.end();
      }
      commands.copyBufferToBuffer(output, 0, readback, 0, total); device.queue.submit([commands.finish()]);
      await readback.mapAsync(GPUMapMode.READ);
      const mipmaps = levels.map(({ width, height, offset, bytes }) => ({ width, height, data: new Uint8Array(readback.getMappedRange(offset, bytes).slice(0)) }));
      readback.unmap();
      return { width: result.width, height: result.height, colorSpace: result.colorSpace, role: result.role,
        format, normalReconstructZ: format === 'bc5', gpuFormat: spec[1] + (result.colorSpace === 'srgb' ? '-srgb' : ''), mipmaps,
        gpuBytes: textureBytes(result.width, result.height, format), encodeMs: performance.now() - start,
        diagnostic: 'texture.lossy' };
    } finally { source.destroy(); for (const buffer of buffers) buffer.destroy(); }
  }
}
