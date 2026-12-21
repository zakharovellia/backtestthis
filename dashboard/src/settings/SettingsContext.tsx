import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import {
  getSettingsSnapshot,
  resetSettingsSnapshot,
  setSettingsSnapshot,
  type DashboardSettings,
} from './settings'

interface SettingsContextValue {
  settings: DashboardSettings
  update: <K extends keyof DashboardSettings>(key: K, value: DashboardSettings[K]) => void
  reset: () => void
}

const SettingsContext = createContext<SettingsContextValue | null>(null)

export function SettingsProvider({ children }: { children: ReactNode }) {
  const [settings, setSettings] = useState<DashboardSettings>(() => getSettingsSnapshot())

  const update = useCallback(
    <K extends keyof DashboardSettings>(key: K, value: DashboardSettings[K]) => {
      const next = { ...getSettingsSnapshot(), [key]: value }
      setSettingsSnapshot(next)
      setSettings(getSettingsSnapshot())
    },
    [],
  )

  const reset = useCallback(() => {
    setSettings(resetSettingsSnapshot())
  }, [])

  const value = useMemo(
    () => ({ settings, update, reset }),
    [settings, update, reset],
  )

  return <SettingsContext.Provider value={value}>{children}</SettingsContext.Provider>
}

export function useSettings(): SettingsContextValue {
  const context = useContext(SettingsContext)
  if (!context) throw new Error('useSettings must be used within SettingsProvider')
  return context
}
