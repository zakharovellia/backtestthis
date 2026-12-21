import type { SessionNote } from '@/api/sessionNotes'
import { ErrorBoundary } from '@/components/ErrorBoundary'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { NotesPanel } from './NotesPanel'
import {
  dayPaneStatusText,
  formatWeekday,
  type DayPaneState,
  type SessionSummary,
} from './dayData'

interface SessionInspectorProps {
  open: boolean
  symbol: string
  dateKey: string | null
  author: string
  summary: SessionSummary | null
  status: DayPaneState
  notes: SessionNote[]
  notesLoading: boolean
  notesError: boolean
  formatPrice: (value: number) => string
  formatSignedPrice: (value: number) => string
  formatPercent: (value: number) => string
  formatRatio: (value: number) => string
  formatVolume: (value: number) => string
  onNotesChanged: () => void
  onOpenDate: (isoDate: string) => void
}

function tone(value: number): string {
  return value > 0 ? 'pos' : value < 0 ? 'neg' : ''
}

export function SessionInspector({
  open,
  symbol,
  dateKey,
  author,
  summary,
  status,
  notes,
  notesLoading,
  notesError,
  formatPrice,
  formatSignedPrice,
  formatPercent,
  formatRatio,
  formatVolume,
  onNotesChanged,
  onOpenDate,
}: SessionInspectorProps) {
  const { t, locale } = useI18n()
  const statusText = dayPaneStatusText(status)
  const position = (value: number) => {
    if (!summary) return 50
    const span = summary.high - summary.low
    if (span <= 0) return 50
    return Math.min(100, Math.max(0, ((value - summary.low) / span) * 100))
  }

  return (
    <aside className={`inspector glass${open ? '' : ' closed'}`} aria-hidden={!open}>
      <div className="insp-scroll">
        <ErrorBoundary resetKey={`${symbol}:${dateKey}`}>
          <section className="insp-sec">
            <div className="sec-title">
              {t('day.summary.session')}
              <span className="r faint">{dateKey ? formatWeekday(dateKey, locale) : ''}</span>
            </div>
            {summary ? (
              <>
                <div className="big-price">
                  <b>{formatPrice(summary.close)}</b>
                  <span className={tone(summary.change)}>
                    {formatSignedPrice(summary.change)} · {formatPercent(summary.changePct)}
                  </span>
                </div>
                <div className="stat-grid">
                  <div>
                    <small>{t('day.summary.prevClose')}</small>
                    <b>{summary.previousClose === null ? '—' : formatPrice(summary.previousClose)}</b>
                  </div>
                  <div>
                    <small>{t('day.summary.gapOpen')}</small>
                    <b className={tone(summary.gap)}>{formatPercent(summary.gapPct)}</b>
                  </div>
                  <div>
                    <small>{t('day.summary.range')}</small>
                    <b>
                      {formatPrice(summary.range)}
                      {summary.rangePct === null
                        ? ''
                        : ` · ${formatPercent(summary.rangePct).replace(/^\+/, '')}`}
                    </b>
                  </div>
                  <div>
                    <small>{t('day.summary.rangeAtr')}</small>
                    <b>{summary.rangeAtr === null ? '—' : `${formatRatio(summary.rangeAtr)}×`}</b>
                  </div>
                  <div>
                    <small>{t('day.summary.volumeAbs')}</small>
                    <b>{formatVolume(summary.volume)}</b>
                  </div>
                  <div>
                    <small>{t('day.summary.volumeAvg')}</small>
                    <b className={summary.volumeRatio !== null && summary.volumeRatio >= 1 ? 'pos' : ''}>
                      {summary.volumeRatio === null ? '—' : `${formatRatio(summary.volumeRatio)}×`}
                    </b>
                  </div>
                  <div className="wide">
                    <small>{t('day.summary.type')}</small>
                    <b>{t(`day.dayType.${summary.dayType}` as TranslationKey)}</b>
                  </div>
                </div>
                <div className="range-bar">
                  <div className="track">
                    <span
                      className="mk o"
                      style={{ left: `${position(summary.open)}%` }}
                      title={`Open ${formatPrice(summary.open)}`}
                    />
                    <span
                      className="mk c"
                      style={{ left: `${position(summary.close)}%` }}
                      title={`Close ${formatPrice(summary.close)}`}
                    />
                  </div>
                  <div className="lbl">
                    <span>L {formatPrice(summary.low)}</span>
                    <span>{t('day.summary.rangeLegend')}</span>
                    <span>H {formatPrice(summary.high)}</span>
                  </div>
                </div>
              </>
            ) : (
              <div
                className={`empty-note${status.status === 'error' ? ' is-error' : ''}${status.status === 'loading' ? ' is-loading' : ''}`}
              >
                {status.status === 'loading' ? (
                  <span className="day-spinner" aria-hidden="true" />
                ) : null}
                <span>{statusText ? t(statusText) : t('day.noData')}</span>
              </div>
            )}
          </section>
          {dateKey ? (
            <NotesPanel
              symbol={symbol}
              dateKey={dateKey}
              author={author}
              notes={notes}
              loading={notesLoading}
              error={notesError}
              onChanged={onNotesChanged}
              onOpenDate={onOpenDate}
            />
          ) : null}
        </ErrorBoundary>
      </div>
    </aside>
  )
}
