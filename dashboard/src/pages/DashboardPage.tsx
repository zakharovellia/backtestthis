import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { AccountPill } from '@/components/AccountPill'
import { Brand } from '@/components/Brand'
import { CandlesIcon, FlaskIcon, LiveIcon } from '@/components/Icons'
import { ConfirmHost } from '@/components/ConfirmHost'
import { ErrorBoundary } from '@/components/ErrorBoundary'
import { VersionBadge } from '@/components/HeaderStatus'
import { ToastHost } from '@/components/ToastHost'
import { TopbarMenu } from '@/components/TopbarMenu'
import { AboutModal } from '@/components/settings/AboutModal'
import { InstrumentTemplatesModal } from '@/components/templates/InstrumentTemplatesModal'
import { HotkeysModal } from '@/components/settings/HotkeysModal'
import { useAuth } from '@/auth/AuthContext'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { BacktestMode } from '@/modes/backtest/BacktestMode'
import { DayMode } from '@/modes/day/DayMode'
import { LiveMode } from '@/modes/live/LiveMode'
import { SettingsModal } from '@/settings/SettingsModal'
import { useSettings } from '@/settings/SettingsContext'
import type { SettingsSectionId } from '@/settings/settings'
import { roleOf } from '@/types/auth'
import {
  DEFAULT_DASHBOARD_MODE,
  modeFromHotkey,
  modeHash,
  modesForRole,
  parseHashMode,
  type DashboardMode,
} from '@/utils/modes'

const MODE_ICONS = { day: CandlesIcon, backtest: FlaskIcon, live: LiveIcon } as const

