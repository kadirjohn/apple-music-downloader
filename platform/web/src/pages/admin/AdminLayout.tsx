import { NavLink, Outlet } from 'react-router-dom'
import {
  IconAlbum,
  IconBackup,
  IconFile,
  IconGauge,
  IconQueue,
  IconServer,
  IconShield,
  IconSliders,
  IconStorage,
  IconTelegram,
  IconTool,
  IconUpload,
  IconUsers,
} from '../../components/icons'
import type { ReactNode } from 'react'

type Item = { to: string; label: string; icon: ReactNode; end?: boolean }

// Grouped so an operator scanning the sidebar sees the job to be done (triage,
// catalogue, platform) rather than an alphabetical wall of nouns.
const GROUPS: { label: string; items: Item[] }[] = [
  {
    label: 'İzleme',
    items: [
      { to: '/admin', label: 'Genel bakış', icon: <IconGauge size={16} />, end: true },
      { to: '/admin/queue', label: 'Kuyruk', icon: <IconQueue size={16} /> },
      { to: '/admin/requests', label: 'Talepler', icon: <IconFile size={16} /> },
      { to: '/admin/deliveries', label: 'Teslimatlar', icon: <IconTelegram size={16} /> },
    ],
  },
  {
    label: 'Katalog',
    items: [
      { to: '/admin/library', label: 'Kütüphane', icon: <IconAlbum size={16} /> },
      { to: '/admin/upload', label: 'Dosya yükle', icon: <IconUpload size={16} /> },
      { to: '/admin/assets', label: 'Varlıklar', icon: <IconStorage size={16} /> },
      { to: '/admin/rights', label: 'Haklar', icon: <IconShield size={16} /> },
    ],
  },
  {
    label: 'Platform',
    items: [
      { to: '/admin/telegram', label: 'Telegram', icon: <IconTelegram size={16} /> },
      { to: '/admin/storage', label: 'Depolama', icon: <IconStorage size={16} /> },
      { to: '/admin/remote-store', label: 'Uzak depo', icon: <IconServer size={16} /> },
      { to: '/admin/providers', label: 'Sağlayıcılar', icon: <IconSliders size={16} /> },
      { to: '/admin/users', label: 'Kullanıcılar', icon: <IconUsers size={16} /> },
      { to: '/admin/access', label: 'Erişim', icon: <IconShield size={16} /> },
    ],
  },
  {
    label: 'İşletim',
    items: [
      { to: '/admin/maintenance', label: 'Bakım', icon: <IconTool size={16} /> },
      { to: '/admin/backups', label: 'Yedekler', icon: <IconBackup size={16} /> },
    ],
  },
]

export function AdminLayout() {
  return (
    <div className="admin-layout">
      <nav className="admin-side" aria-label="Yönetim bölümleri">
        {GROUPS.map((g) => (
          <div key={g.label} style={{ display: 'contents' }}>
            <div className="group-label">{g.label}</div>
            {g.items.map((item) => (
              <NavLink key={item.to} to={item.to} end={item.end}>
                {item.icon}
                {item.label}
              </NavLink>
            ))}
          </div>
        ))}
      </nav>
      <section style={{ minWidth: 0 }}>
        <Outlet />
      </section>
    </div>
  )
}
