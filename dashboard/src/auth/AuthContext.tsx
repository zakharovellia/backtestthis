import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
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

function consumeAuthQueryParam(): string | null {
  const params = new URLSearchParams(window.location.search)
  const value = params.get('auth')
  if (value !== null) {
    params.delete('auth')
    const query = params.toString()
    const nextUrl = `${window.location.pathname}${query ? `?${query}` : ''}${window.location.hash}`
    window.history.replaceState(window.history.state, '', nextUrl)
  }
  return value
}

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [state, setState] = useState<AuthState>('loading')
  const [user, setUser] = useState<AuthUser | null>(null)
  const [error, setError] = useState<string | null>(null)
  const requestIdRef = useRef(0)

  const refresh = useCallback(async () => {
    const requestId = ++requestIdRef.current
    setState('loading')
    setError(null)
    const authParam = consumeAuthQueryParam()
    const denied = authParam === 'denied'
    const failed = authParam === 'error'

    try {
      const me = await fetchAuthMe()
      if (requestId !== requestIdRef.current) return
      setUser(me)
      setState('authenticated')
    } catch (caught) {
      if (requestId !== requestIdRef.current) return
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
    return () => {
      requestIdRef.current += 1
    }
  }, [refresh])

  const login = useCallback((provider: AuthProviderId) => {
    window.location.assign(authLoginUrl(provider, window.location.pathname + window.location.hash))
  }, [])

  const logout = useCallback(async () => {
    requestIdRef.current += 1
    consumeAuthQueryParam()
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
