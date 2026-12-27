import { useEffect, useState, type ReactNode } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router-dom'
import {
  IconAlbum,
  IconBackup,
  IconChevronRight,
  IconCloud,
  IconFile,
  IconGauge,
  IconQueue,
  IconServer,
  IconShield,
  IconSliders,
  IconSparkle,
  IconStorage,
  IconTelegram,
  IconTool,
  IconUpload,
  IconUsers,
} from '../../components/icons'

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
      { to: '/admin/cloud', label: 'Bulut Arşivi', icon: <IconCloud size={16} /> },
      { to: '/admin/alac-repair', label: 'ALAC Onarım', icon: <IconSparkle size={16} /> },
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
  const { pathname } = useLocation()
  const [open, setOpen] = useState(false)
  const here = GROUPS.flatMap((g) => g.items).find((i) => (i.end ? pathname === i.to : pathname.startsWith(i.to))) ?? GROUPS[0].items[0]

  // Choosing a section closes the list it was chosen from.
  useEffect(() => setOpen(false), [pathname])

  return (
    <div className="admin-layout">
      <div>
        <button type="button" className="admin-switch" aria-expanded={open} aria-controls="admin-side" onClick={() => setOpen((o) => !o)}>
          <span>
            {here.icon}
            {here.label}
          </span>
          <IconChevronRight size={18} />
        </button>
        <nav id="admin-side" className={`admin-side ${open ? 'open' : ''}`} aria-label="Yönetim bölümleri">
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
      </div>
      <section className="page" key={pathname} style={{ minWidth: 0 }}>
        <Outlet />
      </section>
    </div>
  )
}
