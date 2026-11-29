// SPDX-License-Identifier: MIT
/** Page-owned workers; no backend or service worker is needed. */
export interface TextureOptions {
  colorSpace: 'srgb' | 'linear';
  /** Data roles require linear. Normal maps are tangent-space, positive Z for BC5. */
  role?: 'color' | 'normal' | 'scalar' | 'data';
  /** Post-decode admission limit; default 4096². */
  maxPixels?: number;
}
export interface DecodedTexture {
  width: number; height: number; data: Uint8Array;
  colorSpace: 'srgb' | 'linear'; role: 'color' | 'normal' | 'scalar' | 'data';
  key: string; gpuBytes: number; decodeMs: number; totalMs: number;
  cache: { backend: 'opfs' | 'idb' | 'none'; hit: boolean; stored: boolean };
  diagnostic?: string;
}
export type BlockFormat = 'bc7' | 'bc5' | 'bc4' | 'etc2' | 'astc4x4';
export interface CompressedTexture {
  width: number; height: number; colorSpace: 'srgb' | 'linear'; role: string;
  format: BlockFormat; gpuFormat: string; normalReconstructZ: boolean;
  mipmaps: { width: number; height: number; data: Uint8Array }[];
  gpuBytes: number; encodeMs: number; diagnostic: 'texture.lossy';
}
export function createTextureLoader(options?: { workers?: number; cache?: 'auto' | 'opfs' | 'idb' | 'none' }): {
  load(source: Blob | ArrayBuffer | Uint8Array, options: TextureOptions): Promise<DecodedTexture>;
  dispose(): void;
};
/** Pass the application's three namespace; this module has no three dependency. */
export function toThreeTexture(THREE: any, result: DecodedTexture | CompressedTexture): any;
export function textureKey(bytes: BufferSource, options: TextureOptions): Promise<string>;
export function mipDimensions(width: number, height: number): { width: number; height: number }[];
export function textureBytes(width: number, height: number, format?: 'rgba8' | BlockFormat): number;
export function compressionDecision(features: Set<string> | readonly string[], options?: { role?: string; alpha?: boolean }): { format: 'rgba8' | BlockFormat; diagnostic?: string };
/** Requires WebGPU types from the application. Owns pipelines, borrows device. */
export class TextureGPU {
  constructor(device: GPUDevice);
  device: GPUDevice;
  upload(result: DecodedTexture): Promise<GPUTexture>;
  compress(result: DecodedTexture, format?: BlockFormat | 'rgba8'): Promise<DecodedTexture | CompressedTexture>;
}
export function openTextureCache(backend?: 'auto' | 'opfs' | 'idb' | 'none', name?: string): Promise<{
  backend: 'opfs' | 'idb' | 'none';
  get(key: string): Promise<ArrayBuffer | null | undefined>;
  put(key: string, bytes: ArrayBuffer): Promise<boolean>;
  clear(): Promise<unknown>; close(): void;
}>;
