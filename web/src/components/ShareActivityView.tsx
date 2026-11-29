import { Suspense, useMemo, useState, type ReactNode } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link as RouterLink } from 'react-router'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { ActivityCount, ActivityEvent, ActivityKind, LinkActivity, ShareActivity } from '../api/types'
import { formatDateTime, formatRelative, plural } from '../lib/format'
import { copyText } from '../lib/keys'
import { clientLabel, flag, linkAddress, linkState, MODE_SHORT, placeKey, placeLabel, STATE_LABEL } from '../lib/links'
import { compact } from '../lib/overview'
import { lazyPage } from '../lib/build'
import { usePref } from '../lib/theme'
import { ChartCard, ColumnChart } from './Charts'
import { Icon, type IconName } from './Icon'
import { LinkEditDialog } from './LinkEditDialog'
import { toast } from './Toast'
import { Badge, Button, EmptyState, ErrorState, IconButton, Segmented, Skeleton, Spinner } from './ui'

const ActivityMap = lazyPage(() => import('./ActivityMap'))

const RANGES = ['7', '30', '90', '365'] as const
type Range = (typeof RANGES)[number]

const KIND: Record<ActivityKind, { label: string; icon: IconName; tone: 'neutral' | 'accent' | 'warn' | 'danger' }> = {
  open: { label: 'Opened', icon: 'link', tone: 'neutral' },
  preview: { label: 'Previewed', icon: 'eye', tone: 'neutral' },
  download: { label: 'Downloaded', icon: 'download', tone: 'accent' },
  upload: { label: 'Uploaded', icon: 'upload', tone: 'accent' },
  failed_password: { label: 'Wrong password', icon: 'lock', tone: 'danger' },
}

/**
 * Who opened share links, from where, and what they looked at or took, for
 * every link on a node and everything inside it (or, for admins, every
 * link). A link is a filter on the same view.
 */
export function ShareActivityView({
  nodeId,
  linkId,
  onLink,
  editId,
  onEditDone,
}: {
  /** null: every link in the drive (admins). */
  nodeId: string | null
  linkId: string | null
  onLink: (id: string | null) => void
  /** A link to open the editor for straight away (from the share page). */
  editId?: string | null
  onEditDone?: () => void
}) {
  const [range, setRange] = usePref<Range>('sharing-range', '30', RANGES)
  const days = Number(range)
  const q = useQuery({
    queryKey: keys.shareActivity(nodeId, days, linkId),
    queryFn: ({ signal }) => (nodeId ? api.shareActivity(nodeId, { days, link_id: linkId }, signal) : api.adminShareActivity({ days, link_id: linkId }, signal)),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  })
  const [editing, setEditing] = useState<string | null>(null)
  const editTarget = editing ?? editId ?? null

  if (q.isPending) return <ActivitySkeleton />
  if (q.isError && !q.data) {
    // A link filter that's gone (revoked long ago, or not theirs) falls back to everything.
    if (linkId)
      return (
        <EmptyState icon="link" title="That link isn’t here" action={<Button onClick={() => onLink(null)}>Show all links</Button>}>
          It may have been revoked before this time range, or belong to another folder.
        </EmptyState>
      )
    return <ErrorState error={q.error} onRetry={() => void q.refetch()} title="Sharing activity didn’t load" />
  }
  const data = q.data
  const stale = q.isFetching && q.isPlaceholderData
  const selectedLink = linkId ? (data.links.find((l) => l.id === linkId) ?? null) : null
  const editLink = editTarget ? (data.links.find((l) => l.id === editTarget) ?? null) : null

  return (
    <div className={`sharing ${stale ? 'is-stale' : ''}`} aria-busy={stale || undefined}>
      <div className="sharing-bar">
        <LinkChips links={data.links} value={linkId} onChange={onLink} />
        <Segmented
          label="Time range"
          value={range}
          onChange={setRange}
          options={[
            { value: '7', label: '7 days' },
            { value: '30', label: '30 days' },
            { value: '90', label: '90 days' },
            { value: '365', label: 'Year' },
          ]}
        />
      </div>

      {data.links.length === 0 ? (
        <EmptyState icon="link" title={nodeId ? 'No share links here' : 'No share links yet'}>
          {nodeId ? 'Make one from Share on this folder or anything in it. Its visitors show up here.' : 'Links people make show up here with who opened them.'}
        </EmptyState>
      ) : (
        <>
          {selectedLink && <LinkHero link={selectedLink} admin={!nodeId} onEdit={() => setEditing(selectedLink.id)} onRevoked={() => onLink(null)} />}
          <Totals data={data} days={days} />
          <WhereCard data={data} />
          <DailyCard data={data} days={days} />
          <div className="sharing-split">
            <FilesCard data={data} />
            <ClientsCard data={data} />
          </div>
          <EventsCard data={data} showLink={!linkId && data.links.length > 1} onLink={onLink} />
          <LinksCard links={data.links} filtered={!!linkId} admin={!nodeId} rootId={nodeId} onLink={onLink} onEdit={setEditing} />
          {data.truncated && <p className="muted sharing-foot">Only the most recent 20,000 events are counted. Pick a shorter time range for exact numbers.</p>}
        </>
      )}

      {editLink && (
        <LinkEditDialog
          link={editLink}
          onClose={() => {
            setEditing(null)
            onEditDone?.()
          }}
        />
      )}
    </div>
  )
}