export function DashboardPage() {
  const { t, locale } = useI18n()
  const { user } = useAuth()
  const { settings } = useSettings()
  const role = roleOf(user)
  const modes = useMemo(() => modesForRole(role), [role])
  const [activeMode, setActiveMode] = useState<DashboardMode>(() => {
    const parsed = parseHashMode(window.location.hash) ?? DEFAULT_DASHBOARD_MODE
    return modes.includes(parsed) ? parsed : DEFAULT_DASHBOARD_MODE
  })
  const effectiveMode = modes.includes(activeMode) ? activeMode : modes[0]
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [settingsSection, setSettingsSection] = useState<SettingsSectionId>('exchange')
  const [hotkeysOpen, setHotkeysOpen] = useState(false)
  const [aboutOpen, setAboutOpen] = useState(false)
  const [templatesOpen, setTemplatesOpen] = useState(false)
  const [templatesVersion, setTemplatesVersion] = useState(0)
  const [refreshSignal] = useState(0)
  const modeSwitchRef = useRef<HTMLDivElement>(null)
  const [thumb, setThumb] = useState<{ left: number; width: number } | null>(null)

  const openSettings = useCallback((section: SettingsSectionId) => {
    setSettingsSection(section)
    setSettingsOpen(true)
  }, [])

  const measureThumb = useCallback(() => {
    const container = modeSwitchRef.current
    if (!container) return
    const active = container.querySelector<HTMLElement>('.mode-switch-button.is-active')
    if (!active) return
    setThumb({ left: active.offsetLeft, width: active.offsetWidth })
  }, [])

  useLayoutEffect(() => {
    measureThumb()
    const container = modeSwitchRef.current
    if (!container) return
    const observer = new ResizeObserver(measureThumb)
    observer.observe(container)
    return () => observer.disconnect()
  }, [measureThumb])

  useLayoutEffect(() => {
    measureThumb()
  }, [effectiveMode, locale, modes, measureThumb])

  const selectMode = useCallback((next: DashboardMode) => {
    setActiveMode(next)
    setSettingsOpen(false)
    if (window.location.hash !== modeHash(next)) {
      window.history.replaceState(window.history.state, '', modeHash(next))
    }
  }, [])

  useEffect(() => {
    const handleHashChange = () => {
      const next = parseHashMode(window.location.hash)
      if (next && modes.includes(next)) {
        setActiveMode(next)
        return
      }
      if (next && window.location.hash !== modeHash(effectiveMode)) {
        window.history.replaceState(window.history.state, '', modeHash(effectiveMode))
      }
    }
    window.addEventListener('hashchange', handleHashChange)
    return () => window.removeEventListener('hashchange', handleHashChange)
  }, [effectiveMode, modes])

  useEffect(() => {
    if (!modes.includes(activeMode)) {
      selectMode(modes[0])
    }
  }, [modes, activeMode, selectMode])

  useEffect(() => {
    if (window.location.hash !== modeHash(effectiveMode)) {
      window.history.replaceState(window.history.state, '', modeHash(effectiveMode))
    }
  }, [effectiveMode])

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey) return
      if (settingsOpen || hotkeysOpen || aboutOpen || templatesOpen) return
      if (document.querySelector('[role="dialog"][aria-modal="true"], [role="alertdialog"]')) {
        return
      }
      const target = event.target as HTMLElement | null
      if (
        target &&
        (target.isContentEditable ||
          target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT')
      ) {
        return
      }
      if (event.key === ',' || event.key === 'б') {
        event.preventDefault()
        openSettings('exchange')
        return
      }
      if (event.key === '?') {
        event.preventDefault()
        setHotkeysOpen(true)
        return
      }
      const next = modeFromHotkey(event.key)
      if (!next || !modes.includes(next)) return
      event.preventDefault()
      selectMode(next)
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [aboutOpen, hotkeysOpen, modes, openSettings, selectMode, settingsOpen, templatesOpen])

  return (
    <div
      className={`dashboard-page${settings.density === 'compact' ? ' density-compact' : ''}`}
    >
      <div className="auth-ambient" aria-hidden="true" />
      <header className="dashboard-topbar">
        <div className="dashboard-topbar-brand">
          <Brand size={34} />
          <VersionBadge />
        </div>
        <div
          ref={modeSwitchRef}
          className="mode-switch"
          role="tablist"
          aria-label={t('auth.overview')}
        >
          {thumb ? (
            <span
              className="mode-switch-thumb"
              aria-hidden="true"
              style={{ left: thumb.left, width: thumb.width }}
            />
          ) : null}
          {modes.map((item) => {
            const ModeIcon = MODE_ICONS[item]
            return (
            <button
              key={item}
              type="button"
              role="tab"
              aria-selected={effectiveMode === item}
              className={`mode-switch-button${effectiveMode === item ? ' is-active' : ''}`}
              onClick={() => selectMode(item)}
            >
              <ModeIcon size={15} className="mode-switch-ico" />
              {t(`auth.mode.${item}` as TranslationKey)}
            </button>
            )
          })}
        </div>
        <div className="dashboard-topbar-actions">
          <AccountPill onOpen={() => openSettings('account')} />
          <TopbarMenu
            onOpenSettings={openSettings}
            onOpenTemplates={() => setTemplatesOpen(true)}
            onOpenHotkeys={() => setHotkeysOpen(true)}
            onOpenAbout={() => setAboutOpen(true)}
          />
        </div>
      </header>
      <main className="dashboard-main">
        <ErrorBoundary resetKey={`${effectiveMode}:${refreshSignal}`} className="glass">
          {effectiveMode === 'day' ? (
            <DayMode refreshSignal={refreshSignal} />
          ) : effectiveMode === 'backtest' ? (
            <BacktestMode
              refreshSignal={refreshSignal}
              templatesVersion={templatesVersion}
              onOpenTemplates={() => setTemplatesOpen(true)}
            />
          ) : (
            <LiveMode />
          )}
        </ErrorBoundary>
      </main>
      <SettingsModal
        open={settingsOpen}
        section={settingsSection}
        onClose={() => setSettingsOpen(false)}
        onSectionChange={setSettingsSection}
      />
      <InstrumentTemplatesModal
        open={templatesOpen}
        onClose={() => setTemplatesOpen(false)}
        onChanged={() => setTemplatesVersion((value) => value + 1)}
      />
      <HotkeysModal open={hotkeysOpen} onClose={() => setHotkeysOpen(false)} />
      <AboutModal open={aboutOpen} onClose={() => setAboutOpen(false)} />
      <ToastHost />
      <ConfirmHost />
    </div>
  )
}
