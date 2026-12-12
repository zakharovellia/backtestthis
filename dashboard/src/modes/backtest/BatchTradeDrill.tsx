// Разбор сделки батча: дневка и часовик слева, минутка справа — тем же
// компонентом PriceChart и той же раскладкой, что и на вкладке «День».
// Обёртка с классом day-mode включает стили панелей из day.css: чарты живут
// только в day-mode-контексте, дублировать эти стили ради бэктеста не нужно.
import { useEffect, useMemo, useState } from 'react'
import { fetchQuotes, type Quote } from '@/api/quotes'
import { ErrorBoundary } from '@/components/ErrorBoundary'
import { useI18n } from '@/i18n/I18nContext'
import { PriceChart, type ChartView } from '@/modes/day/PriceChart'
import { pricePrecisionFor, type Timeframe } from '@/modes/day/dayData'
import type { Drawing } from '@/modes/day/drawings'
import type { GraphSeriesRender } from '@/modes/day/graphIndicators'
import { formatPercent, formatPrice, formatUtcTime } from './backtestFormat'
import { DRILL_INTERVALS, drillWindows, type BatchTrade, type TimeWindow } from './batchResult'
import '@/modes/day/day.css'

type PaneKey = 'daily' | 'hourly' | 'minute'
type PaneStatus = 'loading' | 'ready' | 'empty' | 'error'

const PANES: Array<{ key: PaneKey; pane: Timeframe; badge: string; titleKey: 'day.chart.d1.title' | 'day.chart.h1.title' | 'day.chart.m1.title' }> = [
  { key: 'daily', pane: 'D1', badge: 'D1', titleKey: 'day.chart.d1.title' },
  { key: 'hourly', pane: 'H1', badge: 'H1', titleKey: 'day.chart.h1.title' },
  { key: 'minute', pane: 'M1', badge: 'M1', titleKey: 'day.chart.m1.title' },
]

const NO_QUOTES: Record<PaneKey, Quote[]> = { daily: [], hourly: [], minute: [] }
const EMPTY_SERIES: GraphSeriesRender[] = []
const LOADING: Record<PaneKey, PaneStatus> = {
  daily: 'loading',
  hourly: 'loading',
  minute: 'loading',
}

interface BatchTradeDrillProps {
  trade: BatchTrade
  onBack: () => void
}

