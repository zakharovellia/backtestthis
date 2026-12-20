import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useAuth } from '@/auth/AuthContext'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import type { AuthProviderId } from '@/types/auth'

import brandWordmark from '@/assets/brand/backtestthis-text-outline.png'

import { Avatar } from './Avatar'
import {
  ArrowRightIcon,
  CloseIcon,
  LogoMark,
  ShieldIcon,
} from './Icons'
import { ProviderButton } from './ProviderButton'

export function AuthCard() {
  const { state, user, error, providers, login, logout, refresh } = useAuth()
  const { t } = useI18n()
  const navigate = useNavigate()
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<TranslationKey | null>(null)

  const withBusy = async (action: () => Promise<void>) => {
    setBusy(true)
    setNotice(null)
    try {
      await action()
    } finally {
      setBusy(false)
    }
  }

  const handleProvider = (provider: AuthProviderId) => {
    if (provider !== 'github') {
      setNotice('auth.providerUnsupported')
      return
    }
    setNotice(null)
    login(provider)
  }

  const providerButtons = (
    <div className="auth-providers">
      {providers.map((provider) => (
        <ProviderButton
          key={provider}
          provider={provider}
          label={t(`auth.provider.${provider}` as TranslationKey)}
          onClick={() => handleProvider(provider)}
        />
      ))}
    </div>
  )

  const handleRetry = () => withBusy(refresh)
  const handleLogout = () => withBusy(logout)
  const handleSwitch = () =>
    withBusy(async () => {
      await logout()
      navigate('/')
    })

  if (state === 'loading') {
    return (
      <div className="auth-card glass auth-card-state" aria-live="polite">
        <div className="auth-card-logo">
          <LogoMark size={52} />
        </div>
        <div className="spinner" aria-hidden="true" />
        <h2 className="auth-card-title">{t('auth.loading')}</h2>
        <p className="auth-card-subtitle">{t('auth.heroSubtitle')}</p>
      </div>
    )
  }

  if (state === 'denied') {
    return (
      <div className="auth-card glass" aria-live="polite">
        <div className="auth-card-logo">
          <LogoMark size={52} />
        </div>
        <div className="auth-state-icon is-denied">
          <ShieldIcon size={24} />
        </div>
        <h2 className="auth-card-title">{t('auth.deniedTitle')}</h2>
        <p className="auth-card-subtitle">{t('auth.deniedMessage')}</p>
        <p className="auth-card-kicker">{t('auth.tryAnother')}</p>
        {providerButtons}
        {notice ? <p className="auth-notice">{t(notice)}</p> : null}
        <div className="auth-divider">
          <span>{t('auth.or')}</span>
        </div>
        <button type="button" className="btn lg block" onClick={handleLogout} disabled={busy}>
          {t('auth.signOut')}
        </button>
      </div>
    )
  }

  if (state === 'error') {
    return (
      <div className="auth-card glass" aria-live="polite">
        <div className="auth-card-logo">
          <LogoMark size={52} />
        </div>
        <div className="auth-state-icon is-error">
          <CloseIcon size={24} />
        </div>
        <h2 className="auth-card-title">{t('auth.errorTitle')}</h2>
        <p className="auth-card-subtitle">{t('auth.errorMessage')}</p>
        {error ? <p className="auth-error-detail">{error}</p> : null}
        <div className="auth-actions">
          <button type="button" className="btn primary lg block" onClick={handleRetry} disabled={busy}>
            {t('auth.retry')}
          </button>
        </div>
        <div className="auth-divider">
          <span>{t('auth.or')}</span>
        </div>
        <p className="auth-card-kicker">{t('auth.tryAnother')}</p>
        {providerButtons}
        {notice ? <p className="auth-notice">{t(notice)}</p> : null}
        <button type="button" className="auth-link" onClick={handleLogout} disabled={busy}>
          {t('auth.signOut')}
        </button>
      </div>
    )
  }

  if (state === 'authenticated' && user) {
    const providerKey = user.provider
      ? (`auth.provider.${user.provider}` as TranslationKey)
      : 'auth.providerFallback'
    // A user without a display name is shown by login; repeating the login
    // under the name would print the same string twice.
    const displayName = user.name || user.login

    return (
      <div className="auth-card glass" aria-live="polite">
        <div className="auth-card-logo">
          <LogoMark size={52} />
        </div>
        <h2 className="auth-card-title">{t('auth.signedInTitle')}</h2>
        <p className="auth-card-subtitle">
          {t('auth.signedInMessage', { name: displayName })}
        </p>
        <div className="auth-user-card">
          <Avatar user={user} size={48} />
          <div className="auth-user-text">
            <b>{displayName}</b>
            {user.name && user.name !== user.login ? <span>{user.login}</span> : null}
            <small>{t(providerKey)}</small>
          </div>
        </div>
        <div className="auth-actions">
          <button
            type="button"
            className="btn primary lg block"
            onClick={() => navigate('/dashboard')}
          >
            {t('auth.continue')}
            <ArrowRightIcon size={18} />
          </button>
          <button type="button" className="btn lg block" onClick={handleLogout} disabled={busy}>
            {t('auth.signOut')}
          </button>
        </div>
        <button type="button" className="auth-link" onClick={handleSwitch} disabled={busy}>
          {t('auth.switchAccount')}
        </button>
      </div>
    )
  }

  return (
    <div className="auth-card glass" aria-live="polite">
      <div className="auth-card-logo">
        <LogoMark size={52} />
      </div>
      <div className="auth-card-heading">
        <img className="auth-card-wordmark" src={brandWordmark} alt="BacktestThis" />
        <p className="auth-card-subtitle">{t('auth.signInSubtitle')}</p>
      </div>
      {providerButtons}
      {notice ? <p className="auth-notice">{t(notice)}</p> : null}
      <p className="auth-legal">
        {t('auth.byContinuing')} <Link to="/terms">{t('auth.termsLink')}</Link>{' '}
        {t('auth.and')} <Link to="/privacy">{t('auth.privacyLink')}</Link>
        {t('auth.termsAfter')}
      </p>
    </div>
  )
}
