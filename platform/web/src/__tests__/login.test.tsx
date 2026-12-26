import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Login } from '../pages/Login'

const mockLogin = vi.fn()
const mockProviders = vi.fn()

vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({
    user: null,
    loading: false,
    login: mockLogin,
    logout: vi.fn(),
    refresh: vi.fn(),
    can: () => false,
  }),
}))

vi.mock('../api/status', () => ({
  useGuestOpen: () => false,
}))

vi.mock('../api/endpoints', () => ({
  authApi: {
    providers: () => mockProviders(),
  },
}))

afterEach(() => {
  mockLogin.mockReset()
  mockProviders.mockReset()
})

describe('Login', () => {
  it('shows primary id.kadirca.com OIDC button and collapsible local fallback when enabled', async () => {
    mockProviders.mockResolvedValue({ oidcEnabled: true, oidcLabel: 'id.kadirca.com' })
    render(
      <MemoryRouter initialEntries={['/login?next=%2Frequests']}>
        <Login />
      </MemoryRouter>,
    )

    const oidcLink = await screen.findByRole('link', { name: /id\.kadirca\.com ile giriş yap/i })
    expect(oidcLink).toHaveAttribute('href', '/api/platform/v1/auth/oidc/start?next=%2Frequests')
    expect(screen.queryByLabelText('Kullanıcı adı')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /Yerel hesap ile giriş/i }))
    expect(screen.getByLabelText('Kullanıcı adı')).toBeInTheDocument()
    expect(screen.getByLabelText('Parola')).toBeInTheDocument()
  })

  it('displays a clean Turkish error banner when redirected with ?error=access_denied', async () => {
    mockProviders.mockResolvedValue({ oidcEnabled: true, oidcLabel: 'id.kadirca.com' })
    render(
      <MemoryRouter initialEntries={['/login?error=access_denied']}>
        <Login />
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent('Bu uygulamaya erişim izniniz bulunmuyor.')
    })
  })

  it('renders local login form directly when OIDC is disabled', async () => {
    mockProviders.mockResolvedValue({ oidcEnabled: false, oidcLabel: '' })
    render(
      <MemoryRouter initialEntries={['/login']}>
        <Login />
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(screen.getByLabelText('Kullanıcı adı')).toBeInTheDocument()
    })
    expect(screen.queryByRole('link', { name: /ile giriş yap/i })).toBeNull()
  })
})
