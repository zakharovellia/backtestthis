import { useEffect, useMemo, useState } from 'react'
import {
  fetchIndicatorDefinitions,
  fetchIndicatorSeries,
  type IndicatorDefinition,
  type IndicatorSeriesResult,
} from '@/api/indicators'
import { fetchStrategyIndicators, type StrategyIndicator } from '@/api/strategies'
import type { Quote } from '@/api/quotes'
import type {
  BacktestEvent,
  BacktestResult,
  BacktestSignal,
  EventFilterState,
  EventsPage,
  SignalFilterState,
  SignalSortKey,
} from '@/api/backtest'
import { instrumentCapabilities } from '@/api/symbolCatalog'
import { ChartIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import {
  clampSeriesFrom,
  mergeSeries,
  selectionRequests,
  type GraphSeriesRender,
} from '@/modes/day/graphIndicators'
import type { TranslationKey } from '@/i18n/translations'
import { EquityChart, MonthlyHeatmap, PnlHistogram, WaveChart } from './BacktestCharts'
import { ActionLogPanel } from './ActionLogPanel'
import {
  formatBars,
  formatNumber,
  formatPercent,
  formatPrice,
  formatRatio,
  formatSignedNumber,
  formatUtcTime,
} from './backtestFormat'
import {
  filterSignals,
  isClosingSignal,
  parseWaveSegments,
  selectBacktestStrategyIndicators,
  sortSignals,
  type QuoteWindowNotice,
} from './backtestResult'

type KpiKind = 'money' | 'pct' | 'ratio' | 'int' | 'days'

interface SecondaryMetric {
  code: string
  kind: KpiKind
}

const SECONDARY_GROUPS: Array<{ id: string; title: TranslationKey; items: SecondaryMetric[] }> = [
  {
    id: 'performance',
    title: 'bt.kpi.group.performance',
    items: [
      { code: 'BUY_HOLD_RETURN_PCT', kind: 'pct' },
      { code: 'CAGR', kind: 'pct' },
      { code: 'CALMAR', kind: 'ratio' },
    ],
  },
  {
    id: 'risk',
    title: 'bt.kpi.group.risk',
    items: [
      { code: 'RECOVERY_FACTOR', kind: 'ratio' },
      { code: 'TOTAL_COMMISSION', kind: 'money' },
      { code: 'EXPOSURE_PCT', kind: 'pct' },
    ],
  },
  {
    id: 'trades',
    title: 'bt.kpi.group.trades',
    items: [
      { code: 'PAYOFF', kind: 'ratio' },
      { code: 'SIGNAL_COUNT', kind: 'int' },
    ],
  },
]

const SIGNAL_FILTERS: Array<{ id: 'all' | 'buy' | 'sell' | 'win' | 'loss'; labelKey: TranslationKey }> = [
  { id: 'all', labelKey: 'bt.filter.all' },
  { id: 'buy', labelKey: 'bt.filter.buy' as TranslationKey },
  { id: 'sell', labelKey: 'bt.filter.sell' as TranslationKey },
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
  indicatorOverrides?: Record<string, Record<string, unknown>>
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
  selectedSignalOrdinal: number | null
  onSelectSignal: (ordinal: number | null) => void
  onOpenSignal: (signal: BacktestSignal) => void
  onExportCsv: () => void
  onRunLive: () => void
  symbolActive: boolean
}

export function ResultsDashboard({
  result,
  indicatorOverrides,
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
  selectedSignalOrdinal,
  onSelectSignal,
  onOpenSignal,
  onExportCsv,
  onRunLive,
  symbolActive,
}: ResultsDashboardProps) {
  const { t, locale } = useI18n()
  const capabilities = instrumentCapabilities(symbolActive)
  const run = result.run
  const [definitions, setDefinitions] = useState<IndicatorDefinition[]>([])
  const [strategyInds, setStrategyInds] = useState<StrategyIndicator[]>([])
  const [graphSeries, setGraphSeries] = useState<GraphSeriesRender[]>([])
  const [graphError, setGraphError] = useState('')
  const [filter, setFilter] = useState<SignalFilterState>({ side: 'all', result: 'all' })
  const [sortKey, setSortKey] = useState<SignalSortKey>('ordinal')
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('asc')

  const visibleSignals = useMemo(
    () => sortSignals(filterSignals(result.signals, filter), sortKey, sortDir),
    [result.signals, filter, sortKey, sortDir],
  )
  const effectiveWaveSegments = useMemo(() => {
    if (result.waveSegments.length) return result.waveSegments
    return graphSeries.flatMap((render) =>
      render.segments.length ? parseWaveSegments(render.segments) : [],
    )
  }, [result.waveSegments, graphSeries])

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
    if (!run.versionHash) {
      setStrategyInds([])
      return
    }
    let cancelled = false
    fetchStrategyIndicators(run.versionHash)
      .then((list) => {
        if (!cancelled) setStrategyInds(list)
      })
      .catch(() => {
        if (!cancelled) setStrategyInds([])
      })
    return () => {
      cancelled = true
    }
  }, [run.versionHash])

  useEffect(() => {
    const selections = selectBacktestStrategyIndicators(
      strategyInds,
      indicatorOverrides ?? {},
      definitions,
    )
    const requests = selectionRequests(selections)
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
    const tfByInstance = new Map(
      selections.map((s) => [s.instanceId, s.timeframe === '1D' ? '1D' : s.timeframe === '1h' ? '1h' : '1min']),
    )
    const from = clampSeriesFrom(quotes[0].datetime, quotes[quotes.length - 1].datetime)
    const to = quotes[quotes.length - 1].datetime
    const results: IndicatorSeriesResult[] = []
    let error = ''
    let cancelled = false
    const load = async () => {
      const grouped = new Map<string, typeof requests>()
      for (const req of requests) {
        const iv = tfByInstance.get(req.instance_id) ?? '1min'
        const bucket = `${systemCodes.has(req.code) ? 'sys' : 'usr'}:${iv}`
        const list = grouped.get(bucket) ?? []
        list.push(req)
        grouped.set(bucket, list)
      }
      const outcomes = await Promise.allSettled(
        [...grouped.entries()].map(([bucket, items]) => {
          const interval = bucket.split(':')[1] || '1min'
          return fetchIndicatorSeries({
            symbol: run.symbol,
            exchange: run.exchange || undefined,
            interval,
            date_from: from,
            date_to: to,
            indicators: items,
          })
        }),
      )
      for (const outcome of outcomes) {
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
  }, [quotes, definitions, strategyInds, run.symbol, run.exchange, indicatorOverrides])

  const toggleSort = (key: SignalSortKey) => {
    if (sortKey === key) {
      setSortDir((current) => (current === 'asc' ? 'desc' : 'asc'))
    } else {
      setSortKey(key)
      setSortDir('asc')
    }
  }

  const applyFilter = (id: 'all' | 'buy' | 'sell' | 'win' | 'loss') => {
    if (id === 'buy' || id === 'sell') {
      setFilter((current) => ({ ...current, side: current.side === id ? 'all' : id }))
    } else if (id === 'win' || id === 'loss') {
      setFilter((current) => ({ ...current, result: current.result === id ? 'all' : id }))
    } else {
      setFilter({ side: 'all', result: 'all' })
    }
  }

  const isFilterActive = (id: 'all' | 'buy' | 'sell' | 'win' | 'loss'): boolean =>
    id === 'all'
      ? filter.side === 'all' && filter.result === 'all'
      : filter.side === id || filter.result === id

  const ariaSortOf = (key: SignalSortKey): 'ascending' | 'descending' | 'none' =>
    sortKey === key ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'

  const renderKpi = (code: string, kind: KpiKind): string => {
    const value = result.kpis[code] ?? null
    if (value === null || !Number.isFinite(value)) return '—'
    if (kind === 'money') return formatNumber(value, locale, 0)
    if (kind === 'ratio') return formatRatio(value, 2)
    if (kind === 'int') return formatNumber(value, locale, 0)
    if (kind === 'days') return formatBars(value)
    return formatPercent(value, locale, 2)
  }

  const netProfit = result.kpis.NET_PROFIT ?? null
  const returnPct = result.kpis.RETURN_PCT ?? null
  const maxDdMoney = result.kpis.MAX_DRAWDOWN_MONEY ?? null
  const maxDdDays = result.kpis.MAX_DRAWDOWN_DAYS ?? null
  const winRate = result.kpis.WIN_RATE ?? null
  const tradeCount = result.kpis.TRADE_COUNT ?? null
  const longCount = result.kpis.LONG_COUNT ?? null
  const shortCount = result.kpis.SHORT_COUNT ?? null
  const toneOf = (value: number | null): string =>
    value === null ? '' : value >= 0 ? 'pos' : 'neg'
  const netTone = toneOf(netProfit) ? ` ${toneOf(netProfit)}` : ''

  return (
    <section className="bt-results">
      <header className="bt-results-head glass">
        <span className="bt-page-ico is-compact" aria-hidden="true">
          <ChartIcon size={18} />
        </span>
        <div className="bt-results-title">
          <b>
            {run.strategyName || run.versionHash.slice(0, 12)} · {run.symbol}
          </b>
          <small>
            {run.dateFrom} — {run.dateTo} · {t('bt.results.version')}: {run.versionHash.slice(0, 12)} ·{' '}
            {t('bt.trades.title')}: {result.signals.length}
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

      <div className="bt-hero">
        <div className={`glass bt-kpi bt-kpi-hero${netTone}`}>
          <small>{t('bt.kpi.NET_PROFIT' as TranslationKey)}</small>
          <div className="v">{renderKpi('NET_PROFIT', 'money')}</div>
          <div className="s">
            <span className={toneOf(returnPct)}>{formatPercent(returnPct, locale, 2)}</span>{' '}
            {t('bt.kpi.toCapital')}
          </div>
        </div>
        <div className="glass bt-kpi bt-kpi-hero is-drawdown">
          <small>{t('bt.kpi.MAX_DRAWDOWN_PCT' as TranslationKey)}</small>
          <div className="v">{renderKpi('MAX_DRAWDOWN_PCT', 'pct')}</div>
          <div className="s">
            {maxDdMoney === null ? '—' : formatNumber(maxDdMoney, locale, 0)}
            {maxDdDays !== null ? ` · ${t('bt.kpi.duration', { days: formatBars(maxDdDays) })}` : ''}
          </div>
        </div>
        <div className="glass bt-kpi bt-kpi-hero">
          <small>{t('bt.kpi.WIN_RATE' as TranslationKey)}</small>
          <div className="v">{formatPercent(winRate, locale, 1, false)}</div>
          <div className="s">
            {tradeCount === null
              ? '—'
              : `${t('bt.kpi.trades')}: ${formatNumber(tradeCount, locale, 0)}`}
            {longCount !== null && shortCount !== null
              ? ` · ${t('bt.kpi.longShort', {
                  longs: formatNumber(longCount, locale, 0),
                  shorts: formatNumber(shortCount, locale, 0),
                })}`
              : ''}
          </div>
        </div>
        <div className="glass bt-kpi bt-kpi-hero">
          <small>{t('bt.kpi.PROFIT_FACTOR' as TranslationKey)}</small>
          <div className="v">{renderKpi('PROFIT_FACTOR', 'ratio')}</div>
          <div className="s">
            {t('bt.kpi.PAYOFF')}: {renderKpi('PAYOFF', 'ratio')}
          </div>
        </div>
      </div>

      <div className="glass bt-metrics">
        {SECONDARY_GROUPS.map((group) => (
          <section className="bt-metric-group" key={group.id}>
            <h4>{t(group.title)}</h4>
            <dl>
              {group.items.map((item) => {
                const value = result.kpis[item.code] ?? null
                const tone =
                  item.kind === 'ratio' ||
                  item.kind === 'int' ||
                  item.code === 'TOTAL_COMMISSION' ||
                  item.code === 'EXPOSURE_PCT'
                    ? ''
                    : value === null
                      ? ''
                      : value >= 0
                        ? 'pos'
                        : 'neg'
                return (
                  <div className="bt-metric" key={item.code}>
                    <dt>{t(`bt.kpi.${item.code}` as TranslationKey)}</dt>
                    <dd className={tone}>{renderKpi(item.code, item.kind)}</dd>
                  </div>
                )
              })}
            </dl>
          </section>
        ))}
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
              segments={effectiveWaveSegments}
              markers={result.markers}
              signals={result.signals}
              graphSeries={graphSeries}
              waveTruncated={result.waveSegmentsTruncated}
              markerTruncated={result.markersTruncated}
              focusTime={focusTime}
              selectedSignalOrdinal={selectedSignalOrdinal}
              onSelectSignal={onSelectSignal}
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
            <PnlHistogram buckets={result.pnlHistogram} />
          </div>
        </div>
      </div>

      <div className="glass bt-card">
        <div className="bt-card-head">
          <span className="bt-card-title">
            {t('bt.trades.title')} ({result.signals.length})
          </span>
          <div className="grow" />
          <div className="segmented" role="group" aria-label={t('bt.trades.title')}>
            {SIGNAL_FILTERS.map((item) => {
              const active = isFilterActive(item.id)
              return (
                <button
                  key={item.id}
                  type="button"
                  className={active ? 'is-active' : undefined}
                  aria-pressed={active}
                  onClick={() => applyFilter(item.id)}
                >
                  {t(item.labelKey)}
                </button>
              )
            })}
          </div>
        </div>
        {visibleSignals.length ? (
          <div className="bt-table-wrap">
            <table className="bt-table" data-testid="signals-table">
              <thead>
                <tr>
                  <th aria-sort={ariaSortOf('ordinal')}>
                    <button
                      type="button"
                      className="bt-th-sort"
                      onClick={() => toggleSort('ordinal')}
                    >
                      {t('bt.table.n')}
                    </button>
                  </th>
                  <th aria-sort={ariaSortOf('time')}>
                    <button
                      type="button"
                      className="bt-th-sort"
                      onClick={() => toggleSort('time')}
                    >
                      {t('bt.table.time' as TranslationKey)}
                    </button>
                  </th>
                  <th>{t('bt.table.side')}</th>
                  <th>{t('bt.table.action' as TranslationKey)}</th>
                  <th aria-sort={ariaSortOf('qty')}>
                    <button
                      type="button"
                      className="bt-th-sort"
                      onClick={() => toggleSort('qty')}
                    >
                      {t('bt.table.qty' as TranslationKey)}
                    </button>
                  </th>
                  <th aria-sort={ariaSortOf('price')}>
                    <button
                      type="button"
                      className="bt-th-sort"
                      onClick={() => toggleSort('price')}
                    >
                      {t('bt.table.price' as TranslationKey)}
                    </button>
                  </th>
                  <th>{t('bt.table.position' as TranslationKey)}</th>
                  <th>{t('bt.table.slTp' as TranslationKey)}</th>
                  <th>{t('bt.table.commission' as TranslationKey)}</th>
                  <th aria-sort={ariaSortOf('realizedPnl')}>
                    <button
                      type="button"
                      className="bt-th-sort"
                      onClick={() => toggleSort('realizedPnl')}
                    >
                      {t('bt.table.pnl')}
                    </button>
                  </th>
                  <th>{t('bt.table.reason' as TranslationKey)}</th>
                </tr>
              </thead>
              <tbody>
                {visibleSignals.map((sig) => {
                  const closing = isClosingSignal(sig)
                  const posLabel =
                    sig.positionSide === 'flat' || sig.positionQty <= 0
                      ? 'FLAT'
                      : `${sig.positionSide.toUpperCase()} ${formatNumber(sig.positionQty, locale, 2)} @ ${formatPrice(sig.avgPrice, locale)}`
                  const slTpLabel =
                    sig.stopLoss !== null || sig.takeProfit !== null
                      ? `${sig.stopLoss !== null ? formatPrice(sig.stopLoss, locale) : '—'} / ${sig.takeProfit !== null ? formatPrice(sig.takeProfit, locale) : '—'}`
                      : '—'
                  return (
                    <tr
                      key={sig.ordinal}
                      className={sig.ordinal === selectedSignalOrdinal ? 'is-selected' : undefined}
                      onClick={() => onOpenSignal(sig)}
                    >
                      <td className="tnum">{sig.ordinal}</td>
                      <td className="tnum">{formatUtcTime(sig.time, locale)}</td>
                      <td>
                        <span className={`bt-side ${sig.side === 'buy' ? 'long' : 'short'}`}>
                          {sig.side === 'buy' ? 'BUY' : 'SELL'}
                        </span>
                      </td>
                      <td>{t(`bt.signal.${sig.action}` as TranslationKey)}</td>
                      <td className="tnum">{formatNumber(sig.qty, locale, 2)}</td>
                      <td className="tnum">{formatPrice(sig.price, locale)}</td>
                      <td className="tnum">{posLabel}</td>
                      <td className="tnum">{slTpLabel}</td>
                      <td className="tnum">{formatNumber(sig.commission, locale, 2)}</td>
                      <td
                        className={`tnum ${
                          !closing ? '' : sig.realizedPnl >= 0 ? 'pos' : 'neg'
                        }`}
                      >
                        {closing
                          ? `${formatSignedNumber(sig.realizedPnl, locale, 2)} (${formatPercent(sig.realizedPnlPct, locale, 2)})`
                          : '—'}
                      </td>
                      <td>{sig.reason || '—'}</td>
                    </tr>
                  )
                })}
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