export function BatchTradeDrill({ trade, onBack }: BatchTradeDrillProps) {
  const { t, locale } = useI18n()
  const windows = useMemo(
    () => drillWindows(trade.entryTime, trade.exitTime),
    [trade.entryTime, trade.exitTime],
  )
  const [quotes, setQuotes] = useState<Record<PaneKey, Quote[]>>(NO_QUOTES)
  const [status, setStatus] = useState<Record<PaneKey, PaneStatus>>(LOADING)
  const [expanded, setExpanded] = useState<Timeframe | null>(null)

  useEffect(() => {
    if (!windows) {
      setQuotes(NO_QUOTES)
      setStatus({ daily: 'error', hourly: 'error', minute: 'error' })
      return
    }
    let cancelled = false
    setQuotes(NO_QUOTES)
    setStatus(LOADING)
    const load = (interval: string, window: TimeWindow) =>
      fetchQuotes(trade.symbol, window.from, window.to, interval, trade.exchange ?? undefined)
    Promise.allSettled([
      load(DRILL_INTERVALS.daily, windows.daily),
      load(DRILL_INTERVALS.hourly, windows.hourly),
      load(DRILL_INTERVALS.minute, windows.minute),
    ]).then(([daily, hourly, minute]) => {
      if (cancelled) return
      const outcome = <T,>(result: PromiseSettledResult<T[]>): { data: T[]; status: PaneStatus } =>
        result.status === 'rejected'
          ? { data: [], status: 'error' }
          : { data: result.value, status: result.value.length ? 'ready' : 'empty' }
      const panes = { daily: outcome(daily), hourly: outcome(hourly), minute: outcome(minute) }
      setQuotes({
        daily: panes.daily.data,
        hourly: panes.hourly.data,
        minute: panes.minute.data,
      })
      setStatus({
        daily: panes.daily.status,
        hourly: panes.hourly.status,
        minute: panes.minute.status,
      })
    })
    return () => {
      cancelled = true
    }
  }, [windows, trade.symbol, trade.exchange])

  const precision = useMemo(
    () => pricePrecisionFor(quotes.daily, quotes.hourly, quotes.minute),
    [quotes],
  )
  const levels = useMemo<Drawing[]>(
    () => [
      { id: 'entry', kind: 'level', price: trade.entryPrice },
      { id: 'exit', kind: 'level', price: trade.exitPrice },
    ],
    [trade.entryPrice, trade.exitPrice],
  )
  // Индикаторы батч не грузит: панели показывают только цену сделки и её уровни.
  const series: GraphSeriesRender[] = EMPTY_SERIES
  const band =
    trade.entryTime && trade.exitTime
      ? { from: trade.entryTime, to: trade.exitTime }
      : null
  const caption = `${trade.symbol}${trade.exchange ? ` · ${trade.exchange}` : ''}`
  const statusText = (pane: PaneStatus) =>
    pane === 'error' ? t('day.error') : pane === 'empty' ? t('day.noData') : t('day.loading')

  return (
    <section className="bt-results bt-drill">
      <header className="bt-results-head glass">
        <button type="button" className="btn sm" onClick={onBack}>
          {t('bt.batch.drillBack')}
        </button>
        <div className="bt-results-title">
          <b>
            {t('bt.batch.drillTitle', {
              n: trade.ordinal,
              symbol: trade.symbol,
              side: trade.side === 'long' ? 'LONG' : 'SHORT',
            })}
          </b>
          <small>
            {formatUtcTime(trade.entryTime, locale)} → {formatUtcTime(trade.exitTime, locale)} ·{' '}
            {t('bt.breakdown.entry')}: {formatPrice(trade.entryPrice, locale)} ·{' '}
            {t('bt.breakdown.exit')}: {formatPrice(trade.exitPrice, locale)} ·{' '}
            <span className={trade.pnlPct >= 0 ? 'pos' : 'neg'}>
              {formatPercent(trade.pnlPct, locale)}
            </span>
          </small>
        </div>
      </header>

      <div className="day-mode bt-drill-charts">
        <div className={`day-charts${expanded ? ` max-${expanded}` : ''}`}>
          {PANES.map((item) => {
            const view: ChartView = {
              key: `${item.key}:${quotes[item.key].length}:${quotes[item.key][0]?.datetime ?? ''}`,
              kind: 'fit',
            }
            return (
              <ErrorBoundary
                key={item.key}
                resetKey={`${item.key}:${trade.key}`}
                className={`pane glass pane-${item.pane}`}
              >
                <PriceChart
                  pane={item.pane}
                  badge={item.badge}
                  title={t(item.titleKey)}
                  caption={item.key === 'minute' ? formatUtcTime(trade.entryTime, locale) : caption}
                  quotes={quotes[item.key]}
                  graphSeries={series}
                  priorLevels={null}
                  sharedLevels={[]}
                  drawings={levels}
                  tool="cursor"
                  band={band}
                  view={view}
                  precision={precision}
                  expanded={expanded === item.pane}
                  status={status[item.key]}
                  statusText={statusText(status[item.key])}
                  onToggleExpand={() =>
                    setExpanded((current) => (current === item.pane ? null : item.pane))
                  }
                  onAddLevel={() => undefined}
                  onAddSegment={() => undefined}
                  onErase={() => undefined}
                  onHover={() => undefined}
                />
              </ErrorBoundary>
            )
          })}
        </div>
      </div>
    </section>
  )
}