function ActivitySkeleton() {
  return (
    <div className="sharing" aria-busy="true">
      <Skeleton height={34} width="60%" />
      <div className="sharing-stats">
        {[0, 1, 2, 3, 4].map((i) => (
          <div key={i} className="stat">
            <Skeleton width={70} />
            <Skeleton width={50} height={24} />
          </div>
        ))}
      </div>
      <Skeleton height={340} />
    </div>
  )
}

function LinkChips({ links, value, onChange }: { links: LinkActivity[]; value: string | null; onChange: (id: string | null) => void }) {
  const total = links.length
  return (
    <div className="sharing-chips" role="radiogroup" aria-label="Which link">
      <button type="button" role="radio" aria-checked={value === null} className={`sharing-chip ${value === null ? 'is-on' : ''}`} onClick={() => onChange(null)}>
        All links <span className="sharing-chip-n">{total}</span>
      </button>
      {links.map((l) => {
        const state = linkState(l)
        return (
          <button
            key={l.id}
            type="button"
            role="radio"
            aria-checked={value === l.id}
            className={`sharing-chip ${value === l.id ? 'is-on' : ''} is-${state}`}
            onClick={() => onChange(value === l.id ? null : l.id)}
            title={`${l.node_path || l.node_name || ''}${state !== 'live' ? ` (${STATE_LABEL[state].toLowerCase()})` : ''}`}
          >
            <span className={`sharing-dot is-${state}`} aria-hidden="true" />
            <span className="sharing-chip-addr">{linkAddress(l)}</span>
            {state !== 'live' && <span className="sr-only">, {STATE_LABEL[state]}</span>}
          </button>
        )
      })}
    </div>
  )
}

