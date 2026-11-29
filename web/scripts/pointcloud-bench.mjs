// Local-only data host + the actual React viewer. Corpus files are read in place, never copied.
// npm run bench:pointcloud -- --smoke|--measure [--dev] [--backend=webgpu|webgl2] [--hardware]
import assert from 'node:assert/strict'
import { createServer as createHttpServer } from 'node:http'
import { createReadStream, mkdirSync, mkdtempSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { homedir } from 'node:os'
import { basename, dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build, createServer, preview } from 'vite'
import react from '@vitejs/plugin-react'
import { chromium } from 'playwright'
import { splatFixture } from './pointcloud-splat-fixtures.mjs'

const args = Object.fromEntries(process.argv.slice(2).map(arg => { const [key, value] = arg.replace(/^--/, '').split('='); return [key, value ?? true] }))
const web = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const corpus = process.env.PC_CORPUS ?? resolve(homedir(), 'pock-pointcloud-corpus')
const files = args.measure ? [
  { path: process.env.PC_AUTZEN ?? resolve(homedir(), 'pointcloud-samples/autzen-copc/autzen-classified.copc.laz') },
  { path: process.env.PC_E57 ?? resolve(homedir(), 'pointcloud-samples/union-station-e57/Union_Station.e57') },
] : [{ path: resolve(corpus, 'public/copc/1.2-with-color.copc.laz') }]
if (!args.measure) {
  for (const file of ['las/1.2-with-color.las', 'laz/simple.laz', 'e57/tinyCartesianFloatRgb.e57', 'ply/simple_binary.ply']) files.push({ path: resolve(corpus, 'public', file) })
  for (const format of ['ply', 'splat', 'spz', 'ksplat']) files.push({ name: `fixture.${format}`, data: await splatFixture(format) })
}
if (args['io-smoke']) {
  files.length = 1
  for (const mode of ['range-unverified', 'whole', 'refused']) files.push({ path: files[0].path, mode })
}
for (const [index, file] of files.entries()) {
  file.name ??= basename(file.path)
  file.bytes = file.data?.length ?? statSync(file.path).size
  file.actualBytes = file.bytes
  if (file.mode === 'refused') file.bytes = 500 * 1048576
  file.url = `/pointcloud-data/${index}/${encodeURIComponent(file.name)}`
}
const totals = files.map(() => ({ bytes: 0, requests: 0, ranged: 0, signed: 0 }))
let objectOrigin
function middleware(req, res, next, object = false) {
  const pathname = new URL(req.url, 'http://localhost').pathname
  if (pathname === '/pointcloud-files') {
    res.setHeader('Content-Type', 'application/json')
    return res.end(JSON.stringify(files.map(({ name, bytes, url }, i) => ({ name, bytes, url, resolveUrl: `/pointcloud-sign/${i}` }))))
  }
  const sign = /^\/pointcloud-sign\/(\d+)$/.exec(pathname)
  if (sign) {
    const index = Number(sign[1]); totals[index].signed++
    res.setHeader('Content-Type', 'application/json')
    return res.end(JSON.stringify(files[index].url))
  }
  const index = files.findIndex(file => file.url === pathname)
  if (index < 0) return next()
  const file = files[index], stats = totals[index]
  if (file.mode && !object) { res.statusCode = 302; res.setHeader('Location', objectOrigin + pathname); return res.end() }
  if (object) { res.setHeader('Access-Control-Allow-Origin', '*'); res.setHeader('Access-Control-Expose-Headers', 'ETag'); res.setHeader('ETag', 'fixture') }
  let start = 0, end = file.actualBytes - 1
  const range = req.headers.range
  if (range && file.mode !== 'whole' && file.mode !== 'refused') {
    const match = /^bytes=(\d+)-(\d*)$/.exec(range)
    if (!match || Number(match[1]) >= file.actualBytes) { res.statusCode = 416; return res.end() }
    start = Number(match[1]); end = Math.min(match[2] ? Number(match[2]) : end, end)
    if (end < start) { res.statusCode = 416; return res.end() }
    res.statusCode = 206
    res.setHeader('Content-Range', `bytes ${start}-${end}/${file.actualBytes}`)
    stats.ranged++
  }
  stats.requests++
  res.setHeader('Accept-Ranges', 'bytes'); res.setHeader('Content-Type', 'application/octet-stream')
  res.setHeader('Content-Length', end - start + 1); res.setHeader('Cache-Control', 'no-store')
  if (file.data) { const data = file.data.subarray(start, end + 1); stats.bytes += data.length; return res.end(data) }
  const stream = createReadStream(file.path, { start, end })
  stream.on('data', chunk => { stats.bytes += chunk.length })
  stream.on('error', error => res.destroy(error))
  res.on('close', () => stream.destroy())
  stream.pipe(res)
}
const dataPlugin = { name: 'pointcloud-bench-data', configureServer(server) { server.middlewares.use(middleware) }, configurePreviewServer(server) { server.middlewares.use(middleware) } }
const outDir = resolve(web, '.local/pointcloud-bench')
// Isolated entry for the existing viewer: avoid packaging unrelated rosetta/MDL assets for every measurement.
const config = {
  configFile: false, root: web, logLevel: 'error', plugins: [react(), dataPlugin],
  optimizeDeps: { exclude: ['pointcloud-web', 'pointcloud-three', 'three'] }, worker: { format: 'es' },
  build: { outDir, emptyOutDir: true, sourcemap: false, target: 'es2022', rollupOptions: { input: resolve(web, 'bench/pointcloud/index.html') } },
  server: { host: '127.0.0.1', port: 0, hmr: false }, preview: { host: '127.0.0.1', port: 0 },
}
const objectServer = createHttpServer((req, res) => middleware(req, res, () => { res.statusCode = 404; res.end() }, true))
await new Promise(resolve => objectServer.listen(0, '127.0.0.1', resolve))
objectOrigin = `http://127.0.0.1:${objectServer.address().port}`
if (!args.dev) await build(config)
const app = args.dev ? await (await createServer(config)).listen() : await preview(config)
const base = app.resolvedUrls.local[0]
if (args.serve) {
  console.log(`${base}bench/pointcloud/?backend=${args.backend ?? 'webgpu'}`)
} else {
  let browser
  // Chromium's Unix socket path cannot fit the long sandbox TMPDIR; keep only browser runtime state here.
  const browserTemp = mkdtempSync('/tmp/drive-pc-')
  mkdirSync(resolve(browserTemp, 'config'))
  const backend = args.backend ?? 'webgl2'
  const canvas = args.canvas && /^(\d+)x(\d+)$/.exec(args.canvas)
  if (args.canvas && (!canvas || +canvas[1] < 1 || +canvas[2] < 1)) throw new Error('--canvas must be WIDTHxHEIGHT')
  const viewport = canvas ? { width: +canvas[1], height: +canvas[2] + 160 } : { width: 900, height: 700 }
  const flags = ['--enable-unsafe-webgpu', '--enable-precise-memory-info', '--js-flags=--max-old-space-size=512']
  // Match pointcloud-web/bench/browser.mjs for hardware. Software stays explicit by default.
  if (args.hardware) flags.push('--enable-features=Vulkan', '--use-angle=vulkan', '--ignore-gpu-blocklist', '--disable-gpu-vsync', '--disable-frame-rate-limit')
  else flags.push('--use-angle=swiftshader', '--use-webgpu-adapter=swiftshader', '--enable-unsafe-swiftshader', '--enable-features=Vulkan', '--disable-vulkan-surface', '--use-vulkan=swiftshader')
  try {
    browser = await chromium.launch({ headless: args.headed !== true, channel: args.fullChrome ? 'chromium' : undefined, args: flags, executablePath: process.env.CHROMIUM_EXECUTABLE, env: { ...process.env, TMPDIR: browserTemp, XDG_CONFIG_HOME: resolve(browserTemp, 'config') } })
    const reports = []
    for (let index = Number(args.start ?? 0); index < Math.min(files.length, Number(args.limit ?? files.length)); index++) {
      const page = await browser.newPage({ viewport })
      const errors = [], requests = []
      page.on('request', request => requests.push(request.url()))
      page.on('pageerror', error => { errors.push(error.message); console.error(error.stack) })
      page.on('console', message => { if (message.type() === 'error' || args.debug) console.error(message.text()) })
      let closedWorkers = 0
      page.on('worker', worker => worker.once('close', () => closedWorkers++))
      await page.addInitScript(() => {
        const Original = window.Worker
        window.workerLifecycle = { created: 0, live: 0, terminated: 0 }
        window.Worker = class extends Original {
          constructor(...args) { super(...args); window.workerLifecycle.created++; window.workerLifecycle.live++ }
          terminate() { if (!this.stopped) { this.stopped = true; window.workerLifecycle.live--; window.workerLifecycle.terminated++ } return super.terminate() }
        }
      })
      try {
        await page.goto(`${base}bench/pointcloud/?${new URLSearchParams({ backend, case: String(index), ...(args.canvas ? { canvas: args.canvas } : {}), ...(args.offscreen ? { offscreen: '1' } : {}) })}`)
        await page.waitForFunction(() => {
          const button = [...document.querySelectorAll('button')].find(b => b.textContent === 'Open point cloud')
          button?.click()
          const run = window.__driveViewer?.runs.at(-1)
          return run?.completeMs !== undefined || run?.path === 'failed'
        }, {}, { timeout: Number(args.timeout ?? (args.measure ? 300000 : 60000)) })
        const run = await page.evaluate(() => window.__driveViewer.runs.at(-1))
        console.log(JSON.stringify({ phase: 'settled', run }))
        if (files[index].mode) {
          assert.equal(run.rangeMode, files[index].mode)
          assert.equal(totals[index].signed, 1, 'More than one content/sign audit per opening')
          if (files[index].mode === 'refused') {
            assert.equal(run.path, 'failed'); assert.match(run.failure.message, /500 MB, over this device’s 384 MB/)
            assert.equal(totals[index].requests, 1, 'Refused file was fetched whole')
            assert.equal((await page.evaluate(() => window.workerLifecycle)).created, 0)
            reports.push({ run, serverAtComplete: { ...totals[index] } }); continue
          }
          if (files[index].mode === 'whole') assert.equal(totals[index].requests, 2, 'Expected one cancelled Range and one whole GET')
        }
        assert.notEqual(run.path, 'failed', JSON.stringify(run.failure))
        assert.equal(run.deviceLost, undefined, 'Device lost before unmount')
        assert.ok(!run.diagnostics?.some(d => (d.message ?? '').includes('effect cleanup')), 'Viewer remounted before completing')
        if (backend !== 'auto') assert.equal(run.backend, backend, 'Unexpected renderer backend')
        if (!args.dev && !run.format.startsWith('splat-')) {
          assert.ok(requests.some(url => /\/assets\/worker-.*\.js/.test(url)), 'Worker was not bundled')
          assert.ok(requests.some(url => /\/assets\/pc_wasm_bg-.*\.wasm/.test(url)), 'WASM was not bundled')
        }
        assert.ok(run.points > 0 && run.firstPointsMs > 0, 'No points were drawn')
        // Count real foreground pixels, rather than accepting just the traversal statistics.
        let foregroundPixels = null
        if (!args.measure) {
          await page.evaluate(async () => {
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
          })
          if (args.offscreen) foregroundPixels = await page.evaluate(() => window.pointCloudOffscreenPixels())
          else {
            const clip = await page.locator('canvas').boundingBox()
            const png = await page.screenshot({ clip })
            if (args.debug) writeFileSync(resolve(web, '.local/pointcloud-smoke.png'), png)
            foregroundPixels = await page.evaluate(async bytes => {
              const bitmap = await createImageBitmap(new Blob([new Uint8Array(bytes)], { type: 'image/png' }))
              const canvas = document.createElement('canvas'); canvas.width = bitmap.width; canvas.height = bitmap.height
              const ctx = canvas.getContext('2d'); ctx.drawImage(bitmap, 0, 0); bitmap.close()
              const pixels = ctx.getImageData(0, 0, canvas.width, canvas.height).data
              let count = 0
              for (let i = 0; i < pixels.length; i += 4) if (pixels[i] > 50 || pixels[i + 1] > 55 || pixels[i + 2] > 60) count++
              return count
            }, [...png])
          }
          assert.ok(foregroundPixels > (run.points <= 5 ? 0 : 20), `No rendered foreground: ${foregroundPixels}`)
        }
        if (!args.measure) {
          const ticks = await page.evaluate(() => window.__driveViewer.runs.at(-1).animationTicks)
          await page.waitForTimeout(300)
          assert.equal(await page.evaluate(() => window.__driveViewer.runs.at(-1).animationTicks), ticks, 'Animation callbacks continued while idle')
        }
        const adapter = run.adapter
        const serverAtComplete = { ...totals[index] }
        const fps = !args.measure || args.orbit ? await page.evaluate(ms => window.__driveViewer.orbit(ms), Number(args.orbit ?? 1000)) : null
        const beforeUnmount = await page.evaluate(() => window.workerLifecycle)
        if (!run.format.startsWith('splat-')) assert.ok(beforeUnmount.live > 0, 'Reader worker missing')
        // Changing render options must keep the source alive and return to a drawn cloud.
        if (!args.measure && run.format === 'copc') {
          const frames = await page.evaluate(() => window.__driveViewer.runs.at(-1).frames)
          await page.getByLabel('Colour', { exact: true }).selectOption('height')
          await page.getByLabel('Point size', { exact: true }).fill('3')
          await page.waitForFunction(frames => { const run = window.__driveViewer.runs.at(-1); return run.frames > frames && run.points > 0 }, frames)
          assert.notEqual((await page.evaluate(() => window.__driveViewer.runs.at(-1))).path, 'failed')
        }
        await page.getByRole('button', { name: 'Unmount', exact: true }).evaluate(button => button.click())
        await page.waitForFunction(() => window.workerLifecycle.live === 0)
        const until = Date.now() + 5000
        while (page.workers().length && Date.now() < until) await new Promise(resolve => setTimeout(resolve, 50))
        assert.equal(page.workers().length, 0, 'Worker contexts survived unmount')
        assert.equal(await page.locator('canvas').count(), 0)
        const afterUnmount = await page.evaluate(() => window.workerLifecycle)
        assert.equal(afterUnmount.created, afterUnmount.terminated)
        if (run.backend === 'webgpu') {
          await page.waitForFunction(() => {
            const loss = window.__driveViewer.runs.at(-1).deviceLost
            return loss?.afterDispose && loss.reason === 'destroyed'
          })
        }
        const deviceLostAfterUnmount = await page.evaluate(() => window.__driveViewer.runs.at(-1).deviceLost)

        // Cancel a fresh open after the probe has allocated its worker but before metadata IO finishes.
        if (!args.measure && index === 0) {
          let blocked
          const waiting = new Promise(resolve => { blocked = resolve })
          const finishRoutes = []
          await page.route('**/pointcloud-data/0/**', async route => {
            const range = /^bytes=0-(\d+)$/.exec(route.request().headers().range ?? '')
            // COPC metadata comes after the 227/375-byte LAS prefix; allow the initial sniff.
            if (range && Number(range[1]) >= 375 && Number(range[1]) !== Math.min(files[0].bytes, 65536) - 1) {
              blocked()
              await new Promise(resolve => finishRoutes.push(resolve))
              await route.abort().catch(() => {})
            } else await route.continue()
          })
          await page.getByRole('button', { name: 'Mount', exact: true }).click()
          await Promise.race([waiting, new Promise((_, reject) => { const timer = setTimeout(() => reject(Error('Probe never reached metadata IO')), 10000); timer.unref() })])
          assert.ok((await page.evaluate(() => window.workerLifecycle)).live > 0)
          await page.getByRole('button', { name: 'Unmount', exact: true }).evaluate(button => button.click())
          finishRoutes.forEach(finish => finish())
          await page.unrouteAll({ behavior: 'wait' })
          await page.waitForFunction(() => window.workerLifecycle.live === 0)
          const until = Date.now() + 5000
          while (page.workers().length && Date.now() < until) await new Promise(resolve => setTimeout(resolve, 50))
          assert.equal(page.workers().length, 0, 'Cancelled probe left a worker context')
        }
        assert.deepEqual(errors, [])
        reports.push({ run, adapter, viewport, foregroundPixels, orbitFps: fps, beforeUnmount, afterUnmount, deviceLostAfterUnmount, closedWorkers, serverAtComplete })
        console.log(JSON.stringify(reports.at(-1)))
      } finally { await page.close() }
    }
    console.log(JSON.stringify({ mode: args.dev ? 'dev' : 'built-preview', backend, renderPath: args.offscreen ? 'offscreen-diagnostic' : 'canvas', browser: browser.version(), flags, reports }, null, 2))
  } finally {
    await browser?.close()
    await new Promise(resolve => objectServer.close(resolve))
    rmSync(browserTemp, { recursive: true, force: true })
    if (args.dev) await app.close()
    else await new Promise(resolve => app.httpServer.close(resolve))
  }
}
