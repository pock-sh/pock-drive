import { useQuery } from '@tanstack/react-query'
import { Link, NavLink, Navigate, useParams } from 'react-router'
import { govApi, govKeys } from '../../api/governance'
import { api } from '../../api/client'
import { keys } from '../../api/queries'
import { DevicesPanel } from '../../components/DevicesPanel'
import { Icon } from '../../components/Icon'
import { useSession } from '../../lib/session'
import { AccessReviewTab } from './AccessReviewTab'
import { AuditTab } from './AuditTab'
import { ClientReleasesTab } from './ClientReleasesTab'
import { DatabasesTab } from './DatabasesTab'
import { GroupsTab } from './GroupsTab'
import { HoldsTab } from './HoldsTab'
import { IncidentsTab } from './IncidentsTab'
import { OverviewTab } from './OverviewTab'
import { PeopleTab } from './PeopleTab'
import { ServicesTab } from './ServicesTab'
import { ScriptsTab } from './ScriptsTab'
import { SettingsTab } from './SettingsTab'
import { SharingTab } from './SharingTab'
import { StorageTab } from './StorageTab'
import { TransformFreezes } from './TransformFreezes'
import { TransformProviders } from './TransformProviders'
import { TransformRules } from './TransformRules'
import { TransformRuns } from './TransformRuns'
import { TransformsTab } from './TransformsTab'

type Tab = { id: string; label: string }

// Generated folders (docs/transforms.md). Also the whole menu for people who
// manage transforms without being admins.
const TRANSFORMS: { label: string; tabs: Tab[] } = {
  label: 'Transforms',
  tabs: [
    { id: 'transforms', label: 'Transforms' },
    { id: 'rules', label: 'Rules' },
    { id: 'runs', label: 'Runs' },
    { id: 'providers', label: 'Providers' },
    { id: 'freezes', label: 'Freezes' },
  ],
}

// Grouped for the side menu; the narrow-screen row shows the same order.
const SECTIONS: { label?: string; tabs: Tab[] }[] = [
  { tabs: [{ id: 'overview', label: 'Overview' }] },
  {
    label: 'People',
    tabs: [
      { id: 'people', label: 'People' },
      { id: 'groups', label: 'Groups' },
      { id: 'services', label: 'Services' },
      { id: 'review', label: 'Access review' },
      { id: 'devices', label: 'Devices' },
      { id: 'client-releases', label: 'Client releases' },
    ],
  },
  {
    label: 'Data',
    tabs: [
      { id: 'storage', label: 'Storage' },
      { id: 'databases', label: 'Databases' },
      { id: 'scripts', label: 'Scripts' },
      { id: 'holds', label: 'Holds and retention' },
    ],
  },
  TRANSFORMS,
  {
    label: 'Security',
    tabs: [
      { id: 'incidents', label: 'Incidents' },
      { id: 'sharing', label: 'Share links' },
      { id: 'audit', label: 'Audit log' },
    ],
  },
  { tabs: [{ id: 'settings', label: 'Settings' }] },
]

const tabPath = (id: string) => (id === 'overview' ? '/admin' : `/admin/${id}`)

/** Admins, and people an admin allowed to manage transforms (who see only that part). */
export function canManageTransforms(u: { base_role: string; capabilities?: { manage_transforms?: boolean } }) {
  return u.base_role === 'admin' || !!u.capabilities?.manage_transforms
}

function useOpenIncidents(enabled: boolean) {
  return useQuery({ queryKey: govKeys.incidents('open'), queryFn: ({ signal }) => govApi.incidents('open', signal), refetchInterval: 60_000, retry: false, enabled })
}

