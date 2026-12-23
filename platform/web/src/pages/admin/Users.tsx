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
                <td className="small muted">
                  günlük {u.limits?.daily_request_limit} · aktif {u.limits?.max_active_requests} · batch {u.limits?.max_batch_tracks}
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
