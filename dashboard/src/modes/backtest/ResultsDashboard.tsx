import { useEffect, useMemo, useState } from 'react'
import {
  fetchIndicatorDefinitions,
  fetchIndicatorSeries,
  type IndicatorDefinition,
  type IndicatorSeriesResult,
} from '@/api/indicators'
import type { Quote } from '@/api/quotes'
import type {
  BacktestEvent,
  BacktestResult,
  BacktestTrade,
  EventFilterState,
  EventsPage,
  TradeFilterState,
  TradeSortKey,
} from '@/api/backtest'
import { instrumentCapabilities } from '@/api/symbolCatalog'
import { useI18n } from '@/i18n/I18nContext'
import { useSettings } from '@/settings/SettingsContext'
import {
  clampSeriesFrom,
  mergeSeries,
  selectionRequests,
  type GraphSeriesRender,
} from '@/modes/day/graphIndicators'
import type { TranslationKey } from '@/i18n/translations'
import { EquityChart, MonthlyHeatmap, PnlHistogram, WaveChart } from './BacktestCharts'
import { ActionLogPanel } from './ActionLogPanel'
import { formatBars, formatNumber, formatPercent, formatPrice, formatRatio, formatUtcTime } from './backtestFormat'
import {
  filterTrades,
  intervalForTimeframe,
  sortTrades,
  type QuoteWindowNotice,
} from './backtestResult'

type KpiKind = 'money' | 'pct' | 'ratio' | 'int' | 'days'

const KPI_TILES: Array<{ code: string; kind: KpiKind }> = [
  { code: 'NET_PROFIT', kind: 'money' },
  { code: 'RETURN_PCT', kind: 'pct' },
  { code: 'BUY_HOLD_RETURN_PCT', kind: 'pct' },
  { code: 'CAGR', kind: 'pct' },
  { code: 'CALMAR', kind: 'ratio' },
  { code: 'MAX_DRAWDOWN_PCT', kind: 'pct' },
  { code: 'MAX_DRAWDOWN_MONEY', kind: 'money' },
  { code: 'MAX_DRAWDOWN_DAYS', kind: 'days' },
  { code: 'SHARPE', kind: 'ratio' },
  { code: 'SORTINO', kind: 'ratio' },
  { code: 'PROFIT_FACTOR', kind: 'ratio' },
  { code: 'PAYOFF', kind: 'ratio' },
  { code: 'WIN_RATE', kind: 'pct' },
  { code: 'TRADE_COUNT', kind: 'int' },
  { code: 'LONG_COUNT', kind: 'int' },
  { code: 'SHORT_COUNT', kind: 'int' },
  { code: 'AVG_TRADE_PCT', kind: 'pct' },
  { code: 'AVG_BARS', kind: 'int' },
  { code: 'EXPOSURE_PCT', kind: 'pct' },
]

const TRADE_FILTERS: Array<{ id: 'all' | 'long' | 'short' | 'win' | 'loss'; labelKey: TranslationKey }> = [
  { id: 'all', labelKey: 'bt.filter.all' },
  { id: 'long', labelKey: 'bt.filter.long' },
  { id: 'short', labelKey: 'bt.filter.short' },
  { id: 'win', labelKey: 'bt.filter.win' },
  { id: 'loss', labelKey: 'bt.filter.loss' },
]

function indicatorErrorText(error: unknown): string {
  if (typeof error === 'object' && error && 'response' in error) {
    const detail = (error as { response?: { data?: { detail?: unknown } } }).response?.data?.detail
    if (typeof detail === 'string') return detail
  }
  return error instanceof Error ? error.message : String(error)
}

interface ResultsDashboardProps {
  result: BacktestResult
  quotes: Quote[]
  quotesNotice: QuoteWindowNotice | null
  eventsPage: EventsPage
  eventFilter: EventFilterState
  onEventFilterChange: (patch: Partial<EventFilterState>) => void
  loadingMoreEvents: boolean
  onLoadMoreEvents: () => void
  onSelectEvent: (event: BacktestEvent) => void
  selectedEventOrdinal: number | null
  focusTime: string | null
  selectedTradeOrdinal: number | null
  onSelectTrade: (ordinal: number | null) => void
  onOpenTrade: (trade: BacktestTrade) => void
  onExportCsv: () => void
  onRunLive: () => void
  symbolActive: boolean
}

