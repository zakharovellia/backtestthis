import { useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import { useI18n } from '@/i18n/I18nContext'
import type { BacktestTrade } from '@/api/backtest'
import { formatBars, formatPercent, formatPrice, formatUtcTime } from './backtestFormat'

interface TradeBreakdownProps {
  trade: BacktestTrade
  index: number
  total: number
  onPrev: () => void
  onNext: () => void
  onOpenCharts?: () => void
  onClose: () => void
}

export function TradeBreakdown({
  trade,
  index,
  total,
  onPrev,
  onNext,
  onOpenCharts,
  onClose,
}: TradeBreakdownProps) {
  const { t, locale } = useI18n()
  const dialogRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const previousFocus =
      document.activeElement instanceof HTMLElement ? document.activeElement : null
    dialogRef.current?.focus()
    return () => {
      previousFocus?.focus?.()
    }
  }, [])

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        onClose()
      }
      if (event.key === 'ArrowLeft') {
        event.preventDefault()
        onPrev()
      }
      if (event.key === 'ArrowRight') {
        event.preventDefault()
        onNext()
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [onClose, onPrev, onNext])

  const price = (value: number) => formatPrice(value, locale)

  return createPortal(
    <div
      className="bt-modal-backdrop"
      role="presentation"
      onMouseDown={(event) => event.target === event.currentTarget && onClose()}
    >
      <div
        className="bt-modal glass"
        role="dialog"
        aria-modal="true"
        aria-label={t('bt.breakdown.title')}
        ref={dialogRef}
        tabIndex={-1}
      >
        <header className="bt-modal-head">
          <button
            type="button"
            className="btn icon-btn"
            aria-label={t('bt.breakdown.prev')}
            title={t('bt.breakdown.prev')}
            onClick={onPrev}
          >
            ‹
          </button>
          <div className="bt-modal-title">
            <b>
              {t('bt.breakdown.title')} №{trade.ordinal}
            </b>
            <small>
              {trade.symbol} · {trade.side === 'long' ? 'LONG' : 'SHORT'} · {index + 1} / {total}
            </small>
          </div>
          <button
            type="button"
            className="btn icon-btn"
            aria-label={t('bt.breakdown.next')}
            title={t('bt.breakdown.next')}
            onClick={onNext}
          >
            ›
          </button>
          {onOpenCharts ? (
            <button type="button" className="btn primary" onClick={onOpenCharts}>
              D1 · H1 · M1
            </button>
          ) : null}
          <button type="button" className="btn" onClick={onClose}>
            {t('bt.breakdown.done')}
          </button>
        </header>
        <div className="bt-modal-body">
          <div className="bt-breakdown-grid">
            <div className="bt-breakdown-step">
              <h4>{t('bt.breakdown.entry')}</h4>
              <dl>
                <dt>{t('bt.breakdown.time')}</dt>
                <dd>{formatUtcTime(trade.entryTime, locale)}</dd>
                <dt>{t('bt.breakdown.price')}</dt>
                <dd>{price(trade.entryPrice)}</dd>
                <dt>{t('bt.breakdown.reason')}</dt>
                <dd>{trade.entryReason || '—'}</dd>
              </dl>
            </div>
            <div className="bt-breakdown-step">
              <h4>{t('bt.breakdown.exit')}</h4>
              <dl>
                <dt>{t('bt.breakdown.time')}</dt>
                <dd>{formatUtcTime(trade.exitTime, locale)}</dd>
                <dt>{t('bt.breakdown.price')}</dt>
                <dd>{price(trade.exitPrice)}</dd>
                <dt>{t('bt.breakdown.reason')}</dt>
                <dd>{trade.exitReason || '—'}</dd>
              </dl>
            </div>
            <div className="bt-breakdown-step">
              <h4>{t('bt.breakdown.care')}</h4>
              <dl>
                <dt>MAE</dt>
                <dd>{formatPercent(trade.maePct, locale, 2, false)}</dd>
                <dt>MFE</dt>
                <dd>{formatPercent(trade.mfePct, locale, 2, false)}</dd>
                <dt>{t('bt.table.bars')}</dt>
                <dd>{formatBars(trade.bars)}</dd>
                <dt>{t('bt.breakdown.qty')}</dt>
                <dd>{trade.qty}</dd>
              </dl>
            </div>
            <div className="bt-breakdown-step">
              <h4>{t('bt.breakdown.result')}</h4>
              <dl>
                <dt>{t('bt.breakdown.pnl')}</dt>
                <dd className={trade.pnlPct >= 0 ? 'pos' : 'neg'}>
                  {formatPercent(trade.pnlPct, locale)}
                </dd>
                <dt>{t('bt.breakdown.pnlAbs')}</dt>
                <dd className={trade.pnlAbs >= 0 ? 'pos' : 'neg'}>{trade.pnlAbs.toFixed(2)}</dd>
                <dt>{t('bt.breakdown.formula')}</dt>
                <dd>
                  {trade.side === 'long'
                    ? `(${price(trade.exitPrice)} − ${price(trade.entryPrice)}) / ${price(trade.entryPrice)}`
                    : `(${price(trade.entryPrice)} − ${price(trade.exitPrice)}) / ${price(trade.entryPrice)}`}
                </dd>
              </dl>
            </div>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
