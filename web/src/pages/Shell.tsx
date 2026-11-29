import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { NavLink, Outlet, useLocation, useNavigate } from 'react-router'
import { ActivityIndicator } from '../components/ActivityIndicator'
import { NotificationBell } from '../components/NotificationBell'
import { Icon, type IconName } from '../components/Icon'
import { PinnedNav } from '../components/PinnedNav'
import { SmartFoldersNav } from '../components/SavedSearches'
import { SearchBox } from '../components/SearchBox'
import { MenuButton, type MenuItem } from '../components/Menu'
import { ShortcutsDialog } from '../components/ShortcutsDialog'
import { PausedBanner } from '../components/PausedBanner'
import { UploadTray } from '../components/UploadTray'
import { Dialog } from '../components/Dialog'
import { toast } from '../components/Toast'
import { Wordmark } from '../components/Wordmark'
import { api, errorMessage } from '../api/client'
import { Button, Field, TextInput } from '../components/ui'
import { Avatar, IconButton, Kbd } from '../components/ui'
import { BASE_ROLE_LABEL } from '../lib/format'
import { useLiveUpdates } from '../lib/live'
import { useSession } from '../lib/session'
import { useTheme } from '../lib/theme'
import { shellShortcut } from '../lib/keys'

export function Shell() {
  const { me } = useSession()
  const qc = useQueryClient()
  const live = useLiveUpdates(qc, true)
  const [navOpen, setNavOpen] = useState(false)
  const [shortcuts, setShortcuts] = useState(false)
  const location = useLocation()
  const searchRef = useRef<HTMLInputElement>(null)

  useEffect(() => setNavOpen(false), [location.pathname])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const action = shellShortcut(e, !!document.querySelector('dialog[open]'))
      if (!action) return
      e.preventDefault()
      if (action === 'shortcuts') {
        setShortcuts(true)
        return
      }
      searchRef.current?.focus()
      searchRef.current?.select()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const isAdmin = me.user.base_role === 'admin'

  return (
    <div className={`app ${navOpen ? 'nav-open' : ''}`}>
      <a href="#main" className="skip-link">
        Skip to content
      </a>
      <aside className="sidebar" aria-label="Sections">
        <div className="sidebar-head">
          <NavLink to="/" className="sidebar-brand" aria-label="Drive home">
            <Wordmark />
          </NavLink>
        </div>
        <nav className="nav">
          <NavItem to="/" icon="drive" label="Drive" end match={(p) => p === '/' || p.startsWith('/f/') || p.startsWith('/drive/') || p === '/drive'} />
          <NavItem to="/shared" icon="inbox" label="Shared with me" />
          <NavItem to="/recent" icon="clock" label="Recent" />
          <NavItem to="/trash" icon="trash" label="Trash" />
          <NavItem to="/duplicates" icon="copy" label="Duplicates" />
          <NavItem to="/tags" icon="tag" label="Tags" />
          {isAdmin ? (
            <>
              <div className="nav-sep" />
              <NavItem to="/admin" icon="shield" label="Admin" />
            </>
          ) : (
            me.user.capabilities?.manage_transforms && (
              <>
                <div className="nav-sep" />
                <NavItem to="/admin/transforms" icon="generated" label="Transforms" match={(p) => p.startsWith('/admin')} />
              </>
            )
          )}
        </nav>
        <PinnedNav />
        <SmartFoldersNav />
        <div className="sidebar-foot">
          <button type="button" className="nav-item nav-quiet" onClick={() => setShortcuts(true)}>
            <Icon name="info" size={17} />
            <span>Keyboard shortcuts</span>
            <Kbd>?</Kbd>
          </button>
        </div>
      </aside>
      <div className="scrim" onClick={() => setNavOpen(false)} aria-hidden="true" />
      <div className="main">
        <header className="topbar">
          <IconButton className="nav-toggle" icon="menu" label="Open navigation" onClick={() => setNavOpen(true)} />
          <SearchBox inputRef={searchRef} />
          <div className="topbar-right">
            {live === 'reconnecting' && (
              <span className="live-status" role="status">
                <span className="live-dot" /> Reconnecting…
              </span>
            )}
            <NotificationBell />
            <ActivityIndicator />
            <UserMenu />
          </div>
        </header>
        <PausedBanner />
        <main id="main" className="content" tabIndex={-1}>
          <Outlet />
        </main>
      </div>
      {/* Copies stack above the drive's uploads; all stay in the corner. */}
      <div className="tray-stack">
        <UploadTray />
      </div>
      <ShortcutsDialog open={shortcuts} onClose={() => setShortcuts(false)} />
    </div>
  )
}