export function ResultsDashboard({
  result,
  quotes,
  quotesNotice,
  eventsPage,
  eventFilter,
  onEventFilterChange,
  loadingMoreEvents,
  onLoadMoreEvents,
  onSelectEvent,
  selectedEventOrdinal,
  focusTime,
  selectedTradeOrdinal,
  onSelectTrade,
  onOpenTrade,
  onExportCsv,
  onRunLive,
  symbolActive,
}: ResultsDashboardProps) {
  const { t, locale } = useI18n()
  const { settings } = useSettings()
  const capabilities = instrumentCapabilities(symbolActive)
  const run = result.run
  const [definitions, setDefinitions] = useState<IndicatorDefinition[]>([])
  const [graphSeries, setGraphSeries] = useState<GraphSeriesRender[]>([])
  const [graphError, setGraphError] = useState('')
  const [filter, setFilter] = useState<TradeFilterState>({ side: 'all', result: 'all' })
  const [sortKey, setSortKey] = useState<TradeSortKey>('ordinal')
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('asc')

  const visibleTrades = useMemo(
    () => sortTrades(filterTrades(result.trades, filter), sortKey, sortDir),
    [result.trades, filter, sortKey, sortDir],
  )

  useEffect(() => {
    let cancelled = false
    fetchIndicatorDefinitions()
      .then((list) => {
        if (!cancelled) setDefinitions(list)
      })
      .catch(() => undefined)
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    const selections = settings.graphIndicators
    const requests = selectionRequests(
      selections.filter(
        (entry) =>
          entry.visible && definitions.some((definition) => definition.code === entry.code),
      ),
    )
    if (!quotes.length || !requests.length || !definitions.length) {
      setGraphSeries([])
      setGraphError('')
      return
    }
    const systemCodes = new Set(
      definitions
        .filter((definition) => definition.kind === 'system')
        .map((definition) => definition.code),
    )
    const base = {
      symbol: run.symbol,
      exchange: run.exchange || undefined,
      interval: intervalForTimeframe(run.timeframe),
      date_from: clampSeriesFrom(quotes[0].datetime, quotes[quotes.length - 1].datetime),
      date_to: quotes[quotes.length - 1].datetime,
    }
    const results: IndicatorSeriesResult[] = []
    let error = ''
    let cancelled = false
    const load = async () => {
      const systemRequests = requests.filter((entry) => systemCodes.has(entry.code))
      const userRequests = requests.filter((entry) => !systemCodes.has(entry.code))
      const [systemOutcome, userOutcome] = await Promise.allSettled([
        systemRequests.length
          ? fetchIndicatorSeries({ ...base, indicators: systemRequests })
          : Promise.resolve(null),
        userRequests.length
          ? fetchIndicatorSeries({ ...base, indicators: userRequests })
          : Promise.resolve(null),
      ])
      for (const outcome of [systemOutcome, userOutcome]) {
        if (outcome.status === 'fulfilled') {
          if (outcome.value) results.push(...outcome.value.indicators)
        } else {
          error = indicatorErrorText(outcome.reason)
        }
      }
      if (cancelled) return
      setGraphSeries(mergeSeries(selections, definitions, results))
      setGraphError(error)
    }
    void load()
    return () => {
      cancelled = true
    }
  }, [quotes, definitions, settings.graphIndicators, run.symbol, run.exchange, run.timeframe])

  const toggleSort = (key: TradeSortKey) => {
    if (sortKey === key) {
      setSortDir((current) => (current === 'asc' ? 'desc' : 'asc'))
    } else {
      setSortKey(key)
      setSortDir('asc')
    }
  }

  const applyTradeFilter = (id: 'all' | 'long' | 'short' | 'win' | 'loss') => {
    if (id === 'long' || id === 'short') {
      setFilter((current) => ({ ...current, side: id }))
    } else if (id === 'win' || id === 'loss') {
      setFilter((current) => ({ ...current, result: id }))
    } else {
      setFilter({ side: 'all', result: 'all' })
    }
  }

  const renderKpi = (code: string, kind: KpiKind): string => {
    const value = result.kpis[code] ?? null
    if (value === null || !Number.isFinite(value)) return '—'
    if (kind === 'money') return formatNumber(value, locale, 0)
    if (kind === 'ratio') return formatRatio(value, 2)
    if (kind === 'int') return formatNumber(value, locale, 0)
    if (kind === 'days') return formatBars(value)
    return formatPercent(value, locale, 2)
  }

  return (
    <section className="bt-results">
      <header className="bt-results-head glass">
        <div className="bt-results-title">
          <b>
            {run.strategyName || run.versionHash.slice(0, 12)} · {run.symbol} · {run.timeframe}
          </b>
          <small>
            {run.dateFrom} — {run.dateTo} · {t('bt.results.version')}: {run.versionHash.slice(0, 12)} ·{' '}
            {t('bt.kpi.trades')}: {result.trades.length}
            {run.exchange ? ` · ${run.exchange}` : ''}
            {!symbolActive ? ` · ${t('bt.inactive')}` : ''}
          </small>
        </div>
        <div className="bt-results-actions">
          <button type="button" className="btn" onClick={onExportCsv}>
            CSV
          </button>
          <span
            className="bt-live-wrap"
            title={capabilities.live ? t('bt.runLiveHint') : t('symbol.inactiveHint')}
          >
            <button type="button" className="btn" disabled={!capabilities.live} onClick={onRunLive}>
              {t('bt.runLive')}
            </button>
          </span>
        </div>
      </header>

      <div className="bt-kpis">
        {KPI_TILES.map((tile) => {
          const value = result.kpis[tile.code] ?? null
          const isDrawdown = tile.code.startsWith('MAX_DRAWDOWN')
          const className =
            value === null || isDrawdown ? (isDrawdown ? 'v neg' : 'v') : value >= 0 ? 'v pos' : 'v neg'
          return (
            <div className="glass bt-kpi" key={tile.code}>
              <small>{t(`bt.kpi.${tile.code}` as TranslationKey)}</small>
              <div className={className}>{renderKpi(tile.code, tile.kind)}</div>
            </div>
          )
        })}
      </div>

      <div className="bt-charts">
        <div className="glass bt-card bt-card-wide">
          <div className="bt-card-head">
            <span className="bt-card-title">{t('bt.chart.equity')}</span>
            <span className="bt-card-sub">{t('bt.chart.equitySub')}</span>
          </div>
          <div className="bt-card-body bt-card-body-lg">
            <EquityChart equity={result.equity} />
          </div>
        </div>

        <div className="glass bt-card bt-card-wide">
          <div className="bt-card-head">
            <span className="bt-card-title">{t('bt.chart.waves')}</span>
            <span className="bt-card-sub">{t('bt.chart.wavesSub')}</span>
          </div>
          <div className="bt-card-body bt-card-body-lg">
            {quotesNotice ? (
              <p className="bt-note" role="status">
                {quotesNotice.kind === 'clipped'
                  ? t('bt.chart.quotesClipped', {
                      from: quotesNotice.from.slice(0, 16).replace('T', ' '),
                      limit: quotesNotice.limit,
                    })
                  : t('bt.chart.quotesFailed', { reason: quotesNotice.reason })}
              </p>
            ) : null}
            {graphError ? <div className="bt-note">{graphError}</div> : null}
            <WaveChart
              quotes={quotes}
              segments={result.waveSegments}
              markers={result.markers}
              trades={result.trades}
              graphSeries={graphSeries}
              waveTruncated={result.waveSegmentsTruncated}
              markerTruncated={result.markersTruncated}
              focusTime={focusTime}
              selectedTradeOrdinal={selectedTradeOrdinal}
              onSelectTrade={onSelectTrade}
            />
          </div>
        </div>

        <ActionLogPanel
          events={eventsPage.items}
          total={eventsPage.total}
          filter={eventFilter}
          onFilterChange={onEventFilterChange}
          loadingMore={loadingMoreEvents}
          hasMore={eventsPage.nextCursor !== null}
          onLoadMore={onLoadMoreEvents}
          onSelectEvent={onSelectEvent}
          selectedOrdinal={selectedEventOrdinal}
        />

        <div className="glass bt-card">
          <div className="bt-card-head">
            <span className="bt-card-title">{t('bt.chart.monthly')}</span>
          </div>
          <div className="bt-card-body">
            <MonthlyHeatmap months={result.monthlyReturns} />
          </div>
        </div>

        <div className="glass bt-card">
          <div className="bt-card-head">
            <span className="bt-card-title">{t('bt.chart.distribution')}</span>
            <span className="bt-card-sub">{t('bt.chart.distributionSub')}</span>
          </div>
          <div className="bt-card-body">
            <PnlHistogram
              buckets={result.pnlHistogram}
              average={result.kpis.AVG_TRADE_PCT ?? 0}
            />
          </div>
        </div>
      </div>

      <div className="glass bt-card">
        <div className="bt-card-head">
          <span className="bt-card-title">{t('bt.trades.title')}</span>
          <span className="bt-card-sub">
            {t('bt.trades.count', { shown: visibleTrades.length, total: result.trades.length })}
          </span>
          <div className="grow" />
          <div className="segmented" role="group" aria-label={t('bt.trades.title')}>
            {TRADE_FILTERS.map((item) => (
              <button
                key={item.id}
                type="button"
                className={
                  filter.side === item.id || filter.result === item.id ? 'is-active' : undefined
                }
                aria-pressed={filter.side === item.id || filter.result === item.id}
                onClick={() => applyTradeFilter(item.id)}
              >
                {t(item.labelKey)}
              </button>
            ))}
          </div>
        </div>
        {visibleTrades.length ? (
          <div className="bt-table-wrap">
            <table className="bt-table">
              <thead>
                <tr>
                  <th onClick={() => toggleSort('ordinal')}>{t('bt.table.n')}</th>
                  <th>{t('bt.table.symbol')}</th>
                  <th>{t('bt.table.side')}</th>
                  <th onClick={() => toggleSort('entryTime')}>{t('bt.table.entry')}</th>
                  <th>{t('bt.table.entryPrice')}</th>
                  <th onClick={() => toggleSort('exitTime')}>{t('bt.table.exit')}</th>
                  <th>{t('bt.table.exitPrice')}</th>
                  <th onClick={() => toggleSort('pnlPct')}>{t('bt.table.pnl')}</th>
                  <th onClick={() => toggleSort('bars')}>{t('bt.table.bars')}</th>
                </tr>
              </thead>
              <tbody>
                {visibleTrades.map((trade) => (
                  <tr
                    key={trade.ordinal}
                    className={trade.ordinal === selectedTradeOrdinal ? 'is-selected' : undefined}
                    onClick={() => onOpenTrade(trade)}
                  >
                    <td>{trade.ordinal}</td>
                    <td>{trade.symbol || run.symbol}</td>
                    <td>
                      <span className={`bt-side ${trade.side}`}>
                        {trade.side === 'long' ? 'LONG' : 'SHORT'}
                      </span>
                    </td>
                    <td className="tnum">{formatUtcTime(trade.entryTime, locale)}</td>
                    <td className="tnum">{formatPrice(trade.entryPrice, locale)}</td>
                    <td className="tnum">{formatUtcTime(trade.exitTime, locale)}</td>
                    <td className="tnum">{formatPrice(trade.exitPrice, locale)}</td>
                    <td className={`tnum ${trade.pnlPct >= 0 ? 'pos' : 'neg'}`}>
                      {formatPercent(trade.pnlPct, locale)}
                    </td>
                    <td className="tnum">{formatBars(trade.bars)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="bt-note bt-log-empty">{t('bt.state.noTrades')}</p>
        )}
      </div>
    </section>
  )
}
