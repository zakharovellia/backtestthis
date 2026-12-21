import { Link } from 'react-router-dom'
import { AuthLayout } from '@/components/AuthLayout'
import { LogoMark } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'

const LEGAL_REVISION_DATE = new Date(Date.UTC(2026, 0, 1))

export function LegalPage({ kind }: { kind: 'terms' | 'privacy' }) {
  const { t, locale } = useI18n()
  const title = kind === 'terms' ? t('auth.termsTitle') : t('auth.privacyTitle')
  const body = kind === 'terms' ? t('auth.termsBody') : t('auth.privacyBody')
  const updated = new Intl.DateTimeFormat(locale, {
    year: 'numeric',
    month: 'long',
    day: 'numeric',
    timeZone: 'UTC',
  }).format(LEGAL_REVISION_DATE)

  return (
    <AuthLayout>
      <div className="auth-card glass legal-card">
        <div className="auth-card-logo">
          <LogoMark size={42} />
        </div>
        <span className="eyebrow">{t('auth.legal')}</span>
        <h2 className="auth-card-title">{title}</h2>
        <p className="legal-updated">{t('auth.updated', { date: updated })}</p>
        <p className="auth-card-subtitle">{body}</p>
        <div className="auth-actions">
          <Link to="/" className="btn lg block">
            {t('auth.back')}
          </Link>
        </div>
      </div>
    </AuthLayout>
  )
}
