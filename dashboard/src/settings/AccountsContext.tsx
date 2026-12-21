import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { apiErrorMessage } from '@/api/client'
import { fetchProviderAccounts } from '@/api/providers'
import { useAuth } from '@/auth/AuthContext'
import type { ProviderAccount } from '@/settings/providerForms'
import { canUseLive } from '@/types/auth'

interface AccountsContextValue {
  accounts: readonly ProviderAccount[]
  loading: boolean
  error: string | null
  reload: () => Promise<void>
  replaceAccount: (account: ProviderAccount) => void
}

const AccountsContext = createContext<AccountsContextValue | null>(null)

export function AccountsProvider({ children }: { children: ReactNode }) {
  const { state, user } = useAuth()
  const liveAllowed = state === 'authenticated' && canUseLive(user)
  const [accounts, setAccounts] = useState<readonly ProviderAccount[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const requestIdRef = useRef(0)

  const reload = useCallback(async () => {
    const requestId = ++requestIdRef.current
    if (!liveAllowed) {
      setAccounts([])
      setError(null)
      setLoading(false)
      return
    }
    setLoading(true)
    setError(null)
    try {
      const next = await fetchProviderAccounts()
      if (requestIdRef.current !== requestId) return
      setAccounts(next)
    } catch (caught) {
      if (requestIdRef.current !== requestId) return
      setAccounts([])
      setError(apiErrorMessage(caught))
    } finally {
      if (requestIdRef.current === requestId) {
        setLoading(false)
      }
    }
  }, [liveAllowed])

  useEffect(() => {
    if (!liveAllowed) {
      requestIdRef.current += 1
      setAccounts([])
      setError(null)
      setLoading(false)
      return
    }
    void reload()
    return () => {
      requestIdRef.current += 1
    }
  }, [liveAllowed, user?.id, user?.login, reload])

  const replaceAccount = useCallback((account: ProviderAccount) => {
    setAccounts((current) =>
      current.some((item) => item.id === account.id)
        ? current.map((item) => (item.id === account.id ? account : item))
        : current,
    )
  }, [])

  const value = useMemo<AccountsContextValue>(
    () => ({ accounts, loading, error, reload, replaceAccount }),
    [accounts, loading, error, reload, replaceAccount],
  )

  return <AccountsContext.Provider value={value}>{children}</AccountsContext.Provider>
}

export function useAccounts(): AccountsContextValue {
  const context = useContext(AccountsContext)
  if (!context) throw new Error('useAccounts must be used within AccountsProvider')
  return context
}
