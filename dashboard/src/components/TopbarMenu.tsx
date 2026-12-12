import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { useNavigate } from 'react-router-dom'
import { createPortal } from 'react-dom'
import { Avatar } from '@/components/Avatar'
import { HeaderStatus } from '@/components/HeaderStatus'
import {
  ClockIcon,
  DlqIcon,
  InfoIcon,
  LogOutIcon,
  MenuIcon,
  RefreshIcon,
  SwitchIcon,
  UsersIcon,
} from '@/components/Icons'
import { useAuth } from '@/auth/AuthContext'
import { useI18n } from '@/i18n/I18nContext'
import { localeNames, type TranslationKey } from '@/i18n/translations'
import { useAccounts } from '@/settings/AccountsContext'
import { accountsView, exchangeIdOf, providerInitial } from '@/settings/accounts'
import { menuRisk } from '@/settings/accountRisk'
import { useSettings } from '@/settings/SettingsContext'
import { formatPct, type SettingsSectionId } from '@/settings/settings'
import { isAdminUser, roleOf } from '@/types/auth'
import '@/styles/settings-shell.css'

interface GlyphProps {
  size?: number
  strokeWidth?: number
}

function Glyph({
  size = 16,
  strokeWidth = 1.8,
  children,
}: GlyphProps & { children: ReactNode }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {children}
    </svg>
  )
}

export function PlugIcon(props: GlyphProps) {
  return (
    <Glyph {...props}>
      <path d="M9 3.5v4M15 3.5v4M6.8 7.5h10.4v3.8a5.2 5.2 0 0 1-10.4 0zM12 16.5v4" />
    </Glyph>
  )
}

export function ServerIcon(props: GlyphProps) {
  return (
    <Glyph {...props}>
      <rect x="3.2" y="4.2" width="17.6" height="7.2" rx="2" />
      <rect x="3.2" y="12.6" width="17.6" height="7.2" rx="2" />
      <circle cx="6.6" cy="7.8" r="1" fill="currentColor" stroke="none" />
      <circle cx="6.6" cy="16.2" r="1" fill="currentColor" stroke="none" />
      <path d="M14.4 7.8h3.2M14.4 16.2h3.2" />
    </Glyph>
  )
}

export function WalletIcon(props: GlyphProps) {
  return (
    <Glyph {...props}>
      <rect x="3.2" y="6.2" width="17.6" height="13.6" rx="3" />
      <path d="M3.4 10.2h17.2" />
      <circle cx="16.4" cy="14.8" r="1.2" fill="currentColor" stroke="none" />
      <path d="M6 6.2l9.5-2.6a1.4 1.4 0 0 1 1.8 1.3v1.3" />
    </Glyph>
  )
}

export function SlidersIcon(props: GlyphProps) {
  return (
    <Glyph {...props}>
      <path d="M4 7h9M18 7h2M4 17h3M11 17h9" />
      <circle cx="15.5" cy="7" r="2.3" />
      <circle cx="8.8" cy="17" r="2.3" />
    </Glyph>
  )
}

export function TagsIcon(props: GlyphProps) {
  return (
    <Glyph {...props}>
      <path d="M4 6.4h9.2l6.4 5.6-6.4 5.6H4z" />
      <circle cx="7.6" cy="12" r="1.2" fill="currentColor" stroke="none" />
    </Glyph>
  )
}

export function KeyboardIcon(props: GlyphProps) {
  return (
    <Glyph {...props}>
      <rect x="2.8" y="6" width="18.4" height="12" rx="2.6" />
      <path d="M6.5 9.5h.01M10 9.5h.01M13.5 9.5h.01M17 9.5h.01M6.5 12.5h.01M17 12.5h.01M8.5 15h7" />
    </Glyph>
  )
}

export interface TopbarMenuProps {
  onOpenSettings: (section: SettingsSectionId) => void
  onOpenTemplates: () => void
  onOpenHotkeys: () => void
  onOpenAbout: () => void
}

