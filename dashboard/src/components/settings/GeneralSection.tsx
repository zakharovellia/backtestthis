import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import { localeNames, type Locale, type TranslationKey } from '@/i18n/translations'
import { useSettings } from '@/settings/SettingsContext'
import {
  getSettingsSnapshot,
  isValidApiUrl,
  normalizeApiUrl,
  type CandlePalette,
  type ChartStyle,
  type Density,
  type LiveRefresh,
  type TimezoneMode,
} from '@/settings/settings'
import { fetchSymbols, type SymbolInfo } from '@/api/symbols'
import {
  filterVisibleSymbols,
  symbolOptionLabel,
  uniqueSymbolOptions,
} from '@/api/symbolCatalog'
import { confirmDialog } from '@/components/ConfirmHost'
import '@/styles/settings-misc.css'

// SettingsModal imports this module on boot, so the saved motion preference
// applies before the General section is opened for the first time.
if (typeof document !== 'undefined') {
  document.documentElement.classList.toggle('no-motion', !getSettingsSnapshot().motion)
}

function Seg<T extends string | number>({
  value,
  options,
  onChange,
  ariaLabel,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
  ariaLabel: string
}) {
  return (
    <div className="seg" role="group" aria-label={ariaLabel}>
      {options.map((option) => (
        <button
          type="button"
          key={String(option.value)}
          className={option.value === value ? 'on' : undefined}
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  )
}

function SettingRow({
  label,
  hint,
  children,
}: {
  label: string
  hint?: string
  children: ReactNode
}) {
  return (
    <div className="row">
      <div className="t">
        <b>{label}</b>
        {hint ? <small>{hint}</small> : null}
      </div>
      <div className="ctl">{children}</div>
    </div>
  )
}

function ToggleRow({
  label,
  hint,
  checked,
  onChange,
}: {
  label: string
  hint?: string
  checked: boolean
  onChange: (value: boolean) => void
}) {
  return (
    <div className="row">
      <div className="t">
        <b>{label}</b>
        {hint ? <small>{hint}</small> : null}
      </div>
      <div className="ctl">
        <label className="switch">
          <input
            type="checkbox"
            checked={checked}
            aria-label={label}
            onChange={(event) => onChange(event.target.checked)}
          />
          <span />
        </label>
      </div>
    </div>
  )
}

export function GeneralSection() {
  const { t, locale, setLocale, locales } = useI18n()
  const tr = (key: string, vars?: Record<string, string | number>) =>
    t(key as TranslationKey, vars)
  const { settings, update } = useSettings()
  const motion = settings.motion

  const [symbols, setSymbols] = useState<SymbolInfo[]>([])
  const [symbolsState, setSymbolsState] = useState<'loading' | 'ready' | 'error'>('loading')
  const [apiDraft, setApiDraft] = useState(settings.apiUrl)

  useEffect(() => {
    document.documentElement.classList.toggle('no-motion', !motion)
  }, [motion])

  useEffect(() => {
    setApiDraft(settings.apiUrl)
  }, [settings.apiUrl])

  useEffect(() => {
    let cancelled = false
    setSymbolsState('loading')
    fetchSymbols({ includeInactive: true })
      .then((list) => {
        if (cancelled) return
        setSymbols(list)
        setSymbolsState('ready')
      })
      .catch(() => {
        if (cancelled) return
        setSymbolsState('error')
      })
    return () => {
      cancelled = true
    }
  }, [settings.apiUrl])

  const apiInvalid = !isValidApiUrl(apiDraft)
  const commitApiUrl = () => {
    if (apiInvalid) return
    update('apiUrl', normalizeApiUrl(apiDraft))
  }

  const updateMotion = (value: boolean) => {
    update('motion', value)
  }

  const resetLocalData = async () => {
    const ok = await confirmDialog({
      title: tr('set.gen.reset.title'),
      message: tr('set.gen.reset.msg'),
      ok: tr('set.gen.reset.ok'),
      cancel: tr('set.gen.reset.cancel'),
      danger: true,
      icon: 'trash',
    })
    if (!ok) return
    try {
      const keys: string[] = []
      for (let index = 0; index < localStorage.length; index += 1) {
        const key = localStorage.key(index)
        if (
          key &&
          (key.startsWith('bt.') || key.startsWith('th.') || key.startsWith('thg.'))
        )
          keys.push(key)
      }
      keys.forEach((key) => localStorage.removeItem(key))
    } catch {
      /* localStorage can be unavailable in private mode */
    }
    window.location.reload()
  }

  const chartStyleOptions: { value: ChartStyle; label: string }[] = [
    { value: 'candles', label: t('settings.chartStyle.candles') },
    { value: 'bars', label: t('settings.chartStyle.bars') },
    { value: 'line', label: t('settings.chartStyle.line') },
  ]
  const paletteOptions: { value: CandlePalette; label: string }[] = [
    { value: 'green-red', label: t('settings.palette.green-red') },
    { value: 'teal-orange', label: t('settings.palette.teal-orange') },
    { value: 'mono', label: t('settings.palette.mono') },
  ]
  const timezoneOptions: { value: TimezoneMode; label: string }[] = [
    { value: 'msk', label: tr('set.gen.tz.exchange') },
    { value: 'utc', label: tr('set.gen.tz.utc') },
    { value: 'local', label: tr('set.gen.tz.local') },
  ]
  const refreshOptions: { value: LiveRefresh; label: string }[] = [
    { value: 0.5, label: t('settings.liveRefresh.0.5') },
    { value: 1, label: t('settings.liveRefresh.1') },
    { value: 3, label: t('settings.liveRefresh.3') },
  ]
  const densityOptions: { value: Density; label: string }[] = [
    { value: 'normal', label: t('settings.density.normal') },
    { value: 'compact', label: t('settings.density.compact') },
  ]
  const languageOptions: { value: Locale; label: string }[] = locales.map((code) => ({
    value: code,
    label: localeNames[code],
  }))

  const symbolHint =
    symbolsState === 'loading'
      ? t('settings.symbolsLoading')
      : symbolsState === 'error'
        ? t('settings.symbolsError')
        : undefined
  const knownSymbol = useMemo(
    () => symbols.some((symbol) => symbol.symbol === settings.defaultSymbol),
    [symbols, settings.defaultSymbol],
  )
  const symbolOptions = useMemo(
    () =>
      filterVisibleSymbols(
        uniqueSymbolOptions(symbols),
        settings.showInactiveSymbols,
        settings.defaultSymbol,
      ),
    [symbols, settings.showInactiveSymbols, settings.defaultSymbol],
  )

  return (
    <div className="general-section">
      <div className="g-title">{tr('set.gen.display')}</div>
      <div className="group">
        <SettingRow label={tr('set.gen.tz')} hint={tr('set.gen.tzHint')}>
          <select
            className="select general-tz"
            value={settings.timezone}
            aria-label={tr('set.gen.tz')}
            onChange={(event) => update('timezone', event.target.value as TimezoneMode)}
          >
            {timezoneOptions.map((option) => (
              <option key={option.value} value={option.value}>
                {option.label}
              </option>
            ))}
          </select>
        </SettingRow>
        <ToggleRow
          label={tr('set.gen.motion')}
          hint={tr('set.gen.motionHint')}
          checked={motion}
          onChange={updateMotion}
        />
      </div>

      <div className="g-title">{tr('set.gen.trading')}</div>
      <div className="group">
        <ToggleRow
          label={tr('set.gen.confirm')}
          hint={tr('set.gen.confirmHint')}
          checked={settings.confirmClose}
          onChange={(value) => update('confirmClose', value)}
        />
        <ToggleRow
          label={tr('set.gen.sound')}
          hint={tr('set.gen.soundHint')}
          checked={settings.sounds}
          onChange={(value) => update('sounds', value)}
        />
        <SettingRow label={t('settings.liveRefresh')}>
          <Seg<LiveRefresh>
            value={settings.liveRefresh}
            options={refreshOptions}
            onChange={(value) => update('liveRefresh', value)}
            ariaLabel={t('settings.liveRefresh')}
          />
        </SettingRow>
      </div>

      <div className="g-title">{tr('set.gen.data')}</div>
      <div className="group">
        <div className="row">
          <div className="t">
            <b>{tr('set.gen.data')}</b>
            <small>{tr('set.gen.resetHint')}</small>
          </div>
          <div className="ctl">
            <button type="button" className="btn is-danger" onClick={() => void resetLocalData()}>
              {tr('set.gen.reset')}
            </button>
          </div>
        </div>
      </div>

      <div className="g-title">{t('settings.section.charts')}</div>
      <div className="group">
        <SettingRow label={t('settings.chartStyle')}>
          <Seg<ChartStyle>
            value={settings.chartStyle}
            options={chartStyleOptions}
            onChange={(value) => update('chartStyle', value)}
            ariaLabel={t('settings.chartStyle')}
          />
        </SettingRow>
        <SettingRow label={t('settings.palette')}>
          <Seg<CandlePalette>
            value={settings.candlePalette}
            options={paletteOptions}
            onChange={(value) => update('candlePalette', value)}
            ariaLabel={t('settings.palette')}
          />
        </SettingRow>
        <ToggleRow
          label={t('settings.volume')}
          checked={settings.volume}
          onChange={(value) => update('volume', value)}
        />
        <ToggleRow
          label={t('settings.grid')}
          checked={settings.grid}
          onChange={(value) => update('grid', value)}
        />
        <ToggleRow
          label={t('settings.crosshair')}
          checked={settings.crosshair}
          onChange={(value) => update('crosshair', value)}
        />
      </div>

      <div className="g-title">{t('settings.section.data')}</div>
      <div className="group">
        <SettingRow label={t('settings.timezone')}>
          <Seg<TimezoneMode>
            value={settings.timezone}
            options={[
              { value: 'msk', label: t('settings.timezone.msk') },
              { value: 'utc', label: t('settings.timezone.utc') },
              { value: 'local', label: t('settings.timezone.local') },
            ]}
            onChange={(value) => update('timezone', value)}
            ariaLabel={t('settings.timezone')}
          />
        </SettingRow>
        <ToggleRow
          label={tr('settings.showInactive')}
          hint={tr('settings.showInactiveHint')}
          checked={settings.showInactiveSymbols}
          onChange={(value) => update('showInactiveSymbols', value)}
        />
        <SettingRow label={t('settings.defaultSymbol')} hint={symbolHint}>
          <select
            className="select general-symbol"
            value={settings.defaultSymbol}
            aria-label={t('settings.defaultSymbol')}
            onChange={(event) => update('defaultSymbol', event.target.value)}
          >
            <option value="">{t('settings.defaultSymbol.auto')}</option>
            {!knownSymbol && settings.defaultSymbol ? (
              <option value={settings.defaultSymbol}>{settings.defaultSymbol}</option>
            ) : null}
            {symbolOptions.map((symbol) => (
              <option key={symbol.symbol} value={symbol.symbol}>
                {symbolOptionLabel(symbol.symbol, symbol.is_active, tr('symbol.inactive'))}
              </option>
            ))}
          </select>
        </SettingRow>
        <SettingRow
          label={t('settings.apiUrl')}
          hint={apiInvalid ? t('settings.apiUrl.invalid') : t('settings.apiUrl.hint')}
        >
          <input
            className={`input general-api${apiInvalid ? ' is-invalid' : ''}`}
            type="url"
            value={apiDraft}
            placeholder="https://…"
            spellCheck={false}
            aria-invalid={apiInvalid}
            aria-label={t('settings.apiUrl')}
            onChange={(event) => setApiDraft(event.target.value)}
            onBlur={commitApiUrl}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                commitApiUrl()
                event.currentTarget.blur()
              }
            }}
          />
        </SettingRow>
      </div>

      <div className="g-title">{t('settings.section.density')}</div>
      <div className="group">
        <div className="row">
          <div className="t">
            <b>{t('settings.section.density')}</b>
          </div>
          <div className="ctl">
            <Seg<Density>
              value={settings.density}
              options={densityOptions}
              onChange={(value) => update('density', value)}
              ariaLabel={t('settings.section.density')}
            />
          </div>
        </div>
      </div>

      <div className="g-title">{t('settings.section.language')}</div>
      <div className="group">
        <div className="row">
          <div className="t">
            <b>{t('settings.section.language')}</b>
            <small>{localeNames[locale]}</small>
          </div>
          <div className="ctl">
            <Seg<Locale>
              value={locale}
              options={languageOptions}
              onChange={setLocale}
              ariaLabel={t('settings.section.language')}
            />
          </div>
        </div>
      </div>
    </div>
  )
}