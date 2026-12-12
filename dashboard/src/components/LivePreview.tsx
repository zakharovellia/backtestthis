import { useId } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import { ChartIcon } from './Icons'

export function LivePreview() {
  const { t } = useI18n()
  const gradientId = useId().replace(/:/g, '')

  return (
    <div className="auth-preview glass" aria-label={t('auth.livePreview')}>
      <div className="auth-preview-head">
        <div className="auth-preview-title">
          <span className="dot pulse" />
          <b>{t('auth.live')}</b>
          <span>{t('auth.liveStatus')}</span>
        </div>
        <span className="auth-preview-badge">
          <ChartIcon size={14} />
          {t('auth.livePreview')}
        </span>
      </div>
      <div className="auth-preview-metrics">
        <div className="auth-preview-metric">
          <span>{t('auth.previewEquity')}</span>
          <b>$1 284 300</b>
        </div>
        <div className="auth-preview-metric">
          <span>{t('auth.previewPnl')}</span>
          <b className="pos">+2.18%</b>
        </div>
        <div className="auth-preview-metric">
          <span>{t('auth.previewPositions')}</span>
          <b>12</b>
        </div>
      </div>
      <div className="auth-preview-chart" aria-hidden="true">
        <svg viewBox="0 0 520 120" preserveAspectRatio="none">
          <defs>
            <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0" stopColor="#30D158" stopOpacity=".34" />
              <stop offset="1" stopColor="#30D158" stopOpacity="0" />
            </linearGradient>
          </defs>
          <path
            d="M0 96 C24 92 36 80 58 82 S92 70 112 72 S146 54 170 58 S206 42 232 48 S268 30 296 36 S334 22 360 28 S398 14 424 20 S474 10 520 6 L520 120 L0 120 Z"
            fill={`url(#${gradientId})`}
          />
          <path
            d="M0 96 C24 92 36 80 58 82 S92 70 112 72 S146 54 170 58 S206 42 232 48 S268 30 296 36 S334 22 360 28 S398 14 424 20 S474 10 520 6"
            fill="none"
            stroke="#30D158"
            strokeWidth="2"
            strokeLinecap="round"
          />
        </svg>
      </div>
      <div className="auth-preview-foot">
        <span>
          <span className="dot" /> 6
        </span>
        <span className="auth-preview-sep" />
        <span>BTC/USDT</span>
        <span>NVDA</span>
        <span>SPY</span>
      </div>
    </div>
  )
}
