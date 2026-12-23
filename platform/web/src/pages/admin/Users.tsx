import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminUser } from '../../api/endpoints'
import { ErrorBanner, roleLabel, Skeleton, stateLabel } from '../../components/ui'

export function Users() {
  const [users, setUsers] = useState<AdminUser[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [invite, setInvite] = useState<{ token: string; role: string } | null>(null)

  const load = () => adminApi.users().then((r) => setUsers(r.users)).catch((e) => setError(e instanceof ApiError ? e.message : 'Kullanıcılar yüklenemedi.'))

  useEffect(() => {
    load()
  }, [])

  async function createInvite() {
    try {
      const res = await adminApi.invite('user')
      setInvite({ token: res.token, role: 'user' })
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
      <div className="row">
        <h1>Kullanıcılar</h1>
        <span className="spacer" />
        <button className="primary" onClick={createInvite}>
          Davet oluştur
        </button>
      </div>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {invite && (
        <div className="card mono small">
          /invite?token={invite.token}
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
                  <select value={roleLabel(u.role)} onChange={(e) => patch(u.user_id, { role: e.target.value })} aria-label="Rol">
                    {['user', 'moderator', 'operator', 'admin', 'owner'].map((r) => (
                      <option key={r} value={r}>
                        {r}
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
