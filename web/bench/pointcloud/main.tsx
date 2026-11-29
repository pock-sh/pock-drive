import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { captureOffscreen } from './offscreen'
import PointCloudViewer from '../../src/components/PointCloudViewer'

const params = new URLSearchParams(location.search)
const canvas = /^(\d+)x(\d+)$/.exec(params.get('canvas') ?? '')
if (canvas) {
  const style = document.createElement('style')
  style.textContent = `body { margin: 0 } main { width: ${Number(canvas[1])}px } #root .pointcloud-canvas { width: ${Number(canvas[1])}px !important; height: ${Number(canvas[2])}px !important }`
  document.head.append(style)
}
if (params.has('offscreen')) captureOffscreen()
const file = await fetch('/pointcloud-files').then(r => r.json()) as { name: string; url: string; bytes: number; resolveUrl: string }[]
function Bench() {
  const [mounted, setMounted] = useState(true)
  const [index, setIndex] = useState(Number(params.get('case') ?? 0))
  const source = file[index]
  return <main>
    <h1>Drive point-cloud bench</h1>
    <label>File <select value={index} onChange={e => { setIndex(Number(e.target.value)); setMounted(true) }}>{file.map((f, i) => <option key={i} value={i}>{f.name}</option>)}</select></label>
    <button onClick={() => setMounted(!mounted)}>{mounted ? 'Unmount' : 'Mount'}</button>
    {mounted && <PointCloudViewer key={index} {...source} resolveSrc={async signal => fetch(source.resolveUrl, { signal }).then(r => r.json())} backend={params.get('backend') === 'auto' ? undefined : params.get('backend') === 'webgl2' ? 'webgl2' : 'webgpu'} large downloadHref={source.url} />}
  </main>
}
createRoot(document.getElementById('root')!).render(<Bench />)
