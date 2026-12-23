import { NavLink, Outlet } from 'react-router-dom'

const LINKS = [
  { to: '/admin', label: 'Genel bakış', end: true },
  { to: '/admin/queue', label: 'Kuyruk' },
  { to: '/admin/requests', label: 'Talepler' },
  { to: '/admin/deliveries', label: 'Teslimatlar' },
  { to: '/admin/telegram', label: 'Telegram' },
  { to: '/admin/library', label: 'Kütüphane' },
  { to: '/admin/upload', label: 'Dosya yükle' },
  { to: '/admin/assets', label: 'Varlıklar' },
  { to: '/admin/rights', label: 'Haklar' },
  { to: '/admin/users', label: 'Kullanıcılar' },
  { to: '/admin/storage', label: 'Depolama' },
  { to: '/admin/remote-store', label: 'Uzak Depo' },
  { to: '/admin/providers', label: 'Sağlayıcılar' },
  { to: '/admin/maintenance', label: 'Bakım' },
  { to: '/admin/backups', label: 'Yedekler' },
]

export function AdminLayout() {
  return (
    <div className="admin-layout">
      <nav className="admin-side" aria-label="Yönetim">
        {LINKS.map((l) => (
          <NavLink key={l.to} to={l.to} end={l.end}>
            {l.label}
          </NavLink>
        ))}
      </nav>
      <section>
        <Outlet />
      </section>
    </div>
  )
}
