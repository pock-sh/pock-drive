import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useParams } from 'react-router'
import { isApiError, publicApi } from '../api/client'
import { Icon, type IconName } from '../components/Icon'
import { MediaPreview } from '../components/Preview'
import { Spinner } from '../components/ui'
import { formatBytes } from '../lib/format'
import { PublicArchived, sourceFor } from './PublicSharePage'

/** /embed/{token}: a share link's file, full-bleed, for iframes (oEmbed,
 *  Twitter player cards, Notion). Anything that needs more than looking (a
 *  password, a folder to browse, an upload) opens the share page instead. */
export function EmbedPage() {
  const { token = '' } = useParams()
  const info = useQuery({
    queryKey: ['public', token],
    queryFn: () => publicApi.info(token),
    retry: false,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  })
  const page = `/s/${encodeURIComponent(token)}`
  // Media events don't bubble, but they do pass through ancestors' capture.
  const box = useRef<HTMLDivElement>(null)
  const [playing, setPlaying] = useState(false)
  useEffect(() => {
    const el = box.current
    if (!el) return
    const on = (e: Event) => setPlaying(e.type === 'play' || e.type === 'playing')
    for (const t of ['play', 'playing', 'pause', 'ended']) el.addEventListener(t, on, true)
    return () => {
      for (const t of ['play', 'playing', 'pause', 'ended']) el.removeEventListener(t, on, true)
    }
  }, [info.data])

  if (info.isPending)
    return (
      <div className="embed embed-center">
        <Spinner size={22} label="Opening link" />
      </div>
    )
  if (info.isError) {
    const e = info.error
    if (isApiError(e) && e.code === 'link_password_required') return <EmbedNote icon="lock" title="Password protected" href={page} />
    if (isApiError(e) && (e.status === 404 || e.status === 410 || e.code === 'link_expired')) return <EmbedNote icon="link-broken" title="This link no longer works" />
    return <EmbedNote icon="alert" title="This link didn’t open" href={page} />
  }
  const d = info.data
  if (d.requires_password && !d.node) return <EmbedNote icon="lock" title={d.name ?? 'Password protected'} note="Password protected" href={page} />
  if (!d.node) return <EmbedNote icon="link-broken" title="The shared item is no longer available" />
  if (d.mode === 'upload') return <EmbedNote icon="upload" title={d.node.name} note="Upload files to this folder" href={page} />
  if (d.node.kind === 'folder') return <EmbedNote icon="folder" title={d.node.name} note="Folder" href={page} />

  const n = d.node
  if (n.archived)
    return (
      <div ref={box} className="embed">
        <PublicArchived source={sourceFor(token, n, false, true)} />
      </div>
    )
  return (
    <div ref={box} className={`embed ${playing ? 'is-playing' : ''}`}>
      <MediaPreview source={sourceFor(token, n, d.mode === 'download', true, !!d.uses_limited)} large surface="embed" />
      <a className="embed-bar" href={page} target="_blank" rel="noopener">
        <span className="embed-bar-name">{n.name}</span>
        <span className="embed-bar-meta">{formatBytes(n.size)}</span>
        <Icon name="external" size={14} />
      </a>
    </div>
  )
}

function EmbedNote({ icon, title, note, href }: { icon: IconName; title: string; note?: string; href?: string }) {
  let open: ReactNode = null
  if (href)
    open = (
      <a className="btn btn-secondary btn-m" href={href} target="_blank" rel="noopener">
        <span>Open in Pock Drive</span>
        <Icon name="external" size={15} />
      </a>
    )
  return (
    <div className="embed embed-center embed-note">
      <Icon name={icon} size={26} />
      <p className="embed-note-title">{title}</p>
      {note && <p className="muted">{note}</p>}
      {open}
    </div>
  )
}
