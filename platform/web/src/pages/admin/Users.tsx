import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminUser } from '../../api/endpoints'
import { ErrorBanner, roleLabel, Skeleton, stateLabel } from '../../components/ui'

const ROLES = ['user', 'moderator', 'operator', 'admin', 'owner']

/** The invite link is shared outside this app, so it must be absolute. */
function inviteUrl(token: string) {
  return `${window.location.origin}/invite?token=${encodeURIComponent(token)}`
}

export function Users() {
  const [users, setUsers] = useState<AdminUser[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [invite, setInvite] = useState<{ token: string; role: string } | null>(null)
  const [inviteRole, setInviteRole] = useState('user')

  async function copyInvite(token: string) {
    try {
      await navigator.clipboard.writeText(inviteUrl(token))
      setNotice('Bağlantı kopyalandı.')
    } catch {
      setError('Panoya kopyalanamadı; bağlantıyı elle seçebilirsiniz.')
    }
  }

  const load = () => adminApi.users().then((r) => setUsers(r.users)).catch((e) => setError(e instanceof ApiError ? e.message : 'Kullanıcılar yüklenemedi.'))

  useEffect(() => {
    load()
  }, [])

  async function createInvite(role: string) {
    try {
      const res = await adminApi.invite(role)
      setInvite({ token: res.token, role })
      setNotice('Davet oluşturuldu. Bağlantıyı kullanıcıyla paylaşın; tek kullanımlıktır.')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Davet oluşturulamadı.')
    }
  }

  async function patch(id: string, body: { role?: string; status?: string }) {
    try {
      await adminApi.patchUser(id, body)
      setNotice('Kullanıcı güncellendi.')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Güncellenemedi.')
    }
  }

  if (error && !users) return <ErrorBanner message={error} />
  if (!users) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <div className="row" style={{ flexWrap: 'wrap' }}>
        <h1 style={{ marginRight: 'auto' }}>Kullanıcılar</h1>
        <label className="small muted inline-label" htmlFor="invite-role">
          Davet rolü
        </label>
        <select
          id="invite-role"
          className="compact"
          value={inviteRole}
          onChange={(e) => setInviteRole(e.target.value)}
        >
          {ROLES.filter((r) => r !== 'owner').map((r) => (
            <option key={r} value={r}>
              {roleLabel(r)}
            </option>
          ))}
        </select>
        <button className="primary" onClick={() => createInvite(inviteRole)}>
          Davet oluştur
        </button>
      </div>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {invite && (
        <div className="card stack-sm">
          <div className="small muted">
            Tek kullanımlık bağlantı ({roleLabel(invite.role)}). Bağlantıyı kullanıcıyla paylaşın;
            ilk açılışta kendi parolasını belirler.
          </div>
          <div className="row" style={{ gap: 'var(--s-2)' }}>
            <input className="mono" readOnly value={inviteUrl(invite.token)} onFocus={(e) => e.target.select()} />
            <button className="sm" onClick={() => copyInvite(invite.token)}>
              Kopyala
            </button>
          </div>
        </div>
      )}
      <div className="card">
        <div className="table-wrap"><table className="responsive">
          <thead>
            <tr>
              <th>Kullanıcı</th>
              <th>Rol</th>
              <th>Durum</th>
              <th>Limitler</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {users.map((u) => (
              <tr key={u.user_id}>
                <td>
                  <strong>{u.username}</strong>
                  <div className="muted small mono">{u.user_id}</div>
                </td>
                <td>
                  {/* The select's value must be the raw role: setting it to the display
                      label matches no option, so the browser falls back to the first
                      one and every account renders as its lowest role. */}
                  <select
                    className="compact"
                    value={u.role}
                    onChange={(e) => patch(u.user_id, { role: e.target.value })}
                    aria-label={`${u.username} rolü`}
                  >
                    {ROLES.map((r) => (
                      <option key={r} value={r}>
                        {roleLabel(r)}
                      </option>
                    ))}
                  </select>
                </td>
                <td>
                  <span className={`badge ${u.status === 'enabled' ? 'ok' : 'warn'}`}>{stateLabel(u.status)}</span>
                </td>
                <td data-label="Limitler">
                  <LimitsEditor user={u} onSaved={(msg) => { setNotice(msg); load() }} onError={setError} />
                </td>
                <td>
                  <button
                    className={u.status === 'enabled' ? 'danger' : 'primary'}
                    onClick={() => patch(u.user_id, { status: u.status === 'enabled' ? 'suspended' : 'enabled' })}
                  >
                    {u.status === 'enabled' ? 'Askıya al' : 'Etkinleştir'}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
    </div>
  )
}

// Per-account quotas were displayed but not editable, so an operator could see a user
// was capped and had no way to raise the cap.
function LimitsEditor({
  user,
  onSaved,
  onError,
}: {
  user: AdminUser
  onSaved: (msg: string) => void
  onError: (msg: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [limits, setLimits] = useState({
    daily_request_limit: user.limits?.daily_request_limit ?? 0,
    max_active_requests: user.limits?.max_active_requests ?? 0,
    max_batch_tracks: user.limits?.max_batch_tracks ?? 0,
  })

  // Re-sync when the row reloads, unless the editor is open.
  useEffect(() => {
    if (!open) {
      setLimits({
        daily_request_limit: user.limits?.daily_request_limit ?? 0,
        max_active_requests: user.limits?.max_active_requests ?? 0,
        max_batch_tracks: user.limits?.max_batch_tracks ?? 0,
      })
    }
  }, [user, open])

  async function save() {
    setBusy(true)
    onError('')
    try {
      await adminApi.setUserLimits(user.user_id, limits)
      setOpen(false)
      onSaved(`${user.username} limitleri güncellendi.`)
    } catch (err) {
      onError(err instanceof ApiError ? err.message : 'Limitler kaydedilemedi.')
    } finally {
      setBusy(false)
    }
  }

  if (!open) {
    return (
      <div className="row" style={{ gap: 'var(--s-2)' }}>
        <span className="small muted">
          günlük {limits.daily_request_limit} · aktif {limits.max_active_requests} · batch{' '}
          {limits.max_batch_tracks}
        </span>
        <button className="sm ghost" onClick={() => setOpen(true)} aria-label={`${user.username} limitlerini düzenle`}>
          Düzenle
        </button>
      </div>
    )
  }

  const field = (key: keyof typeof limits, label: string) => (
    <div>
      <label htmlFor={`${user.user_id}-${key}`}>{label}</label>
      <input
        id={`${user.user_id}-${key}`}
        type="number"
        min={0}
        value={limits[key]}
        onChange={(e) => setLimits((l) => ({ ...l, [key]: Number(e.target.value) }))}
      />
    </div>
  )

  return (
    <div className="stack-sm">
      <div className="field-grid">
        {field('daily_request_limit', 'Günlük talep')}
        {field('max_active_requests', 'Açık talep')}
        {field('max_batch_tracks', 'Toplu parça')}
      </div>
      <div className="row" style={{ gap: 'var(--s-2)' }}>
        <button className="primary sm" onClick={save} disabled={busy}>
          {busy ? <span className="spinner" /> : null}
          Kaydet
        </button>
        <button className="ghost sm" onClick={() => setOpen(false)} disabled={busy}>
          Vazgeç
        </button>
      </div>
    </div>
  )
}
