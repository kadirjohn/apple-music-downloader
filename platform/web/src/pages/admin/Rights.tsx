import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminTrack, type RightsPolicy } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { confirm } from '../../components/confirm'
import { notify } from '../../components/notify'
import { Toggle } from '../../components/Toggle'
import { Empty, ErrorBanner, Skeleton, stateLabel } from '../../components/ui'

export function Rights() {
  const [policies, setPolicies] = useState<RightsPolicy[] | null>(null)
  const [error, setError] = useState('')
  const [creating, setCreating] = useState(false)
  const [tracks, setTracks] = useState<AdminTrack[]>([])

  const load = () => adminApi.rights().then((r) => setPolicies(r.policies)).catch((e) => setError(e instanceof ApiError ? e.message : 'Haklar yüklenemedi.'))

  useEffect(() => {
    load()
    adminApi
      .tracks()
      .then((r) => setTracks(r.tracks))
      .catch(() => setTracks([]))
  }, [])

  async function revoke(id: string, scope: string) {
    const yes = await confirm({
      title: 'Bu izin iptal edilsin mi?',
      description: `“${scope}” kapsamındaki parçalar yeni taleplere kapanır, gönderilmemiş teslimatlar durur. Buradan geri açılamaz; yeni bir izin kaydı gerekir.`,
      action: 'İzni iptal et',
    })
    if (!yes) return
    try {
      await adminApi.revokePolicy(id)
      notify('İzin iptal edildi')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İptal edilemedi.')
    }
  }

  /**
   * Toggle a policy's guest visibility in place.
   *
   * Without this the only way to publish a seeded track was to recreate its policy, which
   * would reset the authorization references behind it. Patching the one flag keeps the
   * existing rights record — and its evidence — intact.
   */
  async function setGuest(id: string, allow: boolean) {
    setError('')
    try {
      await adminApi.patchPolicy(id, { allow_guest_download: allow, status: 'approved' })
      // The server bumps the policy version; re-read rather than guessing the new one.
      await load()
      notify(allow ? 'Parça misafirlere açıldı' : 'Parça artık yalnızca üyelere açık')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Güncellenemedi.')
      await load()
    }
  }

  if (error && !policies) return <ErrorBanner message={error} />
  if (!policies) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Haklar</h1>
        <span className="spacer" />
        <Button variant="primary" onClick={() => setCreating(true)}>
          Yeni izin kaydı
        </Button>
      </div>
      {error && <ErrorBanner message={error} />}
      {creating && (
        <NewPolicyForm
          tracks={tracks}
          onClose={() => setCreating(false)}
          onCreated={(scope) => {
            setCreating(false)
            notify(`“${scope}” için izin kaydı oluşturuldu`)
            load()
          }}
          onError={setError}
        />
      )}
      {policies.length === 0 && <Empty title="İzin kaydı yok" hint="Yukarıdan bir izin kaydı oluşturun." />}
      <div className="card">
        <div className="table-wrap"><table className="responsive">
          <thead>
            <tr>
              <th>Kapsam</th>
              <th>Sürüm</th>
              <th>Durum</th>
              <th>İzinler</th>
              <th>Misafir</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {policies.map((p) => (
              <tr key={p.id}>
                <td className="mono small">{p.scope_key}</td>
                <td data-label="Sürüm" className="mono">v{p.version}</td>
                <td data-label="Durum">
                  <span className={`badge ${p.status === 'approved' ? 'ok' : p.status === 'revoked' ? 'err' : 'warn'}`}>
                    {stateLabel(p.status)}
                  </span>
                </td>
                <td data-label="İzinler" className="small muted">
                  {[
                    p.allowed_web ? 'web' : null,
                    p.allowed_telegram ? 'telegram' : null,
                    p.allow_local_library_retention ? 'kütüphane' : null,
                    p.allow_remote_retention ? 'uzak depo' : null,
                  ]
                    .filter(Boolean)
                    .join(' · ') || '—'}
                </td>
                <td data-label="Misafir">
                  {/* Only meaningful with the web right: a policy without it can never
                      serve a visitor, so the control is disabled rather than misleading. */}
                  <Toggle
                    bare
                    label={`${p.scope_key} misafirlere açık`}
                    checked={Boolean(p.allow_guest_download)}
                    disabled={!p.allowed_web || p.status !== 'approved'}
                    onChange={(on) => void setGuest(p.id, on)}
                  />
                </td>
                <td data-label="">
                  {p.status === 'approved' && (
                    <Button variant="danger" size="sm" onClick={() => void revoke(p.id, p.scope_key)}>
                      İptal et
                    </Button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
    </div>
  )
}

// An operator could revoke rights but never grant them: the create endpoint existed with
// no screen behind it, so a rights record could only appear through seeding. Without one
// a track is silently unrequestable.
function NewPolicyForm({
  tracks,
  onClose,
  onCreated,
  onError,
}: {
  tracks: AdminTrack[]
  onClose: () => void
  onCreated: (scope: string) => void
  onError: (msg: string) => void
}) {
  const [form, setForm] = useState({
    scope_key: '',
    source_authorization_ref: '',
    distribution_authorization_ref: '',
    track_id: '',
  })
  const [perms, setPerms] = useState({
    allowed_web: true,
    allowed_telegram: false,
    allow_local_library_retention: false,
    allow_remote_retention: false,
    // Off by default: publishing a track to anonymous visitors is a deliberate decision,
    // never a side effect of granting members access.
    allow_guest_download: false,
  })
  const [busy, setBusy] = useState(false)

  const ready = form.scope_key.trim() !== '' && form.distribution_authorization_ref.trim() !== ''

  function set(key: keyof typeof form) {
    return (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
      setForm((f) => ({ ...f, [key]: e.target.value }))
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!ready) return
    setBusy(true)
    onError('')
    try {
      await adminApi.createPolicy({
        scope_key: form.scope_key.trim(),
        source_authorization_ref: form.source_authorization_ref.trim(),
        distribution_authorization_ref: form.distribution_authorization_ref.trim(),
        ...perms,
        ...(form.track_id ? { track_id: form.track_id } : {}),
      })
      onCreated(form.scope_key.trim())
    } catch (err) {
      onError(err instanceof ApiError ? err.message : 'İzin kaydı oluşturulamadı.')
    } finally {
      setBusy(false)
    }
  }

  const toggle = (key: keyof typeof perms, label: string, hint: string) => (
    <label className="check-row" htmlFor={`rp-${key}`}>
      <input
        id={`rp-${key}`}
        type="checkbox"
        checked={perms[key]}
        onChange={(e) => setPerms((p) => ({ ...p, [key]: e.target.checked }))}
      />
      <span>
        <strong>{label}</strong>
        <span className="small faint" style={{ display: 'block' }}>
          {hint}
        </span>
      </span>
    </label>
  )

  return (
    <form className="card stack" onSubmit={submit}>
      <div className="row-between">
        <h2 style={{ margin: 0 }}>Yeni izin kaydı</h2>
        <Button variant="ghost" size="sm" onClick={onClose}>
          Kapat
        </Button>
      </div>
      <div className="field-grid">
        <div>
          <label htmlFor="rp-scope">Kapsam anahtarı</label>
          <input id="rp-scope" value={form.scope_key} onChange={set('scope_key')} placeholder="label:ornek-kayit" required />
        </div>
        <div>
          <label htmlFor="rp-track">Parça (isteğe bağlı)</label>
          <select id="rp-track" value={form.track_id} onChange={set('track_id')}>
            <option value="">Tüm katalog</option>
            {tracks.map((t) => (
              <option key={t.track_id} value={t.track_id}>
                {t.title} · {t.artist}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor="rp-src">Kaynak yetki referansı</label>
          <input id="rp-src" value={form.source_authorization_ref} onChange={set('source_authorization_ref')} />
        </div>
        <div>
          <label htmlFor="rp-dist">Dağıtım yetki referansı</label>
          <input
            id="rp-dist"
            value={form.distribution_authorization_ref}
            onChange={set('distribution_authorization_ref')}
            placeholder="Sözleşme veya lisans numarası"
            required
          />
        </div>
      </div>

      <div className="stack-sm">
        {toggle('allowed_web', 'Web indirmesi', 'Kullanıcı dosyayı tarayıcıdan indirebilir.')}
        {toggle('allowed_telegram', 'Telegram teslimi', 'Dosya kullanıcının bağlı sohbetine gönderilebilir.')}
        {toggle('allow_local_library_retention', 'Yerel kütüphane', 'Dosya sunucudaki kalıcı kütüphanede tutulabilir.')}
        {toggle('allow_remote_retention', 'Uzak depo', 'Dosya yetkili nesne deposunda tutulabilir.')}
        {/* Public availability rides on the web right: a visitor can only download over
            HTTP, so offering this without `allowed_web` would describe a state that can
            never be served. */}
        {perms.allowed_web &&
          toggle(
            'allow_guest_download',
            'Misafirler indirebilir',
            'Bu parça, giriş yapmamış ziyaretçilere de açık olur.',
          )}
      </div>

      <div className="row">
        <Button variant="primary" type="submit" busy={busy} disabled={!ready || busy}>
          İzin kaydını oluştur
        </Button>
        <span className="small faint">Dağıtım yetkisi olmadan kayıt oluşturulamaz.</span>
      </div>
    </form>
  )
}
