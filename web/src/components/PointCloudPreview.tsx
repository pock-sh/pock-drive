import { Suspense, useState, type ReactNode } from 'react'
import { lazyPage } from '../lib/build'
import { signedDerivativeUrl } from '../api/governance'
import { DerivedPreview, useDerivatives } from './AecPreview'
import type { MediaSource } from './Preview'

const ModelViewer = lazyPage(() => import('./ModelViewer'))
const PointCloudViewer = lazyPage(() => import('./PointCloudViewer'))

/** Native reading is independent of the worker; its existing picture remains useful as a fallback. */
export default function PointCloudPreview({ source, large, fallback }: { source: MediaSource; large: boolean; fallback: ReactNode }) {
  const [reason, setReason] = useState<string>()
  const [mesh, setMesh] = useState(false)
  if (large && !reason && !mesh) return <Suspense fallback={<p role="status">Opening point cloud…</p>}>
    <PointCloudViewer name={source.name} url={source.src} resolveSrc={source.resolveSrc} bytes={source.size} downloadHref={source.downloadHref} large onFailure={setReason} onMesh={() => setMesh(true)} />
  </Suspense>
  const picture = <>
    {reason && <p role="status">{reason}</p>}
    {source.derivatives ? <DerivedPreview target={source.derivatives} fallback={fallback}>
      {(src, onFail) => <div className={`preview preview-image ${large ? 'is-large' : ''}`}><img src={src} alt={source.name} onError={onFail} /></div>}
    </DerivedPreview> : fallback}
  </>
  return mesh ? <MeshPreview source={source} picture={picture} /> : picture
}

/** A face-bearing PLY uses the existing worker GLB/model path, never point vertices. */
function MeshPreview({ source, picture }: { source: MediaSource; picture: ReactNode }) {
  const q = useDerivatives(source.derivatives)
  const model = q.data?.items?.find(item => item.kind === 'model')
  const target = source.derivatives
  if (!model || !target) return <>{picture}</>
  return <Suspense fallback={picture}><ModelViewer model={{
    name: source.name, bytes: model.size, downloadHref: source.downloadHref,
    resolve: signal => signedDerivativeUrl(target.nodeId, 'model', q.data?.version_id ?? target.versionId, signal),
  }} picture={picture} /></Suspense>
}
