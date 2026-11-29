// Lifecycle adapted from pointcloud-web’s React example (b41c7f4), MIT OR Apache-2.0.
import { useEffect, useRef, useState } from 'react'
import { Box3, Color, PerspectiveCamera, RenderPipeline, Scene, WebGPURenderer, type Object3D } from 'three/webgpu'
import { OrbitControls } from 'three/addons/controls/OrbitControls.js'
import { open, probe, type Bounds, type MetricEvent } from 'pointcloud-web'
import { createEDL, loadSplats, type EDLNode, type PointCloudOptions } from 'pointcloud-three'
import { detectPointCloud, pointCloudBudget, pointCloudPlan, retainedPointCount, startPointCloudRun } from '../lib/pointcloud'
import { pointCloudIO } from '../lib/pointcloudIO'
import { ProgressiveCloud, boxBounds, fitCloud } from '../lib/pointcloudScene'
import { SPLAT_LIMIT_REASON, SPLAT_MAX_BYTES, SPLAT_MAX_POINTS, splatCount } from '../lib/pointcloudSplats'
import { addRunDiagnostic, formatCount, type ViewerRun } from '../lib/viewer'
import './PointCloudViewer.css'

type Colour = NonNullable<PointCloudOptions['colorMode']>
interface Props { name: string; url: string; resolveSrc?: (signal?: AbortSignal) => Promise<string>; bytes: number; downloadHref?: string; large?: boolean; backend?: 'webgpu' | 'webgl2'; onFailure?: (reason: string) => void; onMesh?: () => void }