const MENU_WIDTH = 312
const VIEWPORT_MARGIN = 8
const GAP = 8

export function TopbarMenu({
  onOpenSettings,
  onOpenTemplates,
  onOpenHotkeys,
  onOpenAbout,
}: TopbarMenuProps) {
  const { user, logout } = useAuth()
  const { t, locale, setLocale, locales } = useI18n()
  const { settings } = useSettings()
  const { accounts, loading, error, reload } = useAccounts()
  const state = accountsView({ accounts, loading, error }, settings.conn)
  const accountViews = state.status === 'ready' ? state.views : []
  const risk = menuRisk(accounts)
  const riskExchange = risk ? exchangeIdOf(risk.provider) : null
  const navigate = useNavigate()

  const rootRef = useRef<HTMLDivElement>(null)
  const buttonRef = useRef<HTMLButtonElement>(null)
  const popoverRef = useRef<HTMLDivElement>(null)

  const [open, setOpen] = useState(false)
  const [placed, setPlaced] = useState(false)
  const [position, setPosition] = useState({ left: 0, top: 0 })

  const place = useCallback(() => {
    const anchor = buttonRef.current
    const popover = popoverRef.current
    if (!anchor || !popover) return
    const rect = anchor.getBoundingClientRect()
    const width = popover.offsetWidth || MENU_WIDTH
    const height = popover.offsetHeight
    const viewportWidth = window.innerWidth
    const viewportHeight = window.innerHeight

    const left = Math.round(
      Math.min(
        Math.max(VIEWPORT_MARGIN, rect.right - width),
        viewportWidth - width - VIEWPORT_MARGIN,
      ),
    )
    let top = Math.round(rect.bottom + GAP)
    if (top + height > viewportHeight - VIEWPORT_MARGIN) {
      const above = Math.round(rect.top - GAP - height)
      top =
        above >= VIEWPORT_MARGIN
          ? above
          : Math.max(VIEWPORT_MARGIN, viewportHeight - height - VIEWPORT_MARGIN)
    }
    setPosition({ left, top })
  }, [])

  const close = useCallback(() => {
    setOpen(false)
    setPlaced(false)
  }, [])

  useLayoutEffect(() => {
    if (!open) return
    place()
    const frame = window.requestAnimationFrame(() => setPlaced(true))
    const handleViewport = () => place()
    window.addEventListener('resize', handleViewport)
    window.addEventListener('scroll', handleViewport, true)
    return () => {
      window.cancelAnimationFrame(frame)
      window.removeEventListener('resize', handleViewport)
      window.removeEventListener('scroll', handleViewport, true)
    }
  }, [open, place])

  useEffect(() => {
    if (!open || !placed) return
    popoverRef.current
      ?.querySelector<HTMLElement>('[role="menuitem"]')
      ?.focus({ preventScroll: true })
  }, [open, placed])

  useEffect(() => {
    if (!open) return
    const handlePointerDown = (event: PointerEvent) => {
      const target = event.target as Node
      if (
        !rootRef.current?.contains(target) &&
        !popoverRef.current?.contains(target)
      ) {
        close()
      }
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (document.querySelector('.alert-sheet, [role="alertdialog"]')) return
      event.preventDefault()
      close()
      buttonRef.current?.focus({ preventScroll: true })
    }
    document.addEventListener('pointerdown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [open, close])

  const openSection = (section: SettingsSectionId) => {
    buttonRef.current?.focus({ preventScroll: true })
    close()
    onOpenSettings(section)
  }

  const openTemplates = () => {
    buttonRef.current?.focus({ preventScroll: true })
    close()
    onOpenTemplates()
  }

  const openHotkeys = () => {
    buttonRef.current?.focus({ preventScroll: true })
    close()
    onOpenHotkeys()
  }

  const openAbout = () => {
    buttonRef.current?.focus({ preventScroll: true })
    close()
    onOpenAbout()
  }

  const handleSignOut = async () => {
    close()
    await logout()
    navigate('/')
  }

  const providerKey = user?.provider
    ? (`auth.provider.${user.provider}` as TranslationKey)
    : 'auth.providerFallback'
  const roleKey = `users.role.${roleOf(user)}` as TranslationKey
  const admin = isAdminUser(user)

  const connectedCount = accountViews.filter((view) => view.connected).length

  return (
    <div className="topbar-menu" ref={rootRef}>
      <button
        type="button"
        ref={buttonRef}
        id="menuBtn"
        className="btn glass-btn menu-btn"
        aria-label={t('menu.aria')}
        aria-haspopup="menu"
        aria-expanded={open}
        title={t('menu.aria')}
        onClick={() => {
          if (open) close()
          else setOpen(true)
        }}
      >
        <MenuIcon size={18} strokeWidth={2} />
      </button>

      {open
        ? createPortal(
            <div
              ref={popoverRef}
              className={`popover menu-popover${placed ? ' in' : ''}`}
              role="menu"
              aria-label={t('menu.aria')}
              style={{
                left: position.left,
                top: position.top,
                width: MENU_WIDTH,
                visibility: placed ? 'visible' : 'hidden',
              }}
            >
          <div className="menu-inner">
            <div className="menu-heads">
              {state.status === 'loading' ? (
                <div className="menu-head">
                  <div>
                    <small>{t('acc.loading')}</small>
                  </div>
                </div>
              ) : state.status === 'error' ? (
                <div className="menu-head">
                  <div>
                    <b>{t('acc.error')}</b>
                    <small>{state.message}</small>
                  </div>
                </div>
              ) : accountViews.length === 0 ? (
                <div className="menu-head">
                  <div>
                    <small>{t('acc.empty')}</small>
                  </div>
                </div>
              ) : (
                accountViews.map((view) => (
                  <div className="menu-head" key={view.id}>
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
            </div>

            {state.status === 'error' ? (
              <button
                type="button"
                className="menu-item"
                role="menuitem"
                onClick={() => void reload()}
              >
                <span className="menu-ico menu-ico-gray">
                  <RefreshIcon size={14} strokeWidth={2} />
                </span>
                <span>{t('acc.retry')}</span>
                <span className="r" />
              </button>
            ) : null}

            <div className="menu-sep" />

            {admin ? (
              <button
                type="button"
                className="menu-item"
                role="menuitem"
                onClick={() => openSection('providers')}
              >
                <span className="menu-ico menu-ico-indigo">
                  <ServerIcon size={14} strokeWidth={2} />
                </span>
                <span>{t('menu.providers')}</span>
                <span className="r" />
              </button>
            ) : null}

            {admin ? (
              <button
                type="button"
                className="menu-item"
                role="menuitem"
                onClick={() => openSection('schedule')}
              >
                <span className="menu-ico menu-ico-orange">
                  <ClockIcon size={14} strokeWidth={2} />
                </span>
                <span>{t('menu.schedule')}</span>
              </button>
            ) : null}

            {admin ? (
              <button
                type="button"
                className="menu-item"
                role="menuitem"
                onClick={() => openSection('users')}
              >
                <span className="menu-ico menu-ico-teal">
                  <UsersIcon size={14} strokeWidth={2} />
                </span>
                <span>{t('menu.users')}</span>
                <span className="r" />
              </button>
            ) : null}

            {admin ? (
              <button
                type="button"
                className="menu-item"
                role="menuitem"
                onClick={() => openSection('dlq')}
              >
                <span className="menu-ico menu-ico-orange">
                  <DlqIcon size={14} strokeWidth={2} />
                </span>
                <span>{t('menu.dlq')}</span>
                <span className="r" />
              </button>
            ) : null}

            <div className="menu-sep" />

            <button
              type="button"
              className="menu-item"
              role="menuitem"
              onClick={() => openSection('exchange')}
            >
              <span className="menu-ico menu-ico-blue">
                <PlugIcon size={14} strokeWidth={2} />
              </span>
              <span>{t('menu.exchange')}</span>
              <span className="r">
                {accountViews.length > 0
                  ? t('menu.connected', {
                      done: connectedCount,
                      total: accountViews.length,
                    })
                  : ''}
              </span>
            </button>

            <button
              type="button"
              className="menu-item"
              role="menuitem"
              onClick={() => openSection('account')}
            >
              <span className="menu-ico menu-ico-green">
                <WalletIcon size={14} strokeWidth={2} />
              </span>
              <span>{t('menu.account')}</span>
              <span className="r menu-risk">
                {risk ? (
                  <>
                    <span
                      className={`ex-ava xs${riskExchange ? ` ${riskExchange}` : ''}`}
                      aria-hidden="true"
                    >
                      {providerInitial(risk.provider)}
                    </span>
                    <span>{formatPct(risk.riskPct)}</span>
                  </>
                ) : null}
              </span>
            </button>

            <div className="menu-sep" />

            <button
              type="button"
              className="menu-item"
              role="menuitem"
              onClick={openTemplates}
            >
              <span className="menu-ico menu-ico-purple">
                <TagsIcon size={14} strokeWidth={2} />
              </span>
              <span>{t('menu.templates')}</span>
              <span className="r" />
            </button>

            <div className="menu-sep" />

            <button
              type="button"
              className="menu-item"
              role="menuitem"
              onClick={() => openSection('general')}
            >
              <span className="menu-ico menu-ico-gray">
                <SlidersIcon size={14} strokeWidth={2} />
              </span>
              <span>{t('menu.general')}</span>
              <span className="r" />
            </button>

            <div className="menu-sep" />

            <button
              type="button"
              className="menu-item"
              role="menuitem"
              onClick={openHotkeys}
            >
              <span className="menu-ico menu-ico-indigo">
                <KeyboardIcon size={14} strokeWidth={2} />
              </span>
              <span>{t('menu.hotkeys')}</span>
              <span className="r">
                <span className="kbd">?</span>
              </span>
            </button>

            <button
              type="button"
              className="menu-item"
              role="menuitem"
              onClick={openAbout}
            >
              <span className="menu-ico menu-ico-teal">
                <InfoIcon size={14} strokeWidth={2} />
              </span>
              <span>{t('menu.about')}</span>
              <span className="r" />
            </button>

            <div className="menu-sep" />

            <div className="menu-user">
              <div className="menu-user-top">
                {user ? (
                  <Avatar user={user} size={32} />
                ) : (
                  <span className="menu-user-avatar" aria-hidden="true" />
                )}
                <div className="menu-user-text">
                  <b>{user?.name || user?.login || t('auth.userFallback')}</b>
                  <small>
                    {user?.login
                      ? `${user.login} · ${t(providerKey)} · ${t(roleKey)}`
                      : t(providerKey)}
                  </small>
                </div>
              </div>

              <div className="menu-user-actions">
                <button type="button" className="btn sm" onClick={handleSignOut}>
                  <SwitchIcon size={13} />
                  {t('auth.switchAccount')}
                </button>
                <button type="button" className="btn sm" onClick={handleSignOut}>
                  <LogOutIcon size={13} />
                  {t('auth.signOut')}
                </button>
              </div>

              <div className="menu-lang">
                <span className="menu-lang-label">
                  {t('settings.section.language')}
                </span>
                <div
                  className="segmented menu-lang-seg"
                  role="group"
                  aria-label={t('settings.section.language')}
                >
                  {locales.map((code) => (
                    <button
                      key={code}
                      type="button"
                      className={code === locale ? 'is-active' : undefined}
                      aria-pressed={code === locale}
                      title={localeNames[code]}
                      onClick={() => setLocale(code)}
                    >
                      {code === 'zh' ? '中文' : code.toUpperCase()}
                    </button>
                  ))}
                </div>
              </div>

              <div className="menu-status">
                <HeaderStatus refreshSignal={0} />
              </div>
            </div>
          </div>
            </div>,
            document.body,
          )
        : null}
    </div>
  )
}