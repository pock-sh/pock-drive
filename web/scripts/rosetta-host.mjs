// Builds rosetta's JS host dist/ (git-ignored) next to the vendored sources in
// vendor/rosetta/js: a jco transpile of the component that vendor/rosetta/PROVENANCE.json
// pins, checked by sha256. The browser loads it from /vendor/rosetta/<commit>/
// (vite.config.ts, rosettaHost), only when someone opens a USD or Revit file.
//
//   node scripts/rosetta-host.mjs              component from $ROSETTA_COMPONENT, else the pinned image (docker)
//   node scripts/rosetta-host.mjs path.wasm    that component (still checked against the pin)
//
// Skips the work when dist/ already matches the pin.
import { transpile, writeFiles } from '@bytecodealliance/jco-transpile'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const web = join(dirname(fileURLToPath(import.meta.url)), '..')
const vendor = join(web, 'vendor/rosetta')
const pin = JSON.parse(readFileSync(join(vendor, 'PROVENANCE.json'), 'utf8'))
const dist = join(vendor, 'js/dist')
const stamp = join(dist, 'build.json')
const sha256 = (b) => createHash('sha256').update(b).digest('hex')

if (existsSync(stamp) && JSON.parse(readFileSync(stamp, 'utf8')).component?.sha256 === pin.component.sha256) {
  console.log(`rosetta host: dist/ already built from ${pin.component.sha256.slice(0, 12)}`)
  process.exit(0)
}

function fromImage() {
  const dir = mkdtempSync(join(tmpdir(), 'rosetta-component-'))
  const out = join(dir, 'rosetta_component.wasm')
  const id = execFileSync('docker', ['create', pin.component.image, '/none'], { encoding: 'utf8' }).trim()
  try {
    execFileSync('docker', ['cp', `${id}:${pin.component.path}`, out])
  } finally {
    execFileSync('docker', ['rm', id], { stdio: 'ignore' })
  }
  return out
}

let wasm = process.argv[2] ?? process.env.ROSETTA_COMPONENT
if (!wasm) {
  if (process.env.ROSETTA_PULL === "1" || process.env.ROSETTA_REQUIRED === "1") {
    wasm = fromImage()
  } else {
    console.log("rosetta host: ROSETTA_COMPONENT not set — skipping optional Rosetta WASM bundle")
    process.exit(0)
  }
}
const bytes = readFileSync(wasm)
const got = sha256(bytes)
if (got !== pin.component.sha256) {
  console.error(`rosetta host: ${wasm} is ${got}, PROVENANCE.json pins ${pin.component.sha256}`)
  process.exit(2)
}

const t = performance.now()
rmSync(dist, { recursive: true, force: true })
const { files } = await transpile(wasm, { name: 'rosetta', instantiation: 'async', outDir: join(dist, 'component') })
await writeFiles(files)

// preview2-shim's browser build, with its one bare import made relative (as rosetta's own build.mjs does).
const shimRoot = join(web, 'node_modules/@bytecodealliance/preview2-shim')
const shimVersion = JSON.parse(readFileSync(join(shimRoot, 'package.json'), 'utf8')).version
const jcoVersion = JSON.parse(readFileSync(join(web, 'node_modules/@bytecodealliance/jco-transpile/package.json'), 'utf8')).version
if (shimVersion !== pin.preview2Shim || jcoVersion !== pin.jcoTranspile) {
  console.error(`rosetta host: installed jco-transpile ${jcoVersion} / preview2-shim ${shimVersion}, pinned ${pin.jcoTranspile} / ${pin.preview2Shim}`)
  process.exit(2)
}
mkdirSync(join(dist, 'shim'), { recursive: true })
cpSync(join(shimRoot, 'dist/browser'), join(dist, 'shim/browser'), { recursive: true })
cpSync(join(shimRoot, 'dist/common'), join(dist, 'shim/common'), { recursive: true })
const inst = join(dist, 'shim/common/instantiation.js')
const bare = 'from "@bytecodealliance/preview2-shim"'
const src = readFileSync(inst, 'utf8')
if (!src.includes(bare)) throw new Error(`preview2-shim ${shimVersion}: ${inst} no longer imports ${bare}`)
writeFileSync(inst, src.replace(bare, 'from "../browser/index.js"'))

const core = readFileSync(join(dist, 'component/rosetta.core.wasm'))
writeFileSync(
  stamp,
  JSON.stringify({ component: { image: pin.component.image, bytes: bytes.length, sha256: got }, core: { bytes: core.length }, jcoTranspile: jcoVersion, preview2Shim: shimVersion }, null, 2) + '\n',
)
console.log(`rosetta host: dist/ built in ${((performance.now() - t) / 1000).toFixed(1)} s (core ${(core.length / 2 ** 20).toFixed(1)} MiB)`)
