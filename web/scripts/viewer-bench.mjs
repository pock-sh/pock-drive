// Packs the 3D viewer bench (bench/) or demo (demo/, with --demo) with a
// corpus into a static folder: `python3 serve.py` there (localhost: WebGPU
// needs a secure context), then open /bench/ (window.ready resolves with the
// runs, as JSON) or /demo/ (pick a case, or drop local files).
//
//   node scripts/viewer-bench.mjs [--demo] <out dir> <label>=<file> ...
//
// A USD layer brings its whole folder (what it refers to); a .glb opens as glTF.
// Corpus files are copied into <out dir>/<page>/corpus/: never commit them, nor client files.
import { execFileSync } from 'node:child_process'
import { cpSync, mkdirSync, statSync, writeFileSync } from 'node:fs'
import { basename, dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const web = join(dirname(fileURLToPath(import.meta.url)), '..')
const argv = process.argv.slice(2)
const page = argv[0] === '--demo' ? (argv.shift(), 'demo') : 'bench'
const [out, ...specs] = argv
if (!out || !specs.length) {
  console.error('usage: node scripts/viewer-bench.mjs [--demo] <out dir> <label>=<file> ...')
  process.exit(2)
}
const dest = resolve(out)
// A fresh checkout has no rosetta host dist (git-ignored): build it first (a no-op when it matches the pin).
execFileSync('node', ['scripts/rosetta-host.mjs'], { cwd: web, stdio: 'inherit' })
execFileSync('npx', ['vite', 'build', '--outDir', dest, '--emptyOutDir'], { cwd: web, stdio: 'inherit', env: { ...process.env, VIEWER_PAGE: page } })
cpSync(join(web, 'scripts/viewer-serve.py'), join(dest, 'serve.py'))
const corpus = join(dest, page, 'corpus')
mkdirSync(corpus, { recursive: true })
const cases = specs.map((spec) => {
  const [label, file] = spec.split('=')
  const src = resolve(file)
  const gltf = /\.(glb|gltf)$/i.test(src)
  // Each case gets its own folder, so references resolve as they do in the drive. Only a USD layer refers to
  // its neighbours; a .usdz, Revit file or GLB comes on its own.
  const layered = /\.(usd|usda|usdc)$/i.test(src)
  cpSync(layered ? dirname(src) : src, join(corpus, label, layered ? '' : basename(src)), { recursive: true, dereference: true })
  return { label, entry: `${label}/${basename(src)}`, bytes: statSync(src).size, gltf: gltf || undefined }
})
writeFileSync(join(corpus, 'cases.json'), JSON.stringify(cases, null, 1))
console.log(`${page}: ${dest}/${page}/ with ${cases.length} cases; python3 ${dest}/serve.py`)
