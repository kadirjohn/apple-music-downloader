import { Suspense, lazy, type ReactNode } from 'react'
import { Navigate, Route, Routes, useLocation, useParams } from 'react-router-dom'
import { useGuestOpen } from './api/status'
import { useAuth } from './auth/AuthContext'
import { Layout } from './components/Layout'
import { PublicLayout } from './components/PublicLayout'
import { Skeleton } from './components/ui'
import { AcceptInvite } from './pages/AcceptInvite'
import { Account } from './pages/Account'
import { DeviceLibrary } from './pages/DeviceLibrary'
import { Login } from './pages/Login'
import { MyRequests } from './pages/MyRequests'
import { PublicHome, SharedTrack } from './pages/PublicHome'
import { Search } from './pages/Search'
import { TelegramLink } from './pages/TelegramLink'
import { Track } from './pages/Track'

// A visitor who came for one song should not download the operator's console.
const Admin = lazy(() => import('./pages/admin'))

/**
 * Members only. Someone who is not signed in goes to the visitors' page when the operator
 * has opened it, and to sign-in otherwise; a status that cannot be read counts as closed.
 * The page they came for is remembered either way.
 */
function RequireAuth({ children }: { children: ReactNode }) {
  const { user, loading } = useAuth()
  const guestOpen = useGuestOpen()
  const { pathname } = useLocation()
  const shared = /^\/tracks\/([^/]+)$/.exec(pathname)?.[1]
  if (loading || (!user && guestOpen === undefined)) return <Loading />
  if (user) return <>{children}</>
  if (guestOpen) return <Navigate to={shared ? `/public/t/${shared}` : '/public'} replace />
  return <Navigate to={pathname === '/' ? '/login' : `/login?next=${encodeURIComponent(pathname)}`} replace />
}

function RequireAdmin({ children }: { children: ReactNode }) {
  const { user, loading } = useAuth()
  const { pathname } = useLocation()
  if (loading) return <Loading />
  if (!user) return <Navigate to={`/login?next=${encodeURIComponent(pathname)}`} replace />
  if (!user.is_admin) return <Navigate to="/" replace />
  return <>{children}</>
}

function Loading() {
  return (
    <div className="main">
      <Skeleton lines={4} />
    </div>
  )
}

function SharedRoute() {
  const { trackId = '' } = useParams()
  return <SharedTrack key={trackId} trackId={trackId} />
}

export function App() {
  return (
    <Routes>
      {/* Outside RequireAuth by design: an invitee has no session yet. */}
      <Route path="/invite" element={<AcceptInvite />} />
      <Route path="/login" element={<Login />} />
      <Route path="/public" element={<PublicLayout />}>
        <Route index element={<PublicHome />} />
        <Route path="t/:trackId" element={<SharedRoute />} />
        <Route path="device" element={<DeviceLibrary home="/public" />} />
      </Route>
      <Route element={<Layout />}>
        <Route index element={<RequireAuth><Search /></RequireAuth>} />
        <Route path="tracks/:trackId" element={<RequireAuth><Track /></RequireAuth>} />
        <Route path="requests" element={<RequireAuth><MyRequests /></RequireAuth>} />
        <Route path="device" element={<RequireAuth><DeviceLibrary home="/" /></RequireAuth>} />
        <Route path="account" element={<RequireAuth><Account /></RequireAuth>} />
        <Route path="telegram" element={<RequireAuth><TelegramLink /></RequireAuth>} />
        <Route path="admin/*" element={<RequireAdmin><Suspense fallback={<Skeleton lines={6} />}><Admin /></Suspense></RequireAdmin>} />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}
