import { Suspense, useState } from 'react'
import { DerivedPreview } from '../../components/AecPreview'
import { FileIcon } from '../../components/FileIcon'
import { lazyPage } from '../../lib/build'
import { PreviewLoading } from '../common'
import type { ViewerProps } from '../types'
import { ZoomableImage } from './ZoomableImage'

// The small built-in viewers, moved unchanged from components/Preview.tsx's
// MediaPreview switch. Each is one registry entry in viewers/defs/.

// three.js is big: only people who open a model download it.
const ModelViewer = lazyPage(() => import('../../components/ModelViewer'))
const PointCloudPreview = lazyPage(() => import('../../components/PointCloudPreview'))

/** Images the browser draws itself: fit, or 1:1 with drag-to-pan in the big preview. */
export function ImageViewer({ source: s, large, fallback }: ViewerProps) {
  const [loaded, setLoaded] = useState(false)
  const [failed, setFailed] = useState(false)
  if (failed) return <>{fallback}</>
  if (large) return <ZoomableImage key={s.id} source={s} onFail={() => setFailed(true)} />
  return (
    <div className="preview preview-image">
      {!loaded && <PreviewLoading />}
      <img src={s.src} alt={s.name} onLoad={() => setLoaded(true)} onError={() => setFailed(true)} style={loaded ? undefined : { opacity: 0 }} />
    </div>
  )
}

/** HEIC, raw, TIFF, DXF/DWG: the worker's preview image, not the file itself. */
export function DerivedImageViewer({ source: s, large, fallback }: ViewerProps) {
  return (
    <DerivedPreview key={s.id} target={s.derivatives!} fallback={fallback}>
      {(src, onFail) =>
        large ? (
          <ZoomableImage source={{ ...s, id: `${s.id}:preview`, src }} onFail={onFail} />
        ) : (
          <div className="preview preview-image">
            <img src={src} alt={s.name} onError={onFail} />
          </div>
        )
      }
    </DerivedPreview>
  )
}

export function AudioViewer({ source: s, large, fragment, fallback }: ViewerProps) {
  const [failed, setFailed] = useState(false)
  if (failed) return <>{fallback}</>
  const frag = fragment ? `#${fragment}` : ''
  return (
    <div className={`preview preview-audio ${large ? 'is-large' : ''}`}>
      <FileIcon kind="file" mime={s.mime} name={s.name} size={large ? 64 : 40} />
      <audio key={s.id} src={`${s.src}${frag}`} controls preload="metadata" onError={() => setFailed(true)} />
    </div>
  )
}

/** E57, LAS/LAZ, PLY, splats: the native point-cloud reader. */
export function PointCloudViewer({ source: s, large, fallback }: ViewerProps) {
  return (
    <Suspense fallback={<PreviewLoading />}>
      <PointCloudPreview key={s.id} source={s} large={large} fallback={fallback} />
    </Suspense>
  )
}

/** glTF and GLB in the 3D viewer (the big preview; the side panel shows the picture). */
export function GltfModelViewer({ source: s, fallback }: ViewerProps) {
  return (
    <div className="preview preview-model is-large">
      <Suspense fallback={<PreviewLoading />}>
        <ModelViewer
          key={s.id}
          model={{
            name: s.name,
            bytes: s.size,
            resolve: async (signal) => (s.resolveSrc ? s.resolveSrc(signal) : s.src),
            downloadHref: s.downloadHref,
          }}
          picture={s.thumbnailSrc ? fallback : null}
        />
      </Suspense>
    </div>
  )
}
