import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'
import axios from 'axios'
import {
  authErrorMessage,
  authLoginUrl,
  fetchAuthMe,
  logoutAuth,
} from '@/api/auth'
import type { AuthProviderId, AuthState, AuthUser } from '@/types/auth'
import { AUTH_PROVIDERS } from '@/types/auth'

interface AuthContextValue {
  state: AuthState
  user: AuthUser | null
  error: string | null
  providers: AuthProviderId[]
  login: (provider: AuthProviderId) => void
  logout: () => Promise<void>
  refresh: () => Promise<void>
}

const AuthContext = createContext<AuthContextValue | null>(null)

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [state, setState] = useState<AuthState>('loading')
  const [user, setUser] = useState<AuthUser | null>(null)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(async () => {
    setState('loading')
    setError(null)
    const authQuery = new URLSearchParams(window.location.search)
    const denied = authQuery.get('auth') === 'denied'
    const failed = authQuery.get('auth') === 'error'

    try {
      const me = await fetchAuthMe()
      setUser(me)
      setState('authenticated')
    } catch (caught) {
      setUser(null)
      if (axios.isAxiosError(caught) && caught.response?.status === 403) {
        setState('denied')
        return
      }
      if (axios.isAxiosError(caught) && caught.response?.status === 401) {
        setState(denied ? 'denied' : failed ? 'error' : 'unauthenticated')
        return
      }
      setError(authErrorMessage(caught))
      setState('error')
    }
  }, [])

  useEffect(() => {
    void refresh()
  }, [refresh])

  const login = useCallback((provider: AuthProviderId) => {
    window.location.assign(authLoginUrl(provider, window.location.pathname + window.location.hash))
  }, [])

  const logout = useCallback(async () => {
    try {
      await logoutAuth()
    } catch {
      /* the local state is cleared even if the API is unavailable */
    }
    setUser(null)
    setState('unauthenticated')
    setError(null)
  }, [])

  const value = useMemo<AuthContextValue>(
    () => ({
      state,
      user,
      error,
      providers: AUTH_PROVIDERS,
      login,
      logout,
      refresh,
    }),
    [state, user, error, login, logout, refresh],
  )

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext)
  if (!context) throw new Error('useAuth must be used within AuthProvider')
  return context
}
