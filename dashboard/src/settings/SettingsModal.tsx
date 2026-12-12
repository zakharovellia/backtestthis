import {
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import { AccountSection } from '@/components/settings/AccountSection'
import { ConnectionsSection } from '@/components/settings/ConnectionsSection'
import { QuoteProvidersSection } from '@/components/settings/QuoteProvidersSection'
import { GeneralSection } from '@/components/settings/GeneralSection'
import { ScheduleSection } from '@/components/settings/ScheduleSection'
import { UsersSection } from '@/components/settings/UsersSection'
import { DlqSection } from '@/components/settings/DlqSection'
import { CloseIcon, ClockIcon, DlqIcon, RefreshIcon, UsersIcon } from '@/components/Icons'
import { hasOpenOverlay } from '@/components/ConfirmHost'
import { PlugIcon, ServerIcon, SlidersIcon, WalletIcon } from '@/components/TopbarMenu'
import { useAuth } from '@/auth/AuthContext'
import { useI18n } from '@/i18n/I18nContext'
import type { Locale } from '@/i18n/translations'
import { useAccounts } from '@/settings/AccountsContext'
import { accountsView, providerInitial } from '@/settings/accounts'
import { useSettings } from '@/settings/SettingsContext'
import {
  visibleSettingsSections,
  type SettingsSectionId,
} from '@/settings/settings'
import { roleOf } from '@/types/auth'
import '@/styles/settings-shell.css'

export interface SettingsModalProps {
  open: boolean
  section: SettingsSectionId
  onClose: () => void
  onSectionChange: (section: SettingsSectionId) => void
}

const SECTION_LABEL: Record<SettingsSectionId, Record<Locale, string>> = {
  providers: {
    ru: 'Провайдеры котировок',
    en: 'Quote providers',
    zh: '行情提供商',
  },
  exchange: {
    ru: 'Биржи и API-ключи',
    en: 'Exchanges & API keys',
    zh: '交易所与 API 密钥',
  },
  account: {
    ru: 'Счёт и риск',
    en: 'Account & risk',
    zh: '账户与风险',
  },
  schedule: {
    ru: 'Плановая загрузка',
    en: 'Scheduled loading',
    zh: '定时加载',
  },
  users: {
    ru: 'Пользователи',
    en: 'Users',
    zh: '用户',
  },
  dlq: {
    ru: 'DLQ сообщения',
    en: 'DLQ messages',
    zh: 'DLQ 消息',
  },
  general: {
    ru: 'Общие',
    en: 'General',
    zh: '通用',
  },
}

const FOOT_NOTE: Record<Locale, string> = {
  ru: 'Настройки общие для режимов «День», «Бэктест» и «Live».',
  en: 'Settings are shared across Day, Backtest and Live modes.',
  zh: '设置适用于“日线”“回测”和“实时”模式。',
}

interface SectionLink {
  id: SettingsSectionId
  icon: ReactNode
  tone: string
}

const SECTIONS: SectionLink[] = [
  {
    id: 'providers',
    icon: <ServerIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-indigo',
  },
  {
    id: 'schedule',
    icon: <ClockIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-orange',
  },
  {
    id: 'users',
    icon: <UsersIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-teal',
  },
  {
    id: 'dlq',
    icon: <DlqIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-orange',
  },
  {
    id: 'exchange',
    icon: <PlugIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-blue',
  },
  {
    id: 'account',
    icon: <WalletIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-green',
  },
  {
    id: 'general',
    icon: <SlidersIcon size={14} strokeWidth={2} />,
    tone: 'menu-ico-gray',
  },
]

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

export function SettingsModal({
  open,
  section,
  onClose,
  onSectionChange,
}: SettingsModalProps) {
  const { t, locale } = useI18n()
  const { user } = useAuth()
  const visibleIds = visibleSettingsSections(roleOf(user))
  const activeSection: SettingsSectionId = visibleIds.includes(section)
    ? section
    : 'general'
  const sections = SECTIONS.filter((item) => visibleIds.includes(item.id))
  const { settings } = useSettings()
  const { accounts, loading, error, reload } = useAccounts()
  const state = accountsView({ accounts, loading, error }, settings.conn)
  const accountViews = state.status === 'ready' ? state.views : []
  const titleId = useId()
  const sheetRef = useRef<HTMLDivElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const restoreRef = useRef<HTMLElement | null>(null)

  const [rendered, setRendered] = useState(open)
  const [entered, setEntered] = useState(false)

  useEffect(() => {
    if (open) {
      if (!restoreRef.current) {
        restoreRef.current = document.activeElement as HTMLElement | null
      }
      setRendered(true)
      const frame = window.requestAnimationFrame(() => setEntered(true))
      return () => window.cancelAnimationFrame(frame)
    }

    setEntered(false)
    const timer = window.setTimeout(() => {
      setRendered(false)
      const restore = restoreRef.current
      const active = document.activeElement
      const canRestore =
        !active ||
        active === document.body ||
        Boolean(sheetRef.current?.contains(active))
      if (restore && canRestore && document.contains(restore)) {
        restore.focus({ preventScroll: true })
      }
      restoreRef.current = null
    }, 230)
    return () => window.clearTimeout(timer)
  }, [open])

  useEffect(() => {
    if (!open || !rendered) return
    const frame = window.requestAnimationFrame(() => {
      sheetRef.current?.focus({ preventScroll: true })
    })
    return () => window.cancelAnimationFrame(frame)
  }, [open, rendered])

  useEffect(() => {
    if (!rendered) return
    const previous = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = previous
    }
  }, [rendered])

  useEffect(() => {
    return () => {
      const restore = restoreRef.current
      if (restore && document.contains(restore)) {
        restore.focus({ preventScroll: true })
      }
      restoreRef.current = null
    }
  }, [])

  useEffect(() => {
    if (bodyRef.current) bodyRef.current.scrollTop = 0
  }, [section, open])

  useEffect(() => {
    if (!open) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (event.defaultPrevented) return
        if (
          hasOpenOverlay() ||
          document.querySelector('.alert-sheet, .confirm-backdrop, [role="alertdialog"]')
        ) {
          return
        }
        event.preventDefault()
        event.stopPropagation()
        onClose()
        return
      }

      if (event.key !== 'Tab') return
      if (
        hasOpenOverlay() ||
        document.querySelector('.alert-sheet, [role="alertdialog"]')
      ) {
        return
      }
      const root = sheetRef.current
      if (!root) return
      const focusable = Array.from(
        root.querySelectorAll<HTMLElement>(FOCUSABLE),
      ).filter((element) => element.getClientRects().length > 0)
      if (focusable.length === 0) {
        event.preventDefault()
        root.focus({ preventScroll: true })
        return
      }

      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      const active = document.activeElement
      if (event.shiftKey) {
        if (active === first || active === root || !root.contains(active)) {
          event.preventDefault()
          last.focus()
        }
      } else if (active === last || active === root || !root.contains(active)) {
        event.preventDefault()
        first.focus()
      }
    }

    document.addEventListener('keydown', handleKeyDown, true)
    return () => document.removeEventListener('keydown', handleKeyDown, true)
  }, [open, onClose])

  if (!rendered) return null

  return createPortal(
    <div
      className={`backdrop settings-backdrop${entered ? ' in' : ''}`}
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div
        ref={sheetRef}
        className="sheet settings-sheet"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
      >
        <div className="settings">
          <aside className="set-side">
            <div className="acc">
              {state.status === 'loading' ? (
                <div className="acc-line">
                  <div>
                    <small>{t('acc.loading')}</small>
                  </div>
                </div>
              ) : state.status === 'error' ? (
                <div className="acc-line">
                  <div>
                    <b>{t('acc.error')}</b>
                    <small>{state.message}</small>
                  </div>
                </div>
              ) : accountViews.length === 0 ? (
                <div className="acc-line">
                  <div>
                    <small>{t('acc.empty')}</small>
                  </div>
                </div>
              ) : (
                accountViews.map((view) => (
                  <div className="acc-line" key={view.id}>
                    <span
                      className={`ex-ava${view.exchange ? ` ${view.exchange}` : ''}`}
                      aria-hidden="true"
                    >
                      {providerInitial(view.provider)}
                      {view.connected === null ? null : (
                        <i className={`st${view.connected ? '' : ' off'}`} />
                      )}
                    </span>
                    <div>
                      <b>{view.label}</b>
                      <small>{view.currency}</small>
                    </div>
                  </div>
                ))
              )}
              {state.status === 'error' ? (
                <button
                  type="button"
                  className="btn sm"
                  onClick={() => void reload()}
                >
                  <RefreshIcon size={13} />
                  {t('acc.retry')}
                </button>
              ) : null}
            </div>

            {sections.map((item) => {
              const active = item.id === activeSection
              return (
                <button
                  key={item.id}
                  type="button"
                  className={`set-nav${active ? ' on' : ''}`}
                  aria-current={active ? 'page' : undefined}
                  title={SECTION_LABEL[item.id][locale]}
                  onClick={() => {
                    onSectionChange(item.id)
                    if (bodyRef.current) bodyRef.current.scrollTop = 0
                  }}
                >
                  <span className={`menu-ico ${item.tone}`}>{item.icon}</span>
                  <span>{SECTION_LABEL[item.id][locale]}</span>
                </button>
              )
            })}

            <div className="foot">{FOOT_NOTE[locale]}</div>
          </aside>

          <div className="set-main">
            <div className="set-head">
              <h2 id={titleId}>{SECTION_LABEL[activeSection][locale]}</h2>
              <div className="grow" />
              <button
                type="button"
                className="btn plain icon"
                aria-label={t('settings.close')}
                title={`${t('settings.close')} (Esc)`}
                onClick={onClose}
              >
                <CloseIcon size={16} />
              </button>
            </div>

            <div className="set-body" ref={bodyRef}>
              {activeSection === 'providers' ? <QuoteProvidersSection /> : null}
              {activeSection === 'exchange' ? <ConnectionsSection /> : null}
              {activeSection === 'account' ? <AccountSection /> : null}
              {activeSection === 'schedule' ? <ScheduleSection /> : null}
              {activeSection === 'users' ? <UsersSection /> : null}
              {activeSection === 'dlq' ? <DlqSection /> : null}
              {activeSection === 'general' ? <GeneralSection /> : null}
            </div>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}