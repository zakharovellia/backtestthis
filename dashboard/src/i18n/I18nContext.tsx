import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'
import { readStoredString, writeStoredString } from '@/utils/localStorage'
import {
  detectLocale,
  locales,
  translate,
  type Locale,
  type TranslationKey,
} from './translations'

const STORAGE_KEY = 'bt.locale'

interface I18nContextValue {
  locale: Locale
  setLocale: (locale: Locale) => void
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string
  locales: Locale[]
}

const I18nContext = createContext<I18nContextValue | null>(null)

function initialLocale(): Locale {
  const stored = readStoredString(STORAGE_KEY) || null
  const browser = typeof navigator === 'undefined' ? 'ru' : navigator.language ?? 'ru'
  return detectLocale(stored, browser)
}

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(initialLocale)

  const setLocale = useCallback((next: Locale) => {
    setLocaleState(next)
    writeStoredString(STORAGE_KEY, next)
  }, [])

  useEffect(() => {
    document.documentElement.lang = locale
  }, [locale])

  const t = useCallback(
    (key: TranslationKey, vars?: Record<string, string | number>) =>
      translate(locale, key, vars),
    [locale],
  )

  const value = useMemo(
    () => ({ locale, setLocale, t, locales }),
    [locale, setLocale, t],
  )

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>
}

export function useI18n(): I18nContextValue {
  const context = useContext(I18nContext)
  if (!context) throw new Error('useI18n must be used within I18nProvider')
  return context
}
