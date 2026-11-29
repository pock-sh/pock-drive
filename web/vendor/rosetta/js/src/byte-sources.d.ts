/** A synchronous, read-only byte source for the worker's wasi:filesystem. */
export interface ByteSource {
  readonly kind: string;
  readonly size: number;
  /** Copies up to target.length bytes from `at`; short only at end of file. */
  read(target: Uint8Array, options?: { at?: number }): number;
  stats(): ByteSourceStats;
  /** Releases cached blocks (and an owned OPFS handle). */
  close(): void;
}
export interface ByteSourceStats {
  reads: number;
  readBytes: number;
  /** Bytes this source holds in JS memory (a buffer, or cached blocks). */
  residentBytes: number;
  requests?: number;
  fetchedBytes?: number;
  hits?: number;
  misses?: number;
  evictions?: number;
  cachedBytes?: number;
  peakCachedBytes?: number;
}
export interface BlockCacheOptions {
  /** Aligned block size (default 1 MiB, at least 4096). */
  blockBytes?: number;
  /** LRU cache bound (default 32 MiB, at least two blocks). */
  cacheBytes?: number;
  /** Extra blocks fetched past a sequential miss (default 0). */
  readAheadBlocks?: number;
}
export class ByteSourceError extends Error {
  code: "source.size" | "source.io" | "source.changed" | "source.unsupported" | "source.range_unsupported";
  detail?: unknown;
}
export function bufferSource(bytes: ArrayBuffer | ArrayBufferView): ByteSource;
export function blobSource(blob: Blob, options?: { FileReaderSync?: unknown }): ByteSource;
export function opfsSource(handle: FileSystemSyncAccessHandle, options?: { closeHandle?: boolean }): ByteSource;
export function subrangeSource(parent: ByteSource, offset: number, length: number): ByteSource;
export function cachedRangeSource(options: BlockCacheOptions & { size: number; fetchRange(start: number, end: number): Uint8Array; kind?: string }): ByteSource;
export function httpRangeSource(url: string, options?: BlockCacheOptions & { size?: number; headers?: Record<string, string>; credentials?: boolean; XMLHttpRequest?: unknown }): ByteSource & { url: string };
export interface ByteSpool { allocate(size: number): number; write(bytes: Uint8Array, at: number): void; read(target: Uint8Array, at: number): number }
export function spooledRangeSource(options: { size: number; fetchRange(start: number, end: number): Uint8Array; spool: ByteSpool; blockBytes?: number; maxRunBytes?: number; kind?: string }): ByteSource;
export function httpWholeSource(url: string, options?: { headers?: Record<string, string>; credentials?: boolean | "same-origin" | "include"; retry?: { retries?: number } }): ByteSource & { url: string };
export function urlResolver(options: import("./index.js").SourceResolverSpec & { XMLHttpRequest?: unknown }): (path: string) => ByteSource | null;
export type ByteSourceInput = ByteSource | ArrayBuffer | ArrayBufferView | Blob | FileSystemSyncAccessHandle | ({ url: string } & BlockCacheOptions & { size?: number; headers?: Record<string, string> });
export function toByteSource(value: ByteSourceInput, options?: object): ByteSource;
