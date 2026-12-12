import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import { apiErrorMessage } from '@/api/client'
import { fetchProviderAccounts } from '@/api/providers'
import { useAuth } from '@/auth/AuthContext'
import type { ProviderAccount } from '@/settings/providerForms'

interface AccountsContextValue {
  accounts: readonly ProviderAccount[]
  loading: boolean
  error: string | null
  reload: () => Promise<void>
  replaceAccount: (account: ProviderAccount) => void
}

const AccountsContext = createContext<AccountsContextValue | null>(null)

export function AccountsProvider({ children }: { children: ReactNode }) {
  const { state } = useAuth()
  const [accounts, setAccounts] = useState<readonly ProviderAccount[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const reload = useCallback(async () => {
    setLoading(true)
    setError(null)
    try {
      setAccounts(await fetchProviderAccounts())
    } catch (caught) {
      setAccounts([])
      setError(apiErrorMessage(caught))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (state !== 'authenticated') {
      setAccounts([])
      setError(null)
      setLoading(false)
      return
    }
    void reload()
  }, [state, reload])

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
