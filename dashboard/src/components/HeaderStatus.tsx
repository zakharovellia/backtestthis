import { useEffect, useState } from 'react'
import { API_HEALTH_INTERVAL_MS, fetchHealth } from '@/api/client'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { useSettings } from '@/settings/SettingsContext'
import { formatClock } from '@/utils/time'

type HealthState = 'checking' | 'ok' | 'down'

function shortVersion(value: string | null): string {
  if (!value) return '—'
  return value.startsWith('release-') ? value.slice('release-'.length) : value
}

function ApiStatus({ refreshSignal }: { refreshSignal: number }) {
  const { t } = useI18n()
  const { settings } = useSettings()
  const [state, setState] = useState<HealthState>('checking')
  const [latency, setLatency] = useState<number | null>(null)
  const [apiVersion, setApiVersion] = useState<string | null>(null)
  const [runtimeVersion, setRuntimeVersion] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    const check = async () => {
      try {
        const snapshot = await fetchHealth()
        if (cancelled) return
        setLatency(snapshot.latencyMs)
        setApiVersion(snapshot.version)
        setRuntimeVersion(snapshot.runtimeVersion)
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

  const uiVersion = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'unknown'
  const updateAvailable =
    Boolean(apiVersion) &&
    apiVersion !== uiVersion &&
    apiVersion!.startsWith('release-') &&
    uiVersion.startsWith('release-')

  const label =
    state === 'ok' && latency !== null
      ? `${t('status.api')} · ${latency} ${t('status.ms')}`
      : state === 'down'
        ? `${t('status.api')} · ${t('status.apiDown')}`
        : `${t('status.api')} · …`
  const tone = state === 'ok' ? 'is-ok' : state === 'down' ? 'is-down' : 'is-checking'
  const versionTitle = [
    `UI: ${uiVersion}`,
    apiVersion ? `API: ${apiVersion}` : null,
    runtimeVersion ? `Runtime: ${runtimeVersion}` : null,
  ]
    .filter(Boolean)
    .join(' · ')

  return (
    <>
      <span className={`api-status ${tone}`} role="status" title={versionTitle}>
        <span className={`dot${state === 'ok' ? ' pulse' : ''}`} />
        <span>{label}</span>
        {apiVersion ? <small style={{ opacity: 0.65 }}>· {shortVersion(apiVersion)}</small> : null}
      </span>
      {updateAvailable ? (
        <button
          type="button"
          className="btn sm tinted"
          title={versionTitle}
          onClick={() => window.location.reload()}
        >
          Обновить UI
        </button>
      ) : null}
    </>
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

export function VersionBadge() {
  const uiVersion = typeof __APP_VERSION__ === 'string' ? __APP_VERSION__ : 'unknown'
  const [apiVersion, setApiVersion] = useState<string | null>(null)
  const [runtimeVersion, setRuntimeVersion] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    const check = async () => {
      try {
        const snapshot = await fetchHealth()
        if (cancelled) return
        setApiVersion(snapshot.version)
        setRuntimeVersion(snapshot.runtimeVersion)
      } catch {
        // Silent: HeaderStatus already reports API availability.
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
  }, [])

  const shown = shortVersion(apiVersion ?? uiVersion)
  const stale =
    Boolean(apiVersion) &&
    apiVersion !== uiVersion &&
    apiVersion!.startsWith('release-') &&
    uiVersion.startsWith('release-')
  const title = [
    `UI: ${uiVersion}`,
    apiVersion ? `API: ${apiVersion}` : null,
    runtimeVersion ? `Runtime: ${runtimeVersion}` : null,
    stale ? 'Доступно обновление UI — нажмите, чтобы перезагрузить' : null,
  ]
    .filter(Boolean)
    .join(' · ')

  if (stale) {
    return (
      <button
        type="button"
        className="app-version-tag is-stale"
        title={title}
        onClick={() => window.location.reload()}
      >
        <span className="dot" aria-hidden="true" />
        <span>{shown}</span>
      </button>
    )
  }

  return (
    <span className="app-version-tag" title={title}>
      {shown}
    </span>
  )
}
