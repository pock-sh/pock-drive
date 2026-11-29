import { Suspense, useEffect, useMemo, type ReactNode } from 'react'
import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from '@tanstack/react-query'
import { BrowserRouter, MemoryRouter, Route, Routes } from 'react-router'
import { api, isApiError, onUnauthenticated } from './api/client'
import { keys, shouldRetry } from './api/queries'
import { Toaster } from './components/Toast'
import { ErrorState, Spinner } from './components/ui'
import { lazyPage } from './lib/build'
import { endSession, handleUnauthenticated, SessionProvider, type Session } from './lib/session'
import { UploadProvider } from './lib/uploads'
import { ArchiveRestoreHost } from './components/Archive'
import { ManagedOverrideHost } from './components/Managed'
import { CollectionPage } from './pages/CollectionPage'
import { DrivePathPage, FolderPage } from './pages/FolderPage'
import { NodeRedirect } from './pages/NodeRedirect'
import { NotFoundPage } from './pages/NotFoundPage'
import { SavedSearchPage } from './pages/SavedSearchPage'
import { SearchPage } from './pages/SearchPage'
import { Shell } from './pages/Shell'
import { SignInPage } from './pages/SignInPage'
import { TrashPage } from './pages/TrashPage'

// Split off what most visits never need: clients opening a share link,
// and the admin/token screens.
const PublicSharePage = lazyPage(() => import('./pages/PublicSharePage').then((m) => ({ default: m.PublicSharePage })))
const EmbedPage = lazyPage(() => import('./pages/EmbedPage').then((m) => ({ default: m.EmbedPage })))
const AdminPage = lazyPage(() => import('./pages/admin/AdminPage').then((m) => ({ default: m.AdminPage })))
const LinkDevicePage = lazyPage(() => import('./pages/LinkDevicePage').then((m) => ({ default: m.LinkDevicePage })))
const ActivityPage = lazyPage(() => import('./pages/ActivityPage').then((m) => ({ default: m.ActivityPage })))
const TokensPage = lazyPage(() => import('./pages/TokensPage').then((m) => ({ default: m.TokensPage })))
const ConnectPage = lazyPage(() => import('./pages/ConnectPage').then((m) => ({ default: m.ConnectPage })))
const DocsPage = lazyPage(() => import('./pages/DocsPage').then((m) => ({ default: m.DocsPage })))
const SharingPage = lazyPage(() => import('./pages/SharingPage').then((m) => ({ default: m.SharingPage })))
const DuplicatesPage = lazyPage(() => import('./pages/DuplicatesPage').then((m) => ({ default: m.DuplicatesPage })))
const TagsPage = lazyPage(() => import('./pages/TagsPage').then((m) => ({ default: m.TagsPage })))
const UploadSessionPage = lazyPage(() => import('./pages/UploadSessionPage').then((m) => ({ default: m.UploadSessionPage })))

function Lazy({ children }: { children: ReactNode }) {
  return (
    <Suspense
      fallback={
        <div className="boot">
          <Spinner size={22} label="Loading" />
        </div>
      }
    >
      {children}
    </Suspense>
  )
}

export function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 15_000,
        gcTime: 5 * 60_000,
        retry: shouldRetry,
        refetchOnWindowFocus: true,
      },
      mutations: { retry: false },
    },
  })
}

/**
 * The app. `queryClient` and `initialEntries` are for dev fixtures only
 * (demo/generated/): a client they can reach, and an in-memory router so the
 * app runs under a page that isn't at the site root.
 */
export function App({ queryClient, initialEntries }: { queryClient?: QueryClient; initialEntries?: string[] } = {}) {
  const own = useMemo(makeQueryClient, [])
  const qc = queryClient ?? own
  const routes = (
    <Routes>
      <Route path="/s/:token" element={<Lazy><PublicSharePage /></Lazy>} />
      <Route path="/embed/:token" element={<Lazy><EmbedPage /></Lazy>} />
      <Route path="/*" element={<AuthGate />} />
    </Routes>
  )
  return (
    <QueryClientProvider client={qc}>
      {initialEntries ? <MemoryRouter initialEntries={initialEntries}>{routes}</MemoryRouter> : <BrowserRouter>{routes}</BrowserRouter>}
      <Toaster />
    </QueryClientProvider>
  )
}

