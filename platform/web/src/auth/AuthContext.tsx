import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { ApiError, setCsrfToken, type UserDTO } from '../api/client'
import { authApi } from '../api/endpoints'

interface AuthState {
  loading: boolean
  user: UserDTO | null
  login: (u: string, p: string) => Promise<void>
  logout: () => Promise<void>
  refresh: () => Promise<void>
  can: (permission: string) => boolean
}

const Ctx = createContext<AuthState | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [loading, setLoading] = useState(true)
  const [user, setUser] = useState<UserDTO | null>(null)

  const refresh = useCallback(async () => {
    try {
      const me = await authApi.me()
      if (me.authenticated && me.user) {
        setUser(me.user)
        if (me.csrf_token) setCsrfToken(me.csrf_token)
      } else {
        setUser(null)
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) setUser(null)
      else throw err
    }
  }, [])

  useEffect(() => {
    refresh().finally(() => setLoading(false))
  }, [refresh])

  const login = useCallback(async (username: string, password: string) => {
    const res = await authApi.login(username, password)
    setCsrfToken(res.csrf_token)
    await refresh()
  }, [refresh])

  const logout = useCallback(async () => {
    await authApi.logout()
    setUser(null)
  }, [])

  const can = useCallback((permission: string) => !!user?.permissions.includes(permission), [user])

  const value = useMemo(() => ({ loading, user, login, logout, refresh, can }), [loading, user, login, logout, refresh, can])
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

// eslint-disable-next-line react-refresh/only-export-components
export function useAuth() {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('useAuth must be used within AuthProvider')
  return ctx
}