/** Each mount owns its reader, workers, canvas and renderer (including init that finishes after unmount). */
export default function PointCloudViewer({ name, url, resolveSrc, bytes, downloadHref, large = false, backend, onFailure, onMesh }: Props) {
  const host = useRef<HTMLDivElement>(null)
  const resolve = useRef(resolveSrc); resolve.current = resolveSrc
  const meshCallback = useRef(onMesh); meshCallback.current = onMesh
  const failureCallback = useRef(onFailure); failureCallback.current = onFailure
  const settings = useRef<((options: PointCloudOptions) => void) | null>(null)
  const accept = useRef<((accepted: boolean) => void) | null>(null)
  const [status, setStatus] = useState('Reading the point cloud…')
  const [question, setQuestion] = useState(false)
  const [failed, setFailed] = useState(false)
  const [colours, setColours] = useState<Colour[]>([])
  const [colour, setColour] = useState<Colour>('rgb')
  const [size, setSize] = useState(2)
  const [shown, setShown] = useState(0)
  const [total, setTotal] = useState(0)

  useEffect(() => {
    const element = host.current!
    element.dataset.points = '0'; element.dataset.phase = 'loading'; delete element.dataset.error
    setStatus('Reading the point cloud…'); setQuestion(false); setFailed(false)
    setColours([]); setColour('rgb'); setSize(2); setShown(0); setTotal(0)
    const abort = new AbortController()
    const budget = pointCloudBudget()
    const run = startPointCloudRun(name, budget.maxPoints!)
    const started = performance.now()
    let disposed = false, redraw = true, frame = 0, settled = 0, lastUi = 0
    let bounds: Bounds | undefined, fitted = false, final = false, userMoved = false
    let renderer: WebGPURenderer | undefined, initialized: Promise<unknown> | undefined
    let controls: OrbitControls | undefined, pipeline: RenderPipeline | undefined, edl: EDLNode | undefined
    let splats: (Object3D & { dispose(): void }) | undefined
    const scene = new Scene(); scene.background = new Color('#101820')
    const camera = new PerspectiveCamera(60, 1, 0.01, 10000); camera.up.set(0, 0, 1)
    const elapsed = () => performance.now() - started
    const trace = (message: string) => addRunDiagnostic(run, { from: 'viewer', code: 'pointcloud.trace', message: `${elapsed().toFixed(1)} ms: ${message}` })
    trace('effect setup')
    const release = (dispose: () => void) => {
      try { dispose() } catch (error) { addRunDiagnostic(run, { from: 'viewer', code: 'pointcloud.cleanup', message: String(error) }) }
    }
    const fail = (error: unknown) => {
      if (disposed || abort.signal.aborted) return
      run.path = 'failed'; run.failure = { stage: 'pointcloud', code: 'pointcloud.open', message: String(error instanceof Error ? error.message : error) }
      setFailed(true); setStatus(run.failure.message)
      failureCallback.current?.(run.failure.message)
      element.dataset.error = run.failure.message
      abort.abort(); cancelAnimationFrame(frame); release(() => cloud.dispose()); release(() => splats?.dispose())
    }
    const cloud = new ProgressiveCloud(scene, { pointBudget: budget.maxPoints, pointSize: 2, shape: 'circle', colorMode: 'rgb', maxConcurrentLoads: 2, maxUploadsPerFrame: 1 }, fail)
    const metrics = (event: MetricEvent) => {
      if (event.type === 'io') run.bytesFetched = (run.bytesFetched ?? 0) + event.bytes
      if (event.type === 'worker') run.peakWasmBytes = Math.max(run.peakWasmBytes ?? 0, event.peakMemoryBytes)
    }
    const wake = () => {
      if (!frame && !disposed && !abort.signal.aborted && controls && (pipeline || splats)) frame = requestAnimationFrame(animate)
    }
    let settingsTimer = 0, pendingOptions: PointCloudOptions = {}
    settings.current = options => {
      pendingOptions = { ...pendingOptions, ...options }
      clearTimeout(settingsTimer)
      settingsTimer = window.setTimeout(() => {
        if (disposed || abort.signal.aborted) return
        cloud.configure(pendingOptions); pendingOptions = {}; redraw = true; settled = 0; wake()
      }, 200)
    }
    const resize = new ResizeObserver(() => {
      if (!renderer || disposed) return
      const width = Math.max(1, element.clientWidth), height = Math.max(1, element.clientHeight)
      run.viewport = { width, height, pixelRatio: renderer.getPixelRatio() }
      trace(`resize ${width}x${height}`)
      renderer.setSize(width, height); camera.aspect = width / height; camera.updateProjectionMatrix(); redraw = true; wake()
    })
    const orbit = (ms: number) => new Promise<number>(done => {
      if (!controls || disposed || abort.signal.aborted) { done(0); return }
      const start = performance.now(), frames = run.frames ?? 0
      userMoved = true; controls.autoRotate = true; controls.autoRotateSpeed = 30; wake()
      let timer = 0
      const finish = () => {
        clearTimeout(timer); abort.signal.removeEventListener('abort', finish)
        if (controls) controls.autoRotate = false
        wake()
        done(Math.round(((run.frames ?? 0) - frames) * 10000 / Math.max(1, performance.now() - start)) / 10)
      }
      abort.signal.addEventListener('abort', finish, { once: true })
      timer = window.setTimeout(finish, ms)
    })
    const page = window as unknown as { __driveViewer: { runs: ViewerRun[]; orbit?: typeof orbit } }
    page.__driveViewer.orbit = orbit

    const animate = () => {
      frame = 0
      if (disposed || abort.signal.aborted || !renderer || !controls) return
      try {
        run.animationTicks = (run.animationTicks ?? 0) + 1
        const moved = controls.update()
        if (!fitted && !userMoved && (bounds || cloud.count)) {
          controls.target.copy(fitCloud(camera, bounds ?? cloud.bounds)); controls.update()
          // Unknown PLY bounds grow with progressive chunks; frame again when the complete source arrives.
          fitted = true; redraw = true
        }
        const before = splats ? run.points ?? 0 : cloud.stats?.visiblePoints ?? 0
        cloud.update(camera, renderer)
        const stats = cloud.stats
        const points = splats ? run.points! : stats?.visiblePoints ?? 0
        const busy = cloud.needsFrame()
        if (redraw || moved || stats?.uploads || points !== before) {
          if (splats) renderer.render(scene, camera)
          else pipeline!.render()
          run.frames = (run.frames ?? 0) + 1; redraw = false
          if (points > 0) { run.firstPointsMs ??= elapsed(); run.firstPaintMs ??= run.firstPointsMs }
        }
        run.points = points
        element.dataset.points = String(points)
        element.dataset.phase = final && !cloud.previous ? 'lod' : 'preview'
        if (final && points > 0 && !busy) {
          if (++settled >= 5) run.completeMs ??= elapsed()
        } else settled = 0
        if (performance.now() - lastUi > 250) { setShown(points); lastUi = performance.now() }
        if (busy || moved || controls.autoRotate || (final && points > 0 && settled < 5)) wake()
        if (!frame) setShown(points)
      } catch (error) { fail(error) }
    }

    void (async () => {
      const content = new URL(url, location.href).href
      const startProbe = performance.now()
      const io = pointCloudIO({ url: content, resolveSrc: signal => resolve.current?.(signal) ?? Promise.resolve(content), fileSize: bytes, maxBytes: budget.maxBytes!, signal: abort.signal, onMode: mode => { run.rangeMode = mode }, onBytes: count => { run.bytesFetched! += count } })
      const header = await io.read({ offset: 0, length: Math.min(bytes || 65536, 65536) })
      const detected = detectPointCloud(name, header)
      if (!detected) throw new Error('This file isn’t a point cloud that this preview can read.')
      if (detected.kind === 'mesh') {
        run.format = 'ply-mesh'; run.path = 'fallback'; run.probeMs = elapsed()
        if (meshCallback.current) meshCallback.current()
        else fail(new Error('This PLY contains faces. Open it as a model.'))
        return
      }
      run.format = detected.kind === 'splats' ? `splat-${detected.format}` : detected.format
      let maxPoints = budget.maxPoints!
      let splatBytes: Uint8Array | undefined
      if (detected.kind === 'points') {
        // Node reads reuse the signed object URL without another drive audit event.
        const info = await probe({ ...io.source, format: detected.format }, { signal: abort.signal, onMetrics: metrics })
        abort.signal.throwIfAborted()
        run.probeMs = performance.now() - startProbe
        if (info.boundsKnown !== false) bounds = info.bounds
        setTotal(info.pointCount); run.summary = { pointCount: info.pointCount }
        const modes: Colour[] = ['rgb', 'intensity', 'classification'].filter(mode => info.attributes.includes(mode as 'rgb')) as Colour[]
        modes.push('height'); setColours(modes); setColour(modes[0]); cloud.configure({ colorMode: modes[0] })
        const plan = pointCloudPlan(info, budget); maxPoints = plan.maxPoints
        run.plan = plan; run.pointBudget = maxPoints; run.sampled = plan.mode === 'sample'; setStatus(plan.reason)
        if (plan.mode === 'too_large') throw new Error(plan.reason)
        if (plan.mode === 'ask') {
          setQuestion(true)
          const approved = await new Promise<boolean>(resolve => { accept.current = resolve })
          accept.current = null
          if (!approved) return
          abort.signal.throwIfAborted(); setQuestion(false)
        }
      } else {
        run.pointBudget = SPLAT_MAX_POINTS
        if (bytes > SPLAT_MAX_BYTES) throw new Error(SPLAT_LIMIT_REASON)
        splatBytes = await io.readWhole(SPLAT_MAX_BYTES)
        run.points = await splatCount(splatBytes, detected.format)
        abort.signal.throwIfAborted()
        run.probeMs = performance.now() - startProbe
        setTotal(run.points); run.summary = { pointCount: run.points }; setStatus('Opening Gaussian splats…')
      }
      abort.signal.throwIfAborted()
      const initialize = async (webgl: boolean) => {
        renderer = new WebGPURenderer({ forceWebGL: webgl, antialias: false })
        renderer.setPixelRatio(Math.min(devicePixelRatio, 1.5))
        renderer.setSize(Math.max(1, element.clientWidth), Math.max(1, element.clientHeight))
        element.append(renderer.domElement)
        initialized = renderer.init(); await initialized
        abort.signal.throwIfAborted()
        return renderer
      }
      const ready = await initialize(backend === 'webgl2')
      const gpu = ready.backend as unknown as { device?: { adapterInfo: NonNullable<typeof run.adapter>; lost: Promise<{ reason: string; message: string }> }; gl?: WebGL2RenderingContext }
      if (gpu.device) {
        const info = gpu.device.adapterInfo
        run.adapter = { vendor: info.vendor, architecture: info.architecture, device: info.device, description: info.description, isFallbackAdapter: info.isFallbackAdapter }
        void gpu.device.lost.then(info => {
          run.deviceLost = { reason: info.reason, message: info.message, atMs: elapsed(), afterDispose: disposed }
          trace(`device lost: ${info.reason}: ${info.message}; disposed=${disposed}`)
          if (!disposed) {
            console.error('PointCloudViewer device lost', run.deviceLost)
            if (run.failure) run.failure.message += `; device lost (${info.reason}): ${info.message}`
            else fail(new Error(`The 3D device was lost (${info.reason}): ${info.message}`))
          }
        })
      } else if (gpu.gl) {
        const ext = gpu.gl.getExtension('WEBGL_debug_renderer_info')
        run.adapter = { vendor: ext ? gpu.gl.getParameter(ext.UNMASKED_VENDOR_WEBGL) : undefined, description: gpu.gl.getParameter(ext ? ext.UNMASKED_RENDERER_WEBGL : gpu.gl.RENDERER) }
      }
      trace('renderer initialized')
      run.viewport = { width: element.clientWidth, height: element.clientHeight, pixelRatio: ready.getPixelRatio() }
      camera.aspect = Math.max(1, element.clientWidth) / Math.max(1, element.clientHeight); camera.updateProjectionMatrix()
      run.backend = (ready.backend as unknown as { isWebGPUBackend?: boolean }).isWebGPUBackend ? 'webgpu' : 'webgl2'
      controls = new OrbitControls(camera, ready.domElement); controls.enableDamping = true
      controls.addEventListener('start', () => { userMoved = true })
      controls.addEventListener('change', () => { redraw = true; wake() })
      resize.observe(element)
      if (detected.kind === 'splats') {
        const object = await loadSplats({ bytes: splatBytes!, format: detected.format, signal: abort.signal })
        if (disposed) { object.dispose(); return }
        splats = object; scene.add(object)
        const box = new Box3().setFromObject(object)
        if (box.isEmpty()) throw new Error('This splat file has no readable bounds.')
        bounds = boxBounds(box.min, box.max)
        setStatus(run.backend === 'webgl2' ? 'Gaussian splats. Sorting uses this device’s CPU.' : 'Gaussian splats.')
      } else {
        edl = createEDL(ready, scene, camera, { strength: 1, radius: 1.5 })
        pipeline = new RenderPipeline(ready, edl)
        wake()
        const source = await open({ ...io.source, format: detected.format }, { signal: abort.signal, workers: 1, maxPoints, onMetrics: metrics, onProgress: event => { cloud.add(event); wake() } })
        if (disposed || abort.signal.aborted) { source.dispose(); return }
        // Only unknown probe bounds may need a final fit; never override an interaction.
        if (!bounds && !userMoved) fitted = false
        bounds ??= source.info.bounds
        cloud.setSource(source)
        run.retainedPoints = await retainedPointCount(source)
        run.sampled = !!source.info.sampled
        setTotal(source.info.pointCount)
        if (!run.sampled && detected.format !== 'copc') setStatus('Drag to orbit. Scroll to zoom.')
      }
      run.openMs = elapsed(); final = true; redraw = true
      wake()
    })().catch(error => { if (!abort.signal.aborted) fail(error) })

    return () => {
      trace('effect cleanup / renderer dispose'); disposed = true; abort.abort(); accept.current?.(false); accept.current = null; settings.current = null
      clearTimeout(settingsTimer)
      cancelAnimationFrame(frame); resize.disconnect(); controls?.dispose()
      if (page.__driveViewer.orbit === orbit) delete page.__driveViewer.orbit
      try {
        release(() => cloud.dispose()); release(() => splats?.dispose()); release(() => edl?.dispose()); release(() => pipeline?.dispose())
      } finally {
        renderer?.domElement.remove()
        // React can unmount while WebGPU is acquiring its device.
        if (renderer) void (initialized ?? Promise.resolve()).then(() => renderer!.dispose(), () => renderer!.dispose()).catch(console.error)
      }
    }
  }, [name, url, bytes, backend])

  return <section className={`pointcloud-viewer ${large ? 'is-large' : ''}`} aria-label={`Point cloud: ${name}`}>
    <div ref={host} className="pointcloud-canvas" data-testid="point-cloud" />
    <div className="pointcloud-tools">
      {colours.length > 0 && !failed && <>
        <label>Colour <select aria-label="Colour" value={colour} onChange={event => { const mode = event.target.value as Colour; setColour(mode); settings.current?.({ colorMode: mode }) }}>
          {colours.map(mode => <option key={mode} value={mode}>{({ rgb: 'RGB', intensity: 'Intensity', classification: 'Classification', height: 'Height', normal: 'Normals' })[mode]}</option>)}
        </select></label>
        <label>Point size <input aria-label="Point size" type="range" min="1" max="8" step="0.5" value={size} onChange={event => { const value = Number(event.target.value); setSize(value); settings.current?.({ pointSize: value }) }} /></label>
      </>}
      <span>{formatCount(shown)} / {formatCount(total)} points</span>
      {downloadHref && <a href={downloadHref} download>Download</a>}
    </div>
    <p role="status" className="pointcloud-status">{status} {question && <button type="button" className="btn btn-secondary btn-s" onClick={() => accept.current?.(true)}>Open point cloud</button>}</p>
  </section>
}