function AuthGate() {
  const qc = useQueryClient()
  const config = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity })
  const me = useQuery({
    queryKey: keys.me,
    queryFn: async () => {
      try {
        return await api.me()
      } catch (e) {
        if (isApiError(e) && e.status === 401) return null
        throw e
      }
    },
    staleTime: 60_000,
  })

  useEffect(() => {
    // A 401 from the private API: back to sign-in, unless someone is signed in after all (see handleUnauthenticated).
    onUnauthenticated(() => void handleUnauthenticated(qc))
    return () => onUnauthenticated(null)
  }, [qc])

  if (config.isPending || me.isPending) {
    return (
      <div className="boot">
        <Spinner size={22} label="Loading Pock Drive" />
      </div>
    )
  }
  if (config.isError) return <BootError error={config.error} onRetry={() => void config.refetch()} />
  if (me.isError) return <BootError error={me.error} onRetry={() => void me.refetch()} />
  if (typeof document !== 'undefined' && config.data.brand?.name) document.title = config.data.brand.name
  if (!me.data) return <SignInPage config={config.data} />

  const session: Session = {
    config: config.data,
    me: me.data,
    signOut: async () => {
      try {
        await api.logout()
      } finally {
        endSession(qc, config.data)
      }
    },
  }

  return (
    <SessionProvider value={session}>
      <ManagedOverrideHost />
      <ArchiveRestoreHost />
      <UploadProvider>
        <Routes>
          {/* The drive app sends people here to approve linking; no sidebar, just the question. */}
          <Route path="link" element={<Lazy><LinkDevicePage /></Lazy>} />
          <Route element={<Shell />}>
            <Route index element={<FolderPage />} />
            {/* Folders by path (/drive/Projects/435%20Bourke); /f/<id> permalinks move on to them. */}
            <Route path="drive/*" element={<DrivePathPage />} />
            <Route path="f/:id" element={<FolderPage />} />
            <Route path="n/:id" element={<NodeRedirect />} />
            <Route path="shared" element={<CollectionPage kind="shared" />} />
            <Route path="recent" element={<CollectionPage kind="recent" />} />
            <Route path="trash" element={<TrashPage />} />
            <Route path="search" element={<SearchPage />} />
            <Route path="saved/:id" element={<SavedSearchPage />} />
            <Route path="sharing/:id" element={<Lazy><SharingPage /></Lazy>} />
            <Route path="uploads/:id" element={<Lazy><UploadSessionPage /></Lazy>} />
            <Route path="duplicates" element={<Lazy><DuplicatesPage /></Lazy>} />
            <Route path="tags" element={<Lazy><TagsPage /></Lazy>} />
            <Route path="activity" element={<Lazy><ActivityPage /></Lazy>} />
            <Route path="tokens" element={<Lazy><TokensPage /></Lazy>} />
            <Route path="connect" element={<Lazy><ConnectPage /></Lazy>} />
            <Route path="docs" element={<Lazy><DocsPage /></Lazy>} />
            <Route path="docs/:slug" element={<Lazy><DocsPage /></Lazy>} />
            <Route path="admin" element={<Lazy><AdminPage /></Lazy>} />
            <Route path="admin/:tab" element={<Lazy><AdminPage /></Lazy>} />
            <Route path="*" element={<NotFoundPage />} />
          </Route>
        </Routes>
      </UploadProvider>
    </SessionProvider>
  )
}

function BootError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <div className="boot">
      <ErrorState error={error} onRetry={onRetry} title="Pock Drive didn’t load" />
    </div>
  )
}
