import { useEffect, useState } from 'react'
import { Navigate, Route, Routes } from 'react-router-dom'
import { useAuth } from './auth/AuthContext'
import { statusApi } from './api/endpoints'
import { Layout } from './components/Layout'
import { Login } from './pages/Login'
import { AcceptInvite } from './pages/AcceptInvite'
import { Search } from './pages/Search'
import { Track } from './pages/Track'
import { MyRequests } from './pages/MyRequests'
import { Account } from './pages/Account'
import { TelegramLink } from './pages/TelegramLink'
import { AdminLayout } from './pages/admin/AdminLayout'
import { Dashboard } from './pages/admin/Dashboard'
import { Queue } from './pages/admin/Queue'
import { AdminRequests } from './pages/admin/AdminRequests'
import { Users } from './pages/admin/Users'
import { Storage } from './pages/admin/Storage'
import { Providers } from './pages/admin/Providers'
import { Maintenance } from './pages/admin/Maintenance'
import { Backups } from './pages/admin/Backups'
import { Library } from './pages/admin/Library'
import { Upload } from './pages/admin/Upload'
import { Assets } from './pages/admin/Assets'
import { Rights } from './pages/admin/Rights'
import { Deliveries } from './pages/admin/Deliveries'
import { Telegram } from './pages/admin/Telegram'
import { RemoteStore } from './pages/admin/RemoteStore'
import { Access } from './pages/admin/Access'
import { PublicLayout } from './components/PublicLayout'
import { PublicHome } from './pages/PublicHome'
import { DeviceLibrary } from './pages/DeviceLibrary'

/**
 * The landing redirect for someone who is not signed in.
 *
 * Sending every anonymous visit to /login made the public catalog unreachable through the
 * site's own front door: an operator who opened guest access still saw a sign-in wall at
 * `/`. When login is not required, `/` belongs to the public page; when it is, sign-in is
 * the only honest destination. The setting is read from the same /status call the app
 * already makes, and any failure is treated as "login required" — the safe default.
 */
function useGuestOpen(): boolean | null {
  const [open, setOpen] = useState<boolean | null>(null)
  useEffect(() => {
    let cancelled = false
    statusApi
      .status()
      .then((s) => {
        if (!cancelled) setOpen(!s.login_required)
      })
      .catch(() => {
        if (!cancelled) setOpen(false)
      })
    return () => {
      cancelled = true
    }
  }, [])
  return open
}

function RequireAuth({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth()
  const guestOpen = useGuestOpen()
  if (loading || (!user && guestOpen === null)) return <div className="main">Yükleniyor…</div>
  if (!user) return <Navigate to={guestOpen ? '/public' : '/login'} replace />
  return <>{children}</>
}

function RequireAdmin({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth()
  if (loading) return <div className="main">Yükleniyor…</div>
  if (!user) return <Navigate to="/login" replace />
  if (!user.is_admin) return <Navigate to="/" replace />
  return <>{children}</>
}

export function App() {
  return (
    <Routes>
      {/* Outside RequireAuth by design: an invitee has no session yet. */}
      <Route path="/invite" element={<AcceptInvite />} />
      <Route path="/login" element={<Login />} />
      {/* The public surface deliberately sits outside RequireAuth: a guest has no
          session, and the layout owns its own theme and navigation. */}
      <Route element={<PublicLayout />}>
        <Route path="/public" element={<PublicHome />} />
        <Route path="/public/device" element={<DeviceLibrary />} />
      </Route>
      <Route element={<Layout />}>
        <Route index element={<RequireAuth><Search /></RequireAuth>} />
        <Route path="tracks/:trackId" element={<RequireAuth><Track /></RequireAuth>} />
        <Route path="requests" element={<RequireAuth><MyRequests /></RequireAuth>} />
        <Route path="account" element={<RequireAuth><Account /></RequireAuth>} />
        <Route path="telegram" element={<RequireAuth><TelegramLink /></RequireAuth>} />
        <Route path="admin" element={<RequireAdmin><AdminLayout /></RequireAdmin>}>
          <Route index element={<Dashboard />} />
          <Route path="queue" element={<Queue />} />
          <Route path="requests" element={<AdminRequests />} />
          <Route path="deliveries" element={<Deliveries />} />
          <Route path="telegram" element={<Telegram />} />
          <Route path="library" element={<Library />} />
          <Route path="upload" element={<Upload />} />
          <Route path="assets" element={<Assets />} />
          <Route path="rights" element={<Rights />} />
          <Route path="users" element={<Users />} />
          <Route path="storage" element={<Storage />} />
          <Route path="remote-store" element={<RemoteStore />} />
          <Route path="providers" element={<Providers />} />
          <Route path="maintenance" element={<Maintenance />} />
          <Route path="access" element={<Access />} />
          <Route path="backups" element={<Backups />} />
        </Route>
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}
