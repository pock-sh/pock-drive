/// <reference types="vitest/config" />
import { execSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import type { IncomingMessage } from 'node:http'
import { createRequire } from 'node:module'
import { dirname, extname, join, normalize, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import zlib, { brotliCompressSync, gunzipSync, gzipSync } from 'node:zlib'
import react from '@vitejs/plugin-react'
import { defineConfig, type Plugin, type ProxyOptions } from 'vite'
import mdlPin from './vendor/mdl-web/PROVENANCE.json'
import { MDL_OMNI_CORE_BASE } from './src/lib/mdl'
import { ROSETTA_BASE } from './src/lib/rosettaHost'
import { docsModule, llmsIndex, publishedFiles, type Manifest } from './src/docs/llms'

// The SPA is served at https://drive.pock.test through gerry's TLS proxy.
// The Go API's port is owned by gerry (never hardcode it): the same owner
// always gets the same port, so resolving it once at config load is safe.
const PUBLIC_HOST = process.env.DRIVE_WEB_HOST ?? 'drive.pock.test'

function resolveApiPort(): string | null {
  if (process.env.DRIVE_API_PORT) return process.env.DRIVE_API_PORT
  try {
    const out = execSync('gerry port --owner pock-drive/api -q', {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
      timeout: 5000,
    }).trim()
    return /^\d+$/.test(out) ? out : null
  } catch {
    return null
  }
}

/**
 * three.js's Draco decoder, served from our own origin at /vendor/draco/ (the
 * 3D viewer loads it only for Draco-compressed models). DRACOLoader asks for
 * fixed file names, so these can't be ordinary hashed assets.
 */
function threeDecoders(): Plugin {
  const dir = join(dirname(createRequire(import.meta.url).resolve('three')), '../examples/jsm/libs/draco/gltf')
  const files = ['draco_decoder.wasm', 'draco_wasm_wrapper.js']
  const type = (f: string) => (f.endsWith('.wasm') ? 'application/wasm' : 'text/javascript')
  return {
    name: 'pock-three-decoders',
    configureServer(server) {
      server.middlewares.use('/vendor/draco/', (req, res, next) => {
        const f = (req.url ?? '').replace(/^\//, '').split('?')[0]!
        if (!files.includes(f)) return next()
        res.setHeader('Content-Type', type(f))
        res.end(readFileSync(join(dir, f)))
      })
    },
    generateBundle() {
      for (const f of files) this.emitFile({ type: 'asset', fileName: `vendor/draco/${f}`, source: readFileSync(join(dir, f)) })
    },
  }
}

/**
 * rosetta's JS host (vendor/rosetta/js: sources plus the dist/ that
 * scripts/rosetta-host.mjs builds), served as it is at ROSETTA_BASE, never
 * bundled: it loads its wasm and its Web Worker by URL relative to itself.
 * The path names the pinned commit, so these are immutable /assets/ files;
 * the build adds brotli and gzip copies (the 27 MB wasm is 3.6 MB as brotli)
 * that the API serves to browsers that take them.
 */
function rosettaHost(): Plugin {
  const root = fileURLToPath(new URL('./vendor/rosetta/js/', import.meta.url))
  // .wgsl: the host's in-page texture compression shaders (fetched by URL, like its wasm).
  const types: Record<string, string> = { '.js': 'text/javascript', '.wasm': 'application/wasm', '.json': 'application/json', '.wgsl': 'text/plain' }
  let building = false
  const files = () => ['src', 'dist'].flatMap((d) => walk(join(root, d)).map((f) => relative(root, f))).filter((f) => extname(f) in types)
  return {
    name: 'pock-rosetta-host',
    configureServer(server) {
      server.middlewares.use(ROSETTA_BASE, (req, res, next) => {
        const f = normalize(decodeURIComponent((req.url ?? '').split('?')[0]!)).replace(/^[/\\]+/, '')
        const type = types[extname(f)]
        if (!type || f.startsWith('..') || !existsSync(join(root, f))) return next()
        res.setHeader('Content-Type', type)
        res.end(readFileSync(join(root, f)))
      })
    },
    configResolved(config) {
      building = config.command === 'build'
    },
    buildStart() {
      // Only a build needs it (tests and the typecheck don't load the host).
      if (building && !existsSync(join(root, 'dist/build.json'))) return
    },
    generateBundle() {
      if (!existsSync(join(root, 'dist/build.json'))) return
      for (const f of files()) {
        const source = readFileSync(join(root, f))
        const fileName = `${ROSETTA_BASE.slice(1)}${f}`
        this.emitFile({ type: 'asset', fileName, source })
        if (source.length < 1024) continue
        this.emitFile({ type: 'asset', fileName: `${fileName}.br`, source: brotliCompressSync(source, { params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 11, [zlib.constants.BROTLI_PARAM_LGWIN]: 24, [zlib.constants.BROTLI_PARAM_SIZE_HINT]: source.length } }) })
        this.emitFile({ type: 'asset', fileName: `${fileName}.gz`, source: gzipSync(source, { level: 9 }) })
      }
    },
  }
}

/**
 * The archive viewer's 7-Zip decoder (sevenzip-wasm, LGPL: shipped as its own
 * unmodified file, see THIRD_PARTY_NOTICES.md) is a 1.2 MB wasm asset: the
 * build adds brotli and gzip copies (about 450 and 540 KB) that the API
 * serves to browsers that take them, as for rosetta's.
 */
function precompressDecoder(): Plugin {
  return {
    name: 'pock-precompress-decoder',
    enforce: 'post',
    generateBundle(_options, bundle) {
      for (const [fileName, item] of Object.entries(bundle)) {
        if (item.type !== 'asset' || !/(^|\/)sevenzip-wasm-[^/]*\.wasm$/.test(fileName)) continue
        const source = Buffer.from(item.source)
        this.emitFile({ type: 'asset', fileName: `${fileName}.br`, source: brotliCompressSync(source, { params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 11, [zlib.constants.BROTLI_PARAM_SIZE_HINT]: source.length } }) })
        this.emitFile({ type: 'asset', fileName: `${fileName}.gz`, source: gzipSync(source, { level: 9 }) })
      }
    },
  }
}

/**
 * The BSD-3 Omni core MDL modules (OmniPBR, OmniGlass, OmniSurface…), the MDL
 * compiler's search roots, served from mdl-web's omni-core tarball as it is
 * (vendor/mdl-web/PROVENANCE.json) at MDL_OMNI_CORE_BASE.
 */
function mdlOmniCore(): Plugin {
  const tgz = fileURLToPath(new URL(`./vendor/mdl-web/mdl-web-omni-core-${mdlPin.tag.replace(/^v/, '')}.tgz`, import.meta.url))
  let files: Map<string, Buffer> | null = null
  // "omni-core/Base/OmniPBR.mdl" → "Base/OmniPBR.mdl"; LICENSE.md and PROVENANCE.md ship with them.
  const read = () => (files ??= new Map([...untar(gunzipSync(readFileSync(tgz)))].map(([n, b]) => [n.replace(/^omni-core\//, ''), b])))
  return {
    name: 'pock-mdl-omni-core',
    configureServer(server) {
      server.middlewares.use(MDL_OMNI_CORE_BASE, (req, res) => {
        const body = read().get(decodeURIComponent((req.url ?? '').split('?')[0]!).replace(/^\//, ''))
        // A miss is a 404, as the API serves build files: the compiler tries each search root in turn.
        if (!body) {
          res.statusCode = 404
          return res.end()
        }
        res.setHeader('Content-Type', 'text/plain; charset=utf-8')
        res.end(body)
      })
    },
    generateBundle() {
      for (const [name, source] of read()) this.emitFile({ type: 'asset', fileName: `${MDL_OMNI_CORE_BASE.slice(1)}${name}`, source })
    },
  }
}

/**
 * The published docs (docs/docs.json "groups"; src/docs/llms.ts decides):
 * the web app imports them from virtual:drive-docs and renders them at
 * /docs/<page>, /docs/raw/<file> is each page as it is in docs/, and
 * /llms.txt indexes them. Nothing else in docs/ reaches the bundle or dist.
 */
function driveDocs(): Plugin {
  const dir = fileURLToPath(new URL('../docs/', import.meta.url))
  const manifest = () => JSON.parse(readFileSync(join(dir, 'docs.json'), 'utf8')) as Manifest
  const exists = (f: string) => existsSync(join(dir, f))
  const md = 'text/markdown; charset=utf-8'
  const id = 'virtual:drive-docs'
  const resolved = `\0${id}`
  return {
    name: 'pock-drive-docs',
    resolveId(source) {
      return source === id ? resolved : undefined
    },
    load(source) {
      if (source !== resolved) return
      const m = manifest()
      this.addWatchFile(join(dir, 'docs.json'))
      for (const f of publishedFiles(m, exists)) this.addWatchFile(join(dir, f))
      return docsModule(m, exists, (f) => readFileSync(join(dir, f), 'utf8'))
    },
    configureServer(server) {
      // A change anywhere in docs/ rebuilds the module (a file may have joined or left the manifest).
      server.watcher.add(dir)
      const changed = (file: string) => {
        if (!file.startsWith(dir)) return
        const mod = server.moduleGraph.getModuleById(resolved)
        if (!mod) return
        server.moduleGraph.invalidateModule(mod)
        server.ws.send({ type: 'full-reload' })
      }
      for (const ev of ['add', 'change', 'unlink'] as const) server.watcher.on(ev, changed)
      server.middlewares.use((req, res, next) => {
        const path = decodeURIComponent((req.url ?? '').split('?')[0]!)
        const m = manifest()
        if (path === '/llms.txt') {
          res.setHeader('Content-Type', 'text/plain; charset=utf-8')
          return res.end(llmsIndex(m, exists))
        }
        const f = path.startsWith('/docs/raw/') ? path.slice('/docs/raw/'.length) : null
        if (f === null || !publishedFiles(m, exists).includes(f)) return next()
        res.setHeader('Content-Type', md)
        res.end(readFileSync(join(dir, f)))
      })
    },
    generateBundle() {
      const m = manifest()
      this.emitFile({ type: 'asset', fileName: 'llms.txt', source: llmsIndex(m, exists) })
      for (const f of publishedFiles(m, exists)) this.emitFile({ type: 'asset', fileName: `docs/raw/${f}`, source: readFileSync(join(dir, f)) })
    },
  }
}

/** Regular files of a ustar archive. */
function untar(buf: Buffer): Map<string, Buffer> {
  const out = new Map<string, Buffer>()
  for (let at = 0; at + 512 <= buf.length; ) {
    const header = buf.subarray(at, at + 512)
    const field = (o: number, n: number) => header.subarray(o, o + n).toString('utf8').replace(/\0.*$/s, '')
    const name = field(0, 100)
    if (!name) break
    const size = parseInt(field(124, 12).trim() || '0', 8)
    const prefix = field(345, 155)
    const type = field(156, 1)
    if (type === '0' || type === '') out.set(prefix ? `${prefix}/${name}` : name, buf.subarray(at + 512, at + 512 + size))
    at += 512 + Math.ceil(size / 512) * 512
  }
  return out
}

function walk(dir: string): string[] {
  if (!existsSync(dir)) return []
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)]))
}

function apiProxy(target: string): ProxyOptions {
  return {
    target,
    changeOrigin: false, // keep Host: drive.pock.test so cookies/URIs match the SPA origin
    xfwd: true,
    ws: false,
    configure(proxy) {
      // Server-Sent Events must stream through unbuffered: tell every hop
      // (gerry's proxy, anything in front) not to buffer or transform the
      // body. http-proxy copies these headers after this event and pipes the
      // body chunk by chunk. Don't flushHeaders() here: that would send the
      // response before the upstream headers (Content-Type!) are copied.
      proxy.on('proxyRes', (proxyRes: IncomingMessage, req: IncomingMessage) => {
        const type = String(proxyRes.headers['content-type'] ?? '')
        if (type.startsWith('text/event-stream') || req.url?.startsWith('/api/v1/stream')) {
          proxyRes.headers['cache-control'] = 'no-cache, no-transform'
          proxyRes.headers['x-accel-buffering'] = 'no'
          delete proxyRes.headers['content-length']
        }
      })
    },
  }
}

export default defineConfig(({ command, mode }) => {
  const serving = command === 'serve' && mode !== 'test' && !process.env.VITEST
  const port = serving ? resolveApiPort() : null
  if (serving && !port) {
    console.warn('[pock-drive] could not resolve the API port via `gerry port --owner pock-drive/api -q`; /api will not proxy')
  }
  const target = `http://127.0.0.1:${port ?? '0'}`

  return {
    base: '/',
    plugins: [react(), threeDecoders(), rosettaHost(), mdlOmniCore(), driveDocs(), precompressDecoder()],
    // mdl-web finds its wasm and its Web Worker next to itself (new URL(…, import.meta.url)): keep it out of
    // prebundling, and three with it, so the app and mdl-web share one three (TSL keeps module state).
    optimizeDeps: { exclude: ['pointcloud-web', 'pointcloud-three', '@mdl-web/core', '@mdl-web/three', 'three', 'three-gpu-pathtracer', 'three-mesh-bvh'] },
    resolve: {
      // rosetta's three adapter, vendored with its host (vendor/rosetta/PROVENANCE.json).
      alias: { 'rosetta-three': fileURLToPath(new URL('./vendor/rosetta/three/src/index.js', import.meta.url)) },
    },
    // Module workers (mdl-web's compiler imports its wasm glue by URL).
    worker: { format: 'es' },
    build: {
      outDir: 'dist',
      emptyOutDir: true,
      // Off by default: the built site is served without sign-in, and a
      // source map publishes every source file and comment. Set
      // DRIVE_SOURCEMAPS=1 for a local build you want to debug.
      sourcemap: process.env.DRIVE_SOURCEMAPS === '1',
      target: 'es2022',
      // The viewer bench and demo (bench/, demo/; scripts/viewer-bench.mjs, viewer-demo.mjs) build on their own, never into the app.
      ...(process.env.VIEWER_PAGE ? { rollupOptions: { input: fileURLToPath(new URL(`./${process.env.VIEWER_PAGE}/index.html`, import.meta.url)) } } : {}),
    },
    server: {
      host: true,
      // Nothing outside web/: the docs reach the page through virtual:drive-docs, never by path.
      fs: { allow: ['.'] },
      allowedHosts: [PUBLIC_HOST, 'localhost', '127.0.0.1'],
      // HMR goes through the same TLS proxy as the page.
      hmr: process.env.DRIVE_HMR_LOCAL ? undefined : { protocol: 'wss', host: PUBLIC_HOST, clientPort: 443 },
      proxy: port
        ? { '/api': apiProxy(target), '/mcp': apiProxy(target), '/auth': apiProxy(target), '/pock-auth': apiProxy(target), '/healthz': apiProxy(target) }
        : undefined,
    },
    test: {
      environment: 'jsdom',
      setupFiles: ['./src/test/setup.ts'],
      css: false,
      restoreMocks: true,
    },
  }
})
