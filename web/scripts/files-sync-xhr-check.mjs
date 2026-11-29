// Checks what rosetta's synchronous URL resolver (a sync XMLHttpRequest in a
// worker) needs from /api/v1/files/{folder}/{path}, against a running local
// drive (dev auth):
//
//   node scripts/files-sync-xhr-check.mjs <drive web URL>
//
// - the worker's sync request carries the session cookie (same origin);
// - it follows the 302 to the bucket (another origin) with its Range header,
//   gets 206, and can read Content-Range (the bucket's CORS exposes it);
// - a missing path is 404; signed out is 401.
// It signs in as carl, uploads one small file into a new folder, and
// trashes the folder afterwards. Playwright comes from PLAYWRIGHT_FROM (see
// below); no GPU needed.
import { createRequire } from 'node:module'

const base = process.argv[2]
if (!base) {
  console.error('usage: node scripts/files-sync-xhr-check.mjs <drive web URL>')
  process.exit(2)
}
const require = createRequire(`${process.env.PLAYWRIGHT_FROM ?? `${process.env.HOME}/code/mdl-web`}/package.json`)
const { chromium } = require('playwright-core')
const browser = await chromium.launch({
  executablePath: process.env.CHROME ?? `${process.env.HOME}/.cache/ms-playwright/chromium-1234/chrome-linux64/chrome`,
  args: ['--disable-gpu', ...(process.env.IGNORE_CERTS ? ['--ignore-certificate-errors'] : [])],
})
const failures = []
const check = (ok, what, detail) => {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${what}${ok ? '' : `: ${JSON.stringify(detail)}`}`)
  if (!ok) failures.push(what)
}

// In a dedicated worker: one synchronous GET, as rosetta's resolver makes it.
const workerSource = `onmessage = ({ data }) => {
  const xhr = new XMLHttpRequest()
  xhr.open('GET', data.url, false)
  xhr.responseType = 'arraybuffer'
  if (data.range) xhr.setRequestHeader('Range', data.range)
  try {
    xhr.send()
  } catch (e) {
    postMessage({ error: String(e) })
    return
  }
  postMessage({
    status: xhr.status,
    responseURL: xhr.responseURL,
    contentRange: xhr.getResponseHeader('Content-Range'),
    text: xhr.response ? new TextDecoder().decode(xhr.response) : null,
  })
}`

const inWorker = (page, url, range) =>
  page.evaluate(
    ([src, url, range]) =>
      new Promise((resolve) => {
        const w = new Worker(URL.createObjectURL(new Blob([src], { type: 'text/javascript' })))
        w.onmessage = ({ data }) => (w.terminate(), resolve(data))
        w.postMessage({ url: new URL(url, location.origin).href, range })
      }),
    [workerSource, url, range],
  )

let folder = null
const context = await browser.newContext()
const page = await context.newPage()
try {
  await page.goto(base)
  folder = await page.evaluate(async () => {
    const h = { 'Content-Type': 'application/json', 'X-Drive-Request': '1' }
    const json = async (r) => {
      if (!r.ok) throw new Error(`${r.url}: ${r.status} ${await r.text()}`)
      return r.json()
    }
    const users = await json(await fetch('/api/v1/dev/users', { headers: h }))
    const carl = users.items.find((u) => u.email === 'carl@pock.example')
    await json(await fetch('/api/v1/dev/login', { method: 'POST', headers: h, body: JSON.stringify({ user_id: carl.id }) }))
    const { root_id } = await json(await fetch('/api/v1/me', { headers: h }))
    const dir = await json(await fetch(`/api/v1/nodes/${root_id}/folders`, { method: 'POST', headers: h, body: JSON.stringify({ name: `sync-xhr-check-${Date.now()}` }) }))
    const data = new TextEncoder().encode('0123456789')
    const t = await json(await fetch('/api/v1/uploads', { method: 'POST', headers: h, body: JSON.stringify({ parent_id: dir.id, name: 'a b.usda', size: data.length, mime: 'text/plain' }) }))
    if (t.method !== 'single') throw new Error(`unexpected upload method ${t.method}`)
    const put = await fetch(t.url, { method: 'PUT', headers: t.headers ?? {}, body: data })
    if (!put.ok) throw new Error(`PUT to the bucket: ${put.status}`)
    await json(await fetch(`/api/v1/uploads/${t.upload_id}/complete`, { method: 'POST', headers: h, body: JSON.stringify({ parts: [] }) }))
    return dir.id
  })

  const file = `/api/v1/files/${folder}/a%20b.usda`
  const ranged = await inWorker(page, file, 'bytes=2-5')
  check(!ranged.error, 'the sync request completed', ranged)
  check(ranged.status === 206 && ranged.text === '2345', 'it followed the redirect to the bucket with Range: 206 and the right bytes', ranged)
  check(!!ranged.responseURL && new URL(ranged.responseURL).origin !== new URL(base).origin, 'the bytes came from the bucket, not the API', ranged.responseURL)
  check(ranged.contentRange === 'bytes 2-5/10', 'Content-Range is readable (the bucket exposes it)', ranged.contentRange)
  const whole = await inWorker(page, file)
  check(whole.status === 200 && whole.text === '0123456789', 'a whole read', whole)
  const missing = await inWorker(page, `/api/v1/files/${folder}/missing.usda`)
  check(missing.status === 404, 'a missing path is 404', missing)

  // Signed out: the same request is refused (it was the cookie that let it through).
  const anon = await browser.newContext()
  const anonPage = await anon.newPage()
  await anonPage.goto(base)
  const refused = await inWorker(anonPage, file)
  check(refused.status === 401, 'signed out, the sync request is 401', refused)
  await anon.close()
} catch (e) {
  check(false, 'setup', String(e))
} finally {
  if (folder) await page.evaluate((id) => fetch(`/api/v1/nodes/${id}`, { method: 'DELETE', headers: { 'X-Drive-Request': '1' } }), folder).catch(() => {})
  await browser.close()
}
if (failures.length) {
  console.log(`${failures.length} failed`)
  process.exit(1)
}
console.log('all passed')
