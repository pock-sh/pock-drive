import { Suspense } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api, downloadUrl, isApiError, thumbnailUrl } from '../../api/client'
import { keys, useNode } from '../../api/queries'
import { Icon } from '../../components/Icon'
import { lazyPage } from '../../lib/build'
import { viewsDirectly } from '../../lib/viewer'
import { PreviewLoading } from '../common'
import { ViewerProblem } from '../ViewerProblem'
import type { ProjectPage, Storage } from './model'

// The project's overview model in the drive's own 3D viewer (unchanged: the
// same component and loader every GLB preview uses). The model is a drive file
// pinned by id and version; it is looked up and fetched as the signed-in
// person, so a model they can't read shows as unavailable, without its name.

const ModelViewer = lazyPage(() => import('../../components/ModelViewer'))

const WHERE: Record<Exclude<Storage, 'drive'>, string> = { s3: 'S3', https: 'on the web' }

export function OverviewModel({ model }: { model: ProjectPage['model'] }) {
  if (!model) {
    return (
      <div className="project-model-empty" role="status">
        <span className="empty-mark" aria-hidden="true">
          <Icon name="cube" size={26} strokeWidth={1.4} />
        </span>
        <strong>No overview model yet</strong>
        <p>When the project points at a GLB or glTF model of the building in the drive, it’s shown here.</p>
      </div>
    )
  }
  if (model.storage !== 'drive') {
    return (
      <ViewerProblem title="The overview model is stored outside the drive" icon="cube">
        It’s kept {model.storage === 'https' ? 'on the web' : `in ${WHERE[model.storage]}`}. This page shows a model kept in the drive: move it into the project’s folder and point the project at it.
      </ViewerProblem>
    )
  }
  if (!model.nodeId) {
    return (
      <ViewerProblem title="The overview model can’t be found" icon="cube">
        The project names a drive model without a valid id.
      </ViewerProblem>
    )
  }
  return <DriveModel nodeId={model.nodeId} versionId={model.versionId} sha256={model.sha256} />
}

function DriveModel({ nodeId, versionId, sha256 }: { nodeId: string; versionId: string | null; sha256: string | null }) {
  const q = useNode(nodeId)
  const n = q.data?.node
  const head = n?.current_version
  const pinsOther = !!n && !!versionId && head?.id !== versionId
  // An older pinned version: its size (for the viewer's budget) from the version list.
  const versions = useQuery({ queryKey: keys.versions(nodeId), queryFn: () => api.versions(nodeId), enabled: pinsOther, staleTime: 60_000, retry: false })
  if (q.isPending) return <PreviewLoading block />
  if (q.isError || !n) {
    const hidden = isApiError(q.error) && (q.error.status === 404 || q.error.status === 403)
    return (
      <ViewerProblem title={hidden ? 'The overview model isn’t available to you' : 'Couldn’t look up the overview model'} icon="lock">
        {hidden ? 'It may have been deleted, or it’s in a folder you can’t open.' : 'Try again in a moment.'}
      </ViewerProblem>
    )
  }
  if (!n.can.read) {
    return (
      <ViewerProblem title="The overview model isn’t available to you" icon="lock">
        It’s in a folder you can’t open.
      </ViewerProblem>
    )
  }
  if (n.kind !== 'file' || !viewsDirectly(n.name)) {
    return (
      <ViewerProblem title="The overview model isn’t a GLB or glTF file" icon="cube">
        This page draws GLB and glTF models.
      </ViewerProblem>
    )
  }
  let bytes = n.size
  if (pinsOther) {
    if (versions.isPending) return <PreviewLoading block />
    const v = versions.data?.items.find((x) => x.id === versionId)
    if (!v) {
      return (
        <ViewerProblem title="The model version this project pins isn’t in the drive any more" icon="cube">
          The model file is there, but not the version the project names.
        </ViewerProblem>
      )
    }
    bytes = v.size
  }
  const drift = !pinsOther && !!sha256 && !!head?.sha256 && head.sha256.toLowerCase() !== sha256.toLowerCase()
  const version = versionId ?? head?.id
  const picture = n.thumbnail ? (
    <div className="preview preview-image is-large">
      <img src={thumbnailUrl(n)} alt="" />
    </div>
  ) : null
  return (
    <div className="project-model-view">
      {(drift || pinsOther) && (
        <p className="project-note" role="note">
          {drift ? 'The model in the drive doesn’t match the checksum this project pins.' : `The project pins an older version of the model; the drive has version ${head?.number ?? 'newer'}.`}
        </p>
      )}
      <div className="preview preview-model is-large">
        <Suspense fallback={<PreviewLoading />}>
          <ModelViewer
            key={`${nodeId}:${version ?? ''}`}
            model={{
              name: n.name,
              bytes,
              resolve: (signal) => api.signedContentUrl(nodeId, { disposition: 'inline', version: version ?? undefined }, signal),
              downloadHref: downloadUrl(nodeId, { version: version ?? undefined }),
            }}
            picture={picture}
          />
        </Suspense>
      </div>
    </div>
  )
}
