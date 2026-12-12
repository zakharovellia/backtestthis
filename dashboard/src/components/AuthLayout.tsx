import type { ReactNode } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import { Brand } from './Brand'
import { LanguageSwitcher } from './LanguageSwitcher'
import { LivePreview } from './LivePreview'
import { GlobeIcon, ShieldIcon, UsersIcon } from './Icons'

export function AuthLayout({ children }: { children: ReactNode }) {
  const { t } = useI18n()

  return (
    <div className="auth-page">
      <div className="auth-ambient" aria-hidden="true" />
      <header className="auth-header">
        <Brand size={46} />
        <LanguageSwitcher />
      </header>
      <main className="auth-main">
        <section className="auth-hero" aria-labelledby="auth-hero-title">
          <div className="auth-hero-copy">
            <span className="eyebrow">{t('auth.eyebrow')}</span>
            <h1 id="auth-hero-title">{t('auth.heroTitle')}</h1>
            <p>{t('auth.heroSubtitle')}</p>
            <ul className="auth-features">
              <li>
                <UsersIcon size={18} />
                <span>{t('auth.featureMultiUser')}</span>
              </li>
              <li>
                <GlobeIcon size={18} />
                <span>{t('auth.featureMultiLanguage')}</span>
              </li>
              <li>
                <ShieldIcon size={18} />
                <span>{t('auth.featureSecure')}</span>
              </li>
            </ul>
          </div>
          <LivePreview />
        </section>
        <section className="auth-panel">{children}</section>
      </main>
      <footer className="auth-footer">
        <span>© {new Date().getFullYear()} BacktestThis</span>
        <span className="auth-footer-sep" aria-hidden="true" />
        <span>{t('auth.footer')}</span>
        <span className="auth-footer-sep" aria-hidden="true" />
        <span>{t('auth.version', { version: __APP_VERSION__ })}</span>
      </footer>
    </div>
  )
}