function NavItem({ to, icon, label, end, match }: { to: string; icon: IconName; label: string; end?: boolean; match?: (path: string) => boolean }) {
  const { pathname } = useLocation()
  const forced = match?.(pathname)
  return (
    <NavLink
      to={to}
      end={end}
      className={({ isActive }) => `nav-item ${(forced ?? isActive) ? 'is-active' : ''}`}
      aria-current={forced ? 'page' : undefined}
    >
      <Icon name={icon} size={18} />
      <span>{label}</span>
    </NavLink>
  )
}

function UserMenu() {
  const { me, signOut } = useSession()
  const navigate = useNavigate()
  const [theme, setTheme] = useTheme()
  const [changingPw, setChangingPw] = useState(false)
  const u = me.user
  const items: MenuItem[] = [
    { label: 'Connect apps', icon: 'link', onSelect: () => navigate('/connect') },
    { label: 'API tokens', icon: 'key', onSelect: () => navigate('/tokens') },
    { label: 'Docs', icon: 'doc', onSelect: () => navigate('/docs') },
    ...(u.base_role === 'admin' ? [{ label: 'Admin', icon: 'shield', onSelect: () => navigate('/admin') } as MenuItem] : []),
    ...(u.base_role !== 'admin' && u.capabilities?.manage_transforms ? [{ label: 'Transforms', icon: 'generated', onSelect: () => navigate('/admin/transforms') } as MenuItem] : []),
    'separator',
    { label: 'Match system theme', icon: theme === 'system' ? 'check' : 'monitor', onSelect: () => setTheme('system') },
    { label: 'Light theme', icon: theme === 'light' ? 'check' : 'sun', onSelect: () => setTheme('light') },
    { label: 'Dark theme', icon: theme === 'dark' ? 'check' : 'moon', onSelect: () => setTheme('dark') },
    'separator',
    { label: 'Change password', icon: 'key', onSelect: () => setChangingPw(true) },
    { label: 'Sign out', icon: 'logout', onSelect: () => void signOut().then(() => navigate('/')) },
  ]
  return (
    <div className="user">
      <div className="user-text">
        <span className="user-name">{u.name}</span>
        <span className="user-role">{BASE_ROLE_LABEL[u.base_role]}</span>
      </div>
      <MenuButton items={items} label={`Account menu for ${u.name}`} className="user-btn">
        <Avatar name={u.name} size={30} />
      </MenuButton>
      {changingPw && <ChangePasswordDialog onClose={() => setChangingPw(false)} />}
    </div>
  )
}

function ChangePasswordDialog({ onClose }: { onClose: () => void }) {
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<string | null>(null)
  const valid = next.length >= 8
  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!valid || busy) return
    setBusy(true)
    setErr(null)
    try {
      await api.changePassword(current, next)
      toast('Password updated', { tone: 'success' })
      onClose()
    } catch (ex) {
      setErr(errorMessage(ex))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title="Change password"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" type="submit" form="change-pw-form" busy={busy} disabled={!valid}>Save password</Button>
        </>
      }
    >
      <form id="change-pw-form" className="form-stack" onSubmit={(e) => void submit(e)}>
        <Field label="Current password" htmlFor="pw-current">
          <TextInput id="pw-current" type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" />
        </Field>
        <Field label="New password" hint="At least 8 characters." htmlFor="pw-new">
          <TextInput id="pw-new" type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" />
        </Field>
        {err && <p className="form-error" role="alert">{err}</p>}
      </form>
    </Dialog>
  )
}