/** The selected link up top: its address, settings and the tools to change it. */
function LinkHero({ link: l, admin, onEdit, onRevoked }: { link: LinkActivity; admin: boolean; onEdit: () => void; onRevoked: () => void }) {
  const state = linkState(l)
  const url = l.url ?? l.token_url ?? ''
  return (
    <section className={`link-hero is-${state}`} aria-label="This link">
      <div className="link-hero-main">
        <span className="link-hero-icon" aria-hidden="true">
          <Icon name={l.mode === 'upload' ? 'upload' : 'link'} size={20} />
        </span>
        <div className="link-hero-text">
          <div className="link-hero-addr">
            <code>{url.replace(/^https?:\/\//, '')}</code>
            {url && state !== 'revoked' && <IconButton icon="copy" label="Copy link" size={16} onClick={async () => toast((await copyText(url)) ? 'Share link copied' : 'Couldn’t copy the link.')} />}
          </div>
          <div className="link-hero-meta">
            <Badge tone={state === 'live' ? 'accent' : 'danger'}>{STATE_LABEL[state]}</Badge>
            <span>{MODE_SHORT[l.mode]}</span>
            <span>{l.has_password ? 'Password protected' : 'No password'}</span>
            <span title={l.expires_at ? formatDateTime(l.expires_at) : undefined}>{l.expires_at ? `${state === 'expired' ? 'Expired' : 'Expires'} ${formatRelative(l.expires_at)}` : 'Never expires'}</span>
            {l.max_uses !== null && <span>{`${l.uses} of ${l.max_uses} uses`}</span>}
            <span>
              Made by {l.created_by.name} {formatRelative(l.created_at)}
            </span>
            {(admin || l.node_path) && (
              <span>
                For{' '}
                <RouterLink to={`/n/${l.node_id}`} title={l.node_path}>
                  {l.node_name || l.node_path}
                </RouterLink>
              </span>
            )}
          </div>
          {l.slug && l.token_url && (
            <p className="link-hero-also muted">
              Also works at <code>{linkAddress({ slug: null, token_url: l.token_url, url: l.token_url })}</code>
            </p>
          )}
        </div>
      </div>
      {state !== 'revoked' && (
        <div className="link-hero-actions">
          <Button icon="pencil" onClick={onEdit}>
            Edit
          </Button>
          <RevokeButton link={l} onDone={onRevoked} />
        </div>
      )}
    </section>
  )
}

function RevokeButton({ link, onDone, size = 'm' }: { link: LinkActivity; onDone?: () => void; size?: 'm' | 's' }) {
  const qc = useQueryClient()
  const [confirm, setConfirm] = useState(false)
  const m = useMutation({
    mutationFn: () => api.revokeLink(link.id),
    onSuccess: () => {
      toast(`${linkAddress(link)} revoked. It stops working immediately.`)
      void qc.invalidateQueries({ queryKey: ['links'] })
      void qc.invalidateQueries({ queryKey: ['share-activity'] })
      onDone?.()
    },
    onError: (e) => toast(`Couldn’t revoke the link. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  if (!confirm)
    return (
      <Button size={size} variant="danger-ghost" onClick={() => setConfirm(true)}>
        Revoke
      </Button>
    )
  return (
    <span className="confirm-inline" role="group" aria-label="Confirm revoke">
      <Button size={size} variant="danger" busy={m.isPending} onClick={() => m.mutate()} autoFocus>
        Revoke it
      </Button>
      <Button size={size} variant="ghost" onClick={() => setConfirm(false)}>
        Keep
      </Button>
    </span>
  )
}

function Totals({ data, days }: { data: ShareActivity; days: number }) {
  const t = data.totals
  const files = data.files.length
  const zips = data.events.filter((e) => e.kind === 'download' && e.zip && !e.member).length
  const tiles: { label: string; value: string; note?: ReactNode; icon: IconName; warn?: boolean }[] = [
    { label: 'Opens', icon: 'link', value: compact(t.opens), note: 'Times a link was opened' },
    { label: 'Visitors', icon: 'users', value: compact(t.visitors), note: t.visitors ? 'Different people or devices' : 'None yet' },
    { label: 'Previews', icon: 'eye', value: compact(t.previews), note: files ? `of ${plural(files, 'file')}` : 'Files looked at' },
    { label: 'Downloads', icon: 'download', value: compact(t.downloads), note: zips ? `${plural(zips, 'zip')} of a whole folder` : 'Files taken away' },
    { label: 'Countries', icon: 'globe', value: data.geo ? compact(t.countries) : '—', note: data.geo ? (data.countries[0] ? `Most from ${flag(data.countries[0].key)} ${data.countries[0].label}` : 'None yet') : 'Places are off' },
    {
      label: 'Last opened',
      icon: 'clock',
      value: t.last_at ? formatRelative(t.last_at) : 'Not yet',
      note: t.last_at ? [t.last_place ? `${flag(t.last_place.country)} ${placeLabel(t.last_place)}` : null, t.last_client ? clientLabel(t.last_client) : null].filter(Boolean).join(' · ') || undefined : `In the last ${days} days`,
    },
  ]
  if (t.failed_passwords > 0) tiles.push({ label: 'Wrong passwords', icon: 'lock', value: compact(t.failed_passwords), note: 'Attempts that didn’t unlock', warn: true })
  if (t.uploads > 0) tiles.push({ label: 'Uploads', icon: 'upload', value: compact(t.uploads), note: 'Files sent in' })
  return (
    <section className="sharing-stats" aria-label="Totals">
      {tiles.map((s) => (
        <div key={s.label} className={`stat ${s.warn ? 'is-warn' : ''}`}>
          <span className="stat-label">
            <Icon name={s.icon} size={14} /> {s.label}
          </span>
          <span className="stat-value">{s.value}</span>
          {s.note && <span className="stat-note">{s.note}</span>}
        </div>
      ))}
    </section>
  )
}

function WhereCard({ data }: { data: ShareActivity }) {
  const [selected, setSelected] = useState<string | null>(null)
  const places = data.places
  const max = Math.max(1, ...places.map((p) => p.visitors))
  return (
    <section className="sharing-card sharing-where" aria-labelledby="sa-where">
      <header className="sharing-card-head">
        <h2 id="sa-where" className="sharing-h">
          Where it was opened
        </h2>
        <span className="sharing-legend" aria-hidden="true">
          <span className="lg-dot" /> visits <span className="lg-ring" /> downloads
        </span>
      </header>
      {!data.geo ? (
        <p className="muted">Places aren’t looked up on this server (no geolocation database is installed).</p>
      ) : (
        <div className="sharing-where-body">
          <div className="sharing-map">
            <Suspense
              fallback={
                <div className="amap amap-loading">
                  <Spinner label="Loading map" />
                </div>
              }
            >
              <ActivityMap places={places} selected={selected} onSelect={setSelected} label={`Map of ${plural(places.length, 'place')} share links were opened from`} />
            </Suspense>
            {places.length === 0 && <p className="amap-empty">No visits from a known place yet.</p>}
          </div>
          <ol className="place-list" aria-label="Places">
            {places.slice(0, 12).map((p) => {
              const key = placeKey(p)
              return (
                <li key={key}>
                  <button type="button" className={`place-row ${selected === key ? 'is-on' : ''}`} aria-pressed={selected === key} onClick={() => setSelected(selected === key ? null : key)}>
                    <span className="place-flag" aria-hidden="true">
                      {flag(p.country)}
                    </span>
                    <span className="place-name">
                      <span>{p.city || p.region || p.country_name}</span>
                      <span className="muted">{[p.city ? p.region : null, p.country_name].filter(Boolean).join(', ')}</span>
                    </span>
                    <span className="place-bar" aria-hidden="true">
                      <span style={{ width: `${Math.max(4, (p.visitors / max) * 100)}%` }} />
                    </span>
                    <span className="place-n">
                      {plural(p.visitors, 'visitor')}
                      <span className="muted">{[p.previews ? `${p.previews} viewed` : null, p.downloads ? `${p.downloads} downloaded` : null].filter(Boolean).join(', ') || plural(p.opens, 'open')}</span>
                    </span>
                  </button>
                </li>
              )
            })}
            {places.length > 12 && <li className="muted place-more">and {plural(places.length - 12, 'more place')}</li>}
          </ol>
        </div>
      )}
    </section>
  )
}

const METRICS = [
  { key: 'opens', label: 'Opens', unit: ['open', 'opens'] },
  { key: 'visitors', label: 'Visitors', unit: ['visitor', 'visitors'] },
  { key: 'previews', label: 'Previews', unit: ['preview', 'previews'] },
  { key: 'downloads', label: 'Downloads', unit: ['download', 'downloads'] },
] as const
type Metric = (typeof METRICS)[number]['key']

function DailyCard({ data, days }: { data: ShareActivity; days: number }) {
  const [metric, setMetric] = usePref<Metric>('sharing-metric', 'opens', METRICS.map((m) => m.key))
  const m = METRICS.find((x) => x.key === metric)!
  const points = data.daily.map((d) => ({ date: d.day, value: d[metric] }))
  const total = metric === 'visitors' ? data.totals.visitors : points.reduce((a, p) => a + p.value, 0)
  const fmt = (n: number) => plural(n, m.unit[0], m.unit[1])
  return (
    <div className="sharing-daily">
      <ChartCard title={`${m.label} per day`} headline={compact(total)} note={metric === 'visitors' ? `different visitors in ${days} days` : `in ${days} days`} data={points} valueLabel={m.label} format={fmt}>
        <ColumnChart data={points} label={`${m.label} per day, last ${days} days`} format={fmt} axisFormat={compact} height={150} />
      </ChartCard>
      <div className="sharing-daily-pick">
        <Segmented label="Chart shows" value={metric} onChange={setMetric} options={METRICS.map((x) => ({ value: x.key, label: x.label }))} />
      </div>
    </div>
  )
}

function FilesCard({ data }: { data: ShareActivity }) {
  const files = data.files.slice(0, 10)
  const max = Math.max(1, ...files.map((f) => f.previews + f.downloads))
  return (
    <section className="sharing-card" aria-labelledby="sa-files">
      <h2 id="sa-files" className="sharing-h">
        Most looked at
      </h2>
      {files.length === 0 ? (
        <p className="muted">Nothing previewed or downloaded yet.</p>
      ) : (
        <ol className="hbars">
          {files.map((f) => (
            <li key={f.node_id} className="hbar">
              <RouterLink className="hbar-name" to={`/n/${f.node_id}`} title={f.name}>
                {f.name}
              </RouterLink>
              <span className="hbar-track stacked" aria-hidden="true">
                <span className="hbar-fill" style={{ width: `${(f.previews / max) * 100}%` }} />
                <span className="hbar-fill is-dl" style={{ width: `${(f.downloads / max) * 100}%` }} />
              </span>
              <span className="hbar-value">
                {[f.previews ? `${f.previews} viewed` : null, f.downloads ? `${f.downloads} downloaded` : null].filter(Boolean).join(', ')}
                <span className="muted">{plural(f.visitors, 'visitor')}</span>
              </span>
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}

type ClientTab = 'browsers' | 'systems' | 'devices'
const DEVICE_LABEL: Record<string, string> = { desktop: 'Computer', mobile: 'Phone', tablet: 'Tablet', bot: 'Bot or script', other: 'Unknown' }

function ClientsCard({ data }: { data: ShareActivity }) {
  const [tab, setTab] = useState<ClientTab>('browsers')
  const rows: ActivityCount[] = tab === 'browsers' ? data.browsers : tab === 'systems' ? data.systems : data.devices.map((d) => ({ ...d, label: DEVICE_LABEL[d.key] ?? d.label }))
  const total = rows.reduce((a, r) => a + r.count, 0)
  const bots = data.devices.find((d) => d.key === 'bot')?.count ?? 0
  return (
    <section className="sharing-card" aria-labelledby="sa-clients">
      <header className="sharing-card-head">
        <h2 id="sa-clients" className="sharing-h">
          What they used
        </h2>
        <Segmented
          label="Group by"
          value={tab}
          onChange={setTab}
          options={[
            { value: 'browsers', label: 'Browser' },
            { value: 'systems', label: 'System' },
            { value: 'devices', label: 'Device' },
          ]}
        />
      </header>
      {rows.length === 0 ? (
        <p className="muted">No visitors yet.</p>
      ) : (
        <ol className="hbars">
          {rows.slice(0, 8).map((r) => (
            <li key={r.key} className="hbar">
              <span className="hbar-name" title={r.label}>
                {r.label}
              </span>
              <span className="hbar-track" aria-hidden="true">
                <span className={`hbar-fill ${r.key === 'bot' ? 'is-warn' : ''}`} style={{ width: `${(r.count / total) * 100}%` }} />
              </span>
              <span className="hbar-value">
                {Math.round((r.count / total) * 100)}%<span className="muted">{plural(r.count, 'visitor')}</span>
              </span>
            </li>
          ))}
        </ol>
      )}
      {bots > 0 && tab !== 'devices' && (
        <p className="muted sharing-note">
          {plural(bots, 'visitor')} looked like a bot or script (link previews in chat apps, curl and the like).
        </p>
      )}
    </section>
  )
}

type KindFilter = 'all' | ActivityKind

function EventsCard({ data, showLink, onLink }: { data: ShareActivity; showLink: boolean; onLink: (id: string) => void }) {
  const [kind, setKind] = useState<KindFilter>('all')
  const [members, setMembers] = useState(false)
  const [limit, setLimit] = useState(40)
  const byId = useMemo(() => new Map(data.links.map((l) => [l.id, l])), [data.links])
  const visitorNo = useMemo(() => {
    // Short, stable names for anonymous visitors: Visitor 1 is the first seen.
    const order = new Map<string, number>()
    for (const e of [...data.events].reverse()) if (!e.member && !order.has(e.visitor)) order.set(e.visitor, order.size + 1)
    return order
  }, [data.events])
  const memberCount = data.events.filter((e) => e.member).length
  const rows = data.events.filter((e) => (kind === 'all' || e.kind === kind) && (members || !e.member))
  const counts = (k: ActivityKind) => data.events.filter((e) => e.kind === k && (members || !e.member)).length
  const kinds = (['open', 'preview', 'download', 'upload', 'failed_password'] as ActivityKind[]).filter((k) => counts(k) > 0)

  return (
    <section className="sharing-card" aria-labelledby="sa-events">
      <header className="sharing-card-head">
        <h2 id="sa-events" className="sharing-h">
          Activity
        </h2>
        <div className="sharing-card-tools">
          {kinds.length > 1 && (
            <Segmented
              label="Show"
              value={kind}
              onChange={setKind}
              options={[{ value: 'all' as KindFilter, label: 'Everything' }, ...kinds.map((k) => ({ value: k as KindFilter, label: `${KIND[k].label} ${counts(k)}` }))]}
            />
          )}
          {memberCount > 0 && (
            <label className="check-inline">
              <input type="checkbox" checked={members} onChange={(e) => setMembers(e.target.checked)} />
              Include members ({memberCount})
            </label>
          )}
        </div>
      </header>
      {rows.length === 0 ? (
        <p className="muted">Nothing in this time range.</p>
      ) : (
        <div className="table-wrap">
          <table className="table sharing-events">
            <thead>
              <tr>
                <th scope="col">When</th>
                <th scope="col">What</th>
                <th scope="col">Who</th>
                <th scope="col">Where</th>
                <th scope="col">Browser</th>
                {showLink && <th scope="col">Link</th>}
              </tr>
            </thead>
            <tbody>
              {rows.slice(0, limit).map((e, i) => (
                <EventRow key={`${e.at}-${i}`} e={e} visitor={visitorNo.get(e.visitor)} link={showLink ? byId.get(e.link_id) : undefined} showLink={showLink} onLink={onLink} />
              ))}
            </tbody>
          </table>
        </div>
      )}
      {rows.length > limit && (
        <Button size="s" variant="ghost" onClick={() => setLimit(limit + 100)}>
          Show more ({rows.length - limit} left)
        </Button>
      )}
      {data.events.length >= 300 && <p className="muted sharing-note">The latest 300 events are listed. The totals above count everything in the time range.</p>}
    </section>
  )
}

function EventRow({ e, visitor, link, showLink, onLink }: { e: ActivityEvent; visitor?: number; link?: LinkActivity; showLink: boolean; onLink: (id: string) => void }) {
  const k = KIND[e.kind]
  const what = e.kind === 'download' && e.zip ? `Downloaded ${e.node_name ? `“${e.node_name.replace(/\.zip$/i, '')}”` : 'the folder'} as a zip` : null
  return (
    <tr className={`ev is-${e.kind} ${e.member ? 'is-member' : ''}`}>
      <td className="ev-when" title={formatDateTime(e.at)}>
        {formatRelative(e.at)}
      </td>
      <td className="ev-what">
        <span className={`ev-kind tone-${k.tone}`}>
          <Icon name={k.icon} size={14} />
          {what ?? k.label}
        </span>
        {!what && e.node_name && e.kind !== 'open' && e.kind !== 'failed_password' && (
          <>
            {' '}
            {e.node_id ? (
              <RouterLink to={`/n/${e.node_id}`} className="ev-file" title={e.node_name}>
                {e.node_name}
              </RouterLink>
            ) : (
              <span className="ev-file">{e.node_name}</span>
            )}
          </>
        )}
      </td>
      <td className="ev-who">
        {e.member ? (
          <span title="Signed in to Pock Drive. Not counted in the totals.">
            {e.member.name} <Badge>Member</Badge>
          </span>
        ) : (
          <span title={`${e.ip}${e.visitor ? ` · visitor ${e.visitor}` : ''}`}>
            {visitor ? `Visitor ${visitor}` : 'Visitor'}
            <span className="muted ev-ip">{e.ip}</span>
          </span>
        )}
      </td>
      <td className="ev-where">{e.place ? `${flag(e.place.country)} ${placeLabel(e.place)}` : <span className="muted">{e.ip ? 'Unknown' : '—'}</span>}</td>
      <td className="ev-client">
        {e.client.device === 'bot' ? (
          <span className="ev-bot" title="A bot or script, not a person in a browser">
            <Icon name="code" size={13} /> {clientLabel(e.client)}
          </span>
        ) : (
          clientLabel(e.client)
        )}
      </td>
      {showLink && (
        <td>
          {link ? (
            <button type="button" className="link-btn ev-link" onClick={() => onLink(link.id)}>
              {linkAddress(link)}
            </button>
          ) : null}
        </td>
      )}
    </tr>
  )
}

function LinksCard({
  links,
  filtered,
  admin,
  rootId,
  onLink,
  onEdit,
}: {
  links: LinkActivity[]
  filtered: boolean
  admin: boolean
  rootId: string | null
  onLink: (id: string | null) => void
  onEdit: (id: string) => void
}) {
  const [revoked, setRevoked] = useState(false)
  const shown = links.filter((l) => revoked || linkState(l) !== 'revoked')
  const revokedCount = links.length - links.filter((l) => linkState(l) !== 'revoked').length
  const showItem = admin || links.some((l) => l.node_id !== rootId)
  return (
    <section className="sharing-card" aria-labelledby="sa-links">
      <header className="sharing-card-head">
        <h2 id="sa-links" className="sharing-h">
          {admin ? 'Every share link' : 'Links here'}
        </h2>
        {revokedCount > 0 && (
          <label className="check-inline">
            <input type="checkbox" checked={revoked} onChange={(e) => setRevoked(e.target.checked)} />
            Show revoked ({revokedCount})
          </label>
        )}
      </header>
      <div className="table-wrap">
        <table className="table sharing-links">
          <thead>
            <tr>
              <th scope="col">Address</th>
              {showItem && <th scope="col">For</th>}
              <th scope="col">Access</th>
              <th scope="col">Expires</th>
              <th scope="col" className="num">
                Visitors
              </th>
              <th scope="col" className="num">
                Downloads
              </th>
              <th scope="col">Made by</th>
              <th scope="col">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {shown.map((l) => {
              const state = linkState(l)
              const url = l.url ?? l.token_url ?? ''
              return (
                <tr key={l.id} className={state !== 'live' ? 'is-dead' : ''}>
                  <td>
                    <button type="button" className="link-btn sharing-addr" onClick={() => onLink(l.id)} title="Show only this link’s activity">
                      <span className={`sharing-dot is-${state}`} aria-hidden="true" />
                      {linkAddress(l)}
                    </button>
                    {state !== 'live' && <Badge tone="danger">{STATE_LABEL[state]}</Badge>}
                  </td>
                  {showItem && (
                    <td className="sharing-for">
                      <RouterLink to={`/n/${l.node_id}`} title={l.node_path}>
                        <Icon name={l.node_kind === 'folder' ? 'folder' : 'file'} size={14} /> {l.node_path || l.node_name}
                      </RouterLink>
                    </td>
                  )}
                  <td>
                    {MODE_SHORT[l.mode]}
                    {l.has_password && (
                      <span title="Password protected">
                        {' '}
                        <Icon name="lock" size={13} />
                      </span>
                    )}
                  </td>
                  <td title={l.expires_at ? formatDateTime(l.expires_at) : undefined}>{l.expires_at ? formatRelative(l.expires_at) : <span className="muted">Never</span>}</td>
                  <td className="num">{filtered && l.visitors === 0 && l.opens === 0 ? <span className="muted">—</span> : l.visitors}</td>
                  <td className="num">{filtered && l.downloads === 0 && l.opens === 0 ? <span className="muted">—</span> : l.downloads}</td>
                  <td>{l.created_by.name}</td>
                  <td className="table-act">
                    {state !== 'revoked' && (
                      <>
                        {url && <IconButton icon="copy" label={`Copy ${linkAddress(l)}`} size={16} onClick={async () => toast((await copyText(url)) ? 'Share link copied' : 'Couldn’t copy the link.')} />}
                        <IconButton icon="pencil" label={`Edit ${linkAddress(l)}`} size={16} onClick={() => onEdit(l.id)} />
                        <RevokeButton link={l} size="s" />
                      </>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {filtered && <p className="muted sharing-note">Counts are for the selected link only.</p>}
    </section>
  )
}
