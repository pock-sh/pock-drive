import { Suspense, useEffect, useState } from 'react'
import { derivativeUrl } from '../../api/governance'
import { NativeVideoPlayer } from '../../components/NativeVideoPlayer'
import { readCameraPath, videoRangeReader, type CameraPath } from '../../lib/minimap'
import { useDerivatives } from '../../components/AecPreview'
import { lazyPage } from '../../lib/build'
import { decodedInPage, mayHoldProRes, startSeconds } from '../../lib/video'
import { MediaFallback, PreviewLoading } from '../common'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'

// Our own video player and its ProRes decoder: only for videos that need it.
const ProPlayer = lazyPage(() => import('../../components/ProPlayer'))

/**
 * A video: the browser's own player when it can play the file, else ours
 * (ProRes always: Chrome plays a ProRes .mov's sound over a black picture
 * rather than failing). The worker's metadata names the codec; files without
 * it try the browser's player first.
 */
function VideoPreview({ source: s, large, fragment, restricted }: { source: MediaSource; large: boolean; fragment?: string; restricted?: boolean }) {
  const q = useDerivatives(s.derivatives)
  const [player, setPlayer] = useState<'native' | 'ours' | null>(null)
  const [failure, setFailure] = useState<string | null>(null)
  const [cameraPath, setCameraPath] = useState<CameraPath | null>(null)
  useEffect(() => {
    if (!(s.mime === 'video/mp4' || /\.mp4$/i.test(s.name)) || !s.size) return
    const c = new AbortController()
    readCameraPath(s.size, videoRangeReader(s.src), c.signal).then(path => {
      if (!c.signal.aborted) setCameraPath(path)
    }).catch(() => {}) // Optional embed; ordinary playback uses its own requests.
    return () => c.abort()
  }, [s.src, s.size, s.mime, s.name])
  // Only QuickTime and MXF files hold ProRes: other videos start at once.
  if (s.derivatives && q.isPending && mayHoldProRes(s.name, s.mime)) return <PreviewLoading block={large} />
  const d = q.data
  const version = d?.version_id ?? s.derivatives?.versionId
  const poster = s.derivatives && d?.items?.some((i) => i.kind === 'poster') ? derivativeUrl(s.derivatives.nodeId, 'poster', version) : s.posterSrc
  // Shot stills are keyed by their start second; searching newest first also handles gaps.
  const nodeId = s.derivatives?.nodeId
  const shots = nodeId && d?.frames ? [...d.frames].sort((a, b) => b - a).map(time => ({
    time, src: derivativeUrl(nodeId, `frame-${time}`, version),
  })) : undefined
  const use = player ?? (decodedInPage(d?.metadata?.codec) ? 'ours' : 'native')
  if (failure !== null) {
    return (
      <MediaFallback
        name={s.name}
        mime={s.mime}
        kind={s.kind}
        reason={large ? `${failure}. Download it to watch it.` : undefined}
        thumbnailSrc={poster ?? s.thumbnailSrc}
        large={large}
        restricted={restricted}
        downloadHref={large ? s.downloadHref : undefined}
      />
    )
  }
  if (use === 'ours') {
    return (
      <div className={`preview preview-media ${large ? 'is-large' : ''}`}>
        <Suspense fallback={<PreviewLoading />}>
          <ProPlayer
            cameraPath={cameraPath} momentUrl={s.momentUrl}
            shots={shots}
            name={s.name}
            src={s.src}
            resolveSrc={s.resolveSrc}
            poster={poster ?? s.thumbnailSrc}
            start={startSeconds(fragment)}
            large={large}
            onFail={setFailure}
          />
        </Suspense>
      </div>
    )
  }
  const frag = fragment ? `#${fragment}` : ''
  return (
    <div className={`preview preview-media ${large ? 'is-large' : ''}`}>
      {/* Refused (HEVC in Firefox, an AVI): our player may still decode it. */}
      <NativeVideoPlayer cameraPath={cameraPath} momentUrl={s.momentUrl} shots={shots} name={s.name} src={`${s.src}${frag}`} poster={poster ?? s.thumbnailSrc} large={large} onFail={() => setPlayer('ours')} />
    </div>
  )
}

export function VideoViewer({ source, large, fragment, restricted }: ViewerProps) {
  return <VideoPreview key={source.id} source={source} large={large} fragment={fragment} restricted={restricted} />
}
