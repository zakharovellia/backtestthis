import { useEffect, useState } from 'react'
import { API_HEALTH_INTERVAL_MS, pingHealth } from '@/api/client'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { useSettings } from '@/settings/SettingsContext'
import { formatClock } from '@/utils/time'

type HealthState = 'checking' | 'ok' | 'down'

function ApiStatus({ refreshSignal }: { refreshSignal: number }) {
  const { t } = useI18n()
  const { settings } = useSettings()
  const [state, setState] = useState<HealthState>('checking')
  const [latency, setLatency] = useState<number | null>(null)

  useEffect(() => {
    let cancelled = false
    const check = async () => {
      try {
        const milliseconds = await pingHealth()
        if (cancelled) return
        setLatency(milliseconds)
        setState('ok')
      } catch {
        if (cancelled) return
        setLatency(null)
        setState('down')
      }
    }
    void check()
    const timer = window.setInterval(() => {
      void check()
    }, API_HEALTH_INTERVAL_MS)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [settings.apiUrl, refreshSignal])

  const label =
    state === 'ok' && latency !== null
      ? `${t('status.api')} · ${latency} ${t('status.ms')}`
      : state === 'down'
        ? `${t('status.api')} · ${t('status.apiDown')}`
        : `${t('status.api')} · …`
  const tone = state === 'ok' ? 'is-ok' : state === 'down' ? 'is-down' : 'is-checking'

  return (
    <span className={`api-status ${tone}`} role="status">
      <span className={`dot${state === 'ok' ? ' pulse' : ''}`} />
      <span>{label}</span>
    </span>
  )
}

function ExchangeClock() {
  const { t, locale } = useI18n()
  const { settings } = useSettings()
  const [now, setNow] = useState(() => new Date())

  useEffect(() => {
    const timer = window.setInterval(() => setNow(new Date()), 1000)
    return () => window.clearInterval(timer)
  }, [])

  const timezoneKey = `settings.timezone.${settings.timezone}` as TranslationKey
  const labelKey = `status.tz.${settings.timezone}` as TranslationKey

  return (
    <span className="exchange-clock" title={t(timezoneKey)}>
      <b>{formatClock(now, settings.timezone, locale)}</b>
      <small>{t(labelKey)}</small>
    </span>
  )
}

export function HeaderStatus({ refreshSignal }: { refreshSignal: number }) {
  return (
    <div className="header-status">
      <ApiStatus refreshSignal={refreshSignal} />
      <ExchangeClock />
    </div>
  )
}