export function AdminPage() {
  const { me } = useSession()
  const isAdmin = me.user.base_role === 'admin'
  // Databases (docs/databases.md): only on drives that have them on, or
  // switched on but refused to start (the tab then says why).
  const config = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity })
  const dbOn = !!config.data?.databases || !!config.data?.databases_off
  const sections = isAdmin ? SECTIONS.map((s) => ({ ...s, tabs: s.tabs.filter((t) => (t.id !== 'databases' || dbOn) && (t.id !== 'scripts' || !!config.data?.scripts)) })) : [TRANSFORMS]
  const { tab = isAdmin ? 'overview' : 'transforms' } = useParams()
  if (!isAdmin && !canManageTransforms(me.user)) return <Navigate to="/" replace />
  if (!((tab === 'databases' || tab === 'scripts') && config.isPending) && !sections.some((s) => s.tabs.some((t) => t.id === tab))) return <Navigate to={isAdmin ? '/admin' : '/admin/transforms'} replace />
  return (
    <div className="page admin">
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">{isAdmin ? 'Admin' : 'Transforms'}</h1>
          <div className="titleblock-meta">
            <span>{isAdmin ? 'Who can use the drive, what they can do, and everything that happened.' : 'Generated folders: what they’re made with, where they apply, and how their runs went.'}</span>
          </div>
        </div>
      </header>
      {/* The menu comes before anything that shows on some sections only, so
          it stays put as you move between them. */}
      <div className="admin-layout">
        <AdminNav sections={sections} isAdmin={isAdmin} />
        <div className="admin-main">
          {isAdmin && <OpenIncidents onTab={tab} />}
          {tab === 'overview' && <OverviewTab />}
          {tab === 'people' && <PeopleTab />}
          {tab === 'sharing' && <SharingTab />}
          {tab === 'groups' && <GroupsTab />}
          {tab === 'services' && <ServicesTab />}
          {tab === 'devices' && (
            <section className="panel">
              <p className="section-lede">
                Computers running the drive app. A device that hasn’t checked in for 10 minutes shows as offline. Unlinking signs the app out at once.
              </p>
              <DevicesPanel scope="admin" />
            </section>
          )}
          {tab === 'client-releases' && <ClientReleasesTab />}
          {tab === 'review' && <AccessReviewTab />}
          {tab === 'holds' && <HoldsTab />}
          {tab === 'incidents' && <IncidentsTab />}
          {tab === 'storage' && <StorageTab />}
          {tab === 'databases' && <DatabasesTab off={config.data?.databases ? undefined : config.data?.databases_off} />}
          {tab === 'scripts' && <ScriptsTab />}
          {tab === 'settings' && <SettingsTab />}
          {tab === 'audit' && <AuditTab />}
          {tab === 'transforms' && <TransformsTab />}
          {tab === 'rules' && <TransformRules />}
          {tab === 'runs' && <TransformRuns />}
          {tab === 'providers' && <TransformProviders />}
          {tab === 'freezes' && <TransformFreezes />}
        </div>
      </div>
    </div>
  )
}

function AdminNav({ sections, isAdmin }: { sections: { label?: string; tabs: Tab[] }[]; isAdmin: boolean }) {
  const open = useOpenIncidents(isAdmin).data?.items?.length ?? 0
  return (
    <nav className="admin-nav" aria-label="Admin sections">
      {sections.map((s, i) => (
        <div key={s.label ?? i} className="admin-nav-group">
          {s.label && <span className="admin-nav-label">{s.label}</span>}
          {s.tabs.map((t) => (
            <NavLink key={t.id} to={tabPath(t.id)} end className={({ isActive }) => `admin-nav-item ${isActive ? 'is-on' : ''}`}>
              <span>{t.label}</span>
              {t.id === 'incidents' && open > 0 && (
                <span className="admin-nav-count" aria-label={`${open} open`}>
                  {open}
                </span>
              )}
            </NavLink>
          ))}
        </div>
      ))}
    </nav>
  )
}

/** A guard incident still open: say so on every admin page until someone resolves it. */
function OpenIncidents({ onTab }: { onTab: string }) {
  const open = useOpenIncidents(true).data?.items ?? []
  if (!open.length || onTab === 'incidents') return null
  const paused = open.filter((i) => i.actor_paused).length
  return (
    <p className="admin-alert" role="status">
      <Icon name="alert" size={16} />
      <span>
        <strong>{open.length === 1 ? `An incident is open: ${open[0]!.actor.name}` : `${open.length} incidents are open`}.</strong>{' '}
        {paused ? `${paused === 1 ? 'One person’s' : `${paused} people’s`} changes are paused. ` : ''}
        <Link to="/admin/incidents">Review incidents</Link>
      </span>
    </p>
  )
}
