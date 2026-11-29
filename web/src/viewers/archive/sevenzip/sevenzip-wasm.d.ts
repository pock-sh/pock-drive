// sevenzip-wasm ships no types: an Emscripten factory (see core.ts for what is used).
declare module 'sevenzip-wasm' {
  const factory: (opts?: Record<string, unknown>) => Promise<unknown>
  export default factory
}
