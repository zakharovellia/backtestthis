// Экран результатов батча: сводка по всем инструментам, средняя кривая капитала
// и объединённая таблица сигналов. Данные — существующие эндпоинты бэктеста:
// /api/FetchBacktestRuns для списка прогонов батча и /api/FetchBacktestResult
// по каждому завершённому прогону (с ограничением параллелизма на клиенте).
import { useEffect, useMemo, useRef, useState } from 'react'
import { fetchBacktestResult, type BacktestResult, type BacktestRunSummary } from '@/api/backtest'
import { apiErrorMessage } from '@/api/client'
import { ChartIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { EquityChart } from './BacktestCharts'
import {
  formatNumber,
  formatPercent,
  formatPrice,
  formatRatio,
  formatSignedNumber,
  formatUtcTime,
} from './backtestFormat'
import { isClosingSignal, signalsToCsv } from './backtestResult'
import {
  EMPTY_BATCH_FILTER,
  batchSignals,
  batchSymbols,
  filterBatchSignals,
  filteredBatchSummary,
  filteredEquity,
  isBatchFilterActive,
  mapLimit,
  sortBatchSignals,
  type BatchRunEntry,
  type BatchSignal,
  type BatchSignalFilter,
  type BatchSortKey,
} from './batchResult'
import { BatchTradeDrill } from './BatchTradeDrill'

/** Сколько результатов инструментов тянем одновременно. */
const LOAD_CONCURRENCY = 6
/** Пока батч не досчитан, обновляем список прогонов с этим интервалом. */
const REFRESH_MS = 4000
/** Сколько строк таблицы рисуем: на батче из 40 инструментов сигналов тысячи. */
const RENDER_LIMIT = 500

const SORT_LABELS: Record<BatchSortKey, TranslationKey> = {
  time: 'bt.table.time' as TranslationKey,
  symbol: 'bt.table.symbol',
  qty: 'bt.table.qty' as TranslationKey,
  price: 'bt.table.price' as TranslationKey,
  realizedPnl: 'bt.table.pnlAbs',
  realizedPnlPct: 'bt.table.pnl',
}

const SIDE_FILTERS: Array<{ id: BatchSignalFilter['side']; labelKey: TranslationKey }> = [
  { id: 'all', labelKey: 'bt.filter.all' },
  { id: 'buy', labelKey: 'bt.filter.buy' as TranslationKey },
  { id: 'sell', labelKey: 'bt.filter.sell' as TranslationKey },
]

const RESULT_FILTERS: Array<{ id: BatchSignalFilter['result']; labelKey: TranslationKey }> = [
  { id: 'all', labelKey: 'bt.filter.all' },
  { id: 'win', labelKey: 'bt.filter.win' },
  { id: 'loss', labelKey: 'bt.filter.loss' },
]

interface LoadedResult {
  result: BacktestResult | null
  error: string | null
}

interface BatchResultsDashboardProps {
  runs: BacktestRunSummary[]
  /** Результат открытого прогона, если уже загружен: повторно не запрашиваем. */
  seed: BacktestResult | null
  indicatorOverrides?: Record<string, Record<string, unknown>>
  refreshRuns: () => Promise<void>
}

/** Прогоны батча в порядке запуска (batch_ordinal), затем по инструменту. */
function orderedRuns(runs: BacktestRunSummary[]): BacktestRunSummary[] {
  return runs.slice().sort((a, b) => {
    const left = a.batchOrdinal ?? Number.MAX_SAFE_INTEGER
    const right = b.batchOrdinal ?? Number.MAX_SAFE_INTEGER
    if (left !== right) return left - right
    return a.symbol.localeCompare(b.symbol)
  })
}

export function BatchResultsDashboard({
  runs,
  seed,
  indicatorOverrides,
  refreshRuns,
}: BatchResultsDashboardProps) {
  const { t, locale } = useI18n()
  const [loaded, setLoaded] = useState<Record<string, LoadedResult>>(() =>
    seed ? { [seed.run.runId]: { result: seed, error: null } } : {},
  )
  const [filter, setFilter] = useState<BatchSignalFilter>(EMPTY_BATCH_FILTER)
  const [sortKey, setSortKey] = useState<BatchSortKey>('time')
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('desc')
  const [drill, setDrill] = useState<BatchSignal | null>(null)
  const inFlight = useRef(new Set<string>())
  const mountedRef = useRef(true)

  useEffect(() => {
    const scroller = document.querySelector<HTMLElement>('.bt-main-scroll')
    if (scroller?.scrollTo) scroller.scrollTo({ top: 0 })
    if (typeof window !== 'undefined' && typeof window.scrollTo === 'function') {
      try {
        window.scrollTo({ top: 0 })
      } catch {
        /* jsdom has no layout */
      }
    }
  }, [drill])

  const batchRuns = useMemo(() => orderedRuns(runs), [runs])
  const entries = useMemo<BatchRunEntry[]>(
    () =>
      batchRuns.map((run) => ({
        run,
        result: loaded[run.runId]?.result ?? null,
        error: loaded[run.runId]?.error ?? null,
      })),
    [batchRuns, loaded],
  )
  const doneRuns = useMemo(() => batchRuns.filter((run) => run.status === 'done'), [batchRuns])
  const pendingCount = batchRuns.filter(
    (run) => run.status === 'pending' || run.status === 'running',
  ).length
  const hasPending = pendingCount > 0

  useEffect(() => {
    if (!seed) return
    setLoaded((current) =>
      current[seed.run.runId]?.result
        ? current
        : { ...current, [seed.run.runId]: { result: seed, error: null } },
    )
  }, [seed])

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  useEffect(() => {
    const missing = doneRuns.filter((run) => !loaded[run.runId] && !inFlight.current.has(run.runId))
    if (!missing.length) return
    for (const run of missing) inFlight.current.add(run.runId)
    mapLimit(missing, LOAD_CONCURRENCY, async (run) => {
      try {
        return { runId: run.runId, result: await fetchBacktestResult(run.runId), error: null }
      } catch (error) {
        return { runId: run.runId, result: null, error: apiErrorMessage(error) }
      }
    })
      .then((outcomes) => {
        if (!mountedRef.current) return
        setLoaded((current) => {
          const next = { ...current }
          for (const outcome of outcomes) {
            next[outcome.runId] = { result: outcome.result, error: outcome.error }
          }
          return next
        })
      })
      .finally(() => {
        for (const run of missing) inFlight.current.delete(run.runId)
      })
  }, [doneRuns, loaded])

  useEffect(() => {
    if (!hasPending) return
    let active = true
    let timer = 0
    const tick = async () => {
      try {
        await refreshRuns()
      } finally {
        if (active) {
          timer = window.setTimeout(() => void tick(), REFRESH_MS)
        }
      }
    }
    timer = window.setTimeout(() => void tick(), REFRESH_MS)
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [hasPending, refreshRuns])

  const allSignals = useMemo(() => batchSignals(entries), [entries])
  const symbols = useMemo(() => batchSymbols(entries), [entries])
  const visibleSignals = useMemo(
    () => sortBatchSignals(filterBatchSignals(allSignals, filter), sortKey, sortDir),
    [allSignals, filter, sortKey, sortDir],
  )
  const filterActive = isBatchFilterActive(filter)
  const equity = useMemo(
    () => filteredEquity(entries, visibleSignals, filter),
    [entries, visibleSignals, filter],
  )
  const summary = useMemo(
    () => filteredBatchSummary(entries, visibleSignals, equity, filter),
    [entries, visibleSignals, equity, filter],
  )
  const failed = entries.filter((entry) => entry.error)
  const loadingResults = doneRuns.some((run) => !loaded[run.runId])

  const exportCsv = () => {
    if (!visibleSignals.length) return
    const blob = new Blob([signalsToCsv(visibleSignals)], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `backtest-${filter.symbol !== 'all' ? filter.symbol : batchRuns.length === 1 ? batchRuns[0].symbol : 'signals'}.csv`
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const toggleSort = (key: BatchSortKey) => {
    if (sortKey === key) {
      setSortDir((current) => (current === 'asc' ? 'desc' : 'asc'))
      return
    }
    setSortKey(key)
    setSortDir(key === 'time' ? 'desc' : 'asc')
  }

  const sortLabel = (key: BatchSortKey): string => {
    const label = t(SORT_LABELS[key])
    if (sortKey !== key) return label
    return `${label} ${sortDir === 'asc' ? '▲' : '▼'}`
  }

  const tone = (value: number | null) => (value === null ? 'v' : value >= 0 ? 'v pos' : 'v neg')
  const kpi = (code: string) => t(`bt.kpi.${code}` as TranslationKey)

  if (drill) {
    const drillIdx = visibleSignals.findIndex((item) => item.key === drill.key)
    const prevSignal = drillIdx > 0 ? visibleSignals[drillIdx - 1] : null
    const nextSignal =
      drillIdx >= 0 && drillIdx + 1 < visibleSignals.length ? visibleSignals[drillIdx + 1] : null
    return (
      <BatchTradeDrill
        signal={drill}
        versionHash={batchRuns[0]?.versionHash ?? null}
        runResult={loaded[drill.runId]?.result ?? null}
        indicatorOverrides={indicatorOverrides}
        onPrev={prevSignal ? () => setDrill(prevSignal) : undefined}
        onNext={nextSignal ? () => setDrill(nextSignal) : undefined}
        onBack={() => setDrill(null)}
      />
    )
  }

  const singleRun = batchRuns.length === 1 ? batchRuns[0] : null

  return (
    <section className="bt-results bt-batch">
      <header className="bt-results-head glass">
        <span className="bt-page-ico is-compact" aria-hidden="true">
          <ChartIcon size={18} />
        </span>
        <div className="bt-results-title">
          <b>
            {singleRun
              ? `${singleRun.strategyName || singleRun.versionHash.slice(0, 12)} · ${singleRun.symbol}`
              : t('bt.batch.title')}
          </b>
          <small>
            {singleRun
              ? `${singleRun.dateFrom} — ${singleRun.dateTo}`
              : `${batchRuns[0]?.strategyName || batchRuns[0]?.versionHash.slice(0, 12)} · ${t(
                  'bt.batch.status',
                  {
                    done: summary.doneCount,
                    pending: summary.pendingCount,
                    failed: summary.failedCount,
                    total: summary.instrumentCount,
                  },
                )}`}
          </small>
        </div>
        <div className="bt-results-actions">
          {filterActive ? (
            <span className="bt-filter-badge">{t('bt.batch.filteredBadge' as TranslationKey)}</span>
          ) : null}
          {visibleSignals.length ? (
            <button type="button" className="btn sm" onClick={exportCsv}>
              CSV
            </button>
          ) : null}
          {loadingResults ? <span className="bt-spinner" aria-hidden="true" /> : null}
        </div>
      </header>

      <div className="bt-kpis">
        <div className="glass bt-kpi">
          <small>{t('bt.batch.instruments')}</small>
          <div className="v">{formatNumber(summary.instrumentCount, locale, 0)}</div>
        </div>
        <div className="glass bt-kpi">
          <small>{t('bt.batch.totalPnl')}</small>
          <div className={tone(summary.totalPnl)}>
            {summary.totalPnl === null ? '—' : formatSignedNumber(summary.totalPnl, locale, 0)}
          </div>
        </div>
        <div className="glass bt-kpi">
          <small>{t('bt.batch.totalReturn' as TranslationKey)}</small>
          <div className={tone(summary.totalReturnPct)}>
            {formatPercent(summary.totalReturnPct, locale, 2)}
          </div>
        </div>
        <div className="glass bt-kpi">
          <small>{t('bt.batch.avgReturn')}</small>
          <div className={tone(summary.avgReturnPct)}>
            {formatPercent(summary.avgReturnPct, locale, 2)}
          </div>
        </div>
        <div className="glass bt-kpi">
          <small>{t('bt.trades.title')}</small>
          <div className="v">
            {summary.totalSignals === null ? '—' : formatNumber(summary.totalSignals, locale, 0)}
          </div>
          <div className="s">
            B {formatNumber(summary.buyCount, locale, 0)} · S{' '}
            {formatNumber(summary.sellCount, locale, 0)}
          </div>
        </div>
        <div className="glass bt-kpi">
          <small>{kpi('WIN_RATE')}</small>
          <div className="v">{formatPercent(summary.winRate, locale, 1, false)}</div>
        </div>
        <div className="glass bt-kpi">
          <small>{kpi('PROFIT_FACTOR')}</small>
          <div className="v">{formatRatio(summary.profitFactor, 2)}</div>
        </div>
        <div className="glass bt-kpi">
          <small>{kpi('MAX_DRAWDOWN_PCT')}</small>
          <div className="v neg">{formatPercent(summary.maxDrawdownPct, locale, 2, false)}</div>
        </div>
        <div className="glass bt-kpi">
          <small>{t('bt.batch.bestWorst')}</small>
          <div className="v bt-batch-best">
            {summary.bestSymbol ? (
              <span className="pos">
                {summary.bestSymbol} {formatPercent(summary.bestReturnPct, locale, 1)}
              </span>
            ) : (
              '—'
            )}
            <span className="bt-faint"> / </span>
            {summary.worstSymbol ? (
              <span className="neg">
                {summary.worstSymbol} {formatPercent(summary.worstReturnPct, locale, 1)}
              </span>
            ) : (
              '—'
            )}
          </div>
        </div>
      </div>

      {failed.length ? (
        <div className="bt-batch-error" role="alert">
          {failed.map((entry) => (
            <div key={entry.run.runId}>
              {entry.run.symbol}: {entry.error}
            </div>
          ))}
        </div>
      ) : null}

      <div className="glass bt-card bt-card-wide">
        <div className="bt-card-head">
          <span className="bt-card-title">{t('bt.batch.aggEquity')}</span>
          <span className="bt-card-sub">{t('bt.batch.aggEquitySub')}</span>
        </div>
        <div className="bt-card-body bt-card-body-lg">
          {equity.length ? (
            <EquityChart equity={equity} />
          ) : pendingCount || loadingResults ? (
            <p className="bt-note">{t('bt.batch.loading')}</p>
          ) : failed.length || summary.failedCount > 0 ? (
            <p className="bt-note" role="alert">
              {t('bt.error')}
            </p>
          ) : (
            <p className="bt-note">{t('bt.state.noTrades')}</p>
          )}
        </div>
      </div>

      <div className="glass bt-card">
        <div className="bt-card-head bt-batch-head">
          <span className="bt-card-title">{t('bt.batch.trades')}</span>
          <span className="bt-card-sub">
            {t('bt.trades.count', { shown: visibleSignals.length, total: allSignals.length })}
          </span>
          <div className="grow" />
          <div className="bt-batch-tools">
            <div className="segmented" role="group" aria-label={t('bt.batch.side')}>
              {SIDE_FILTERS.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  className={filter.side === item.id ? 'is-active' : undefined}
                  aria-pressed={filter.side === item.id}
                  onClick={() => setFilter((current) => ({ ...current, side: item.id }))}
                >
                  {t(item.labelKey)}
                </button>
              ))}
            </div>
            <div className="segmented" role="group" aria-label={t('bt.batch.result')}>
              {RESULT_FILTERS.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  className={filter.result === item.id ? 'is-active' : undefined}
                  aria-pressed={filter.result === item.id}
                  onClick={() => setFilter((current) => ({ ...current, result: item.id }))}
                >
                  {t(item.labelKey)}
                </button>
              ))}
            </div>
            <select
              className="select bt-batch-symbol"
              aria-label={t('bt.batch.symbol')}
              value={filter.symbol}
              onChange={(event) =>
                setFilter((current) => ({ ...current, symbol: event.target.value }))
              }
            >
              <option value="all">{t('bt.batch.symbolAll')}</option>
              {symbols.map((symbol) => (
                <option key={symbol} value={symbol}>
                  {symbol}
                </option>
              ))}
            </select>
            <input
              className="input bt-batch-date"
              type="date"
              aria-label={t('bt.batch.dateFrom' as TranslationKey)}
              title={t('bt.batch.dateFrom' as TranslationKey)}
              value={filter.dateFrom ?? ''}
              onChange={(event) =>
                setFilter((current) => ({ ...current, dateFrom: event.target.value }))
              }
            />
            <input
              className="input bt-batch-date"
              type="date"
              aria-label={t('bt.batch.dateTo' as TranslationKey)}
              title={t('bt.batch.dateTo' as TranslationKey)}
              value={filter.dateTo ?? ''}
              onChange={(event) =>
                setFilter((current) => ({ ...current, dateTo: event.target.value }))
              }
            />
            <input
              className="input bt-batch-search"
              type="search"
              placeholder={t('bt.batch.search')}
              aria-label={t('bt.batch.search')}
              value={filter.query}
              onChange={(event) =>
                setFilter((current) => ({ ...current, query: event.target.value }))
              }
            />
            {filterActive ? (
              <button
                type="button"
                className="btn sm"
                onClick={() => setFilter(EMPTY_BATCH_FILTER)}
              >
                {t('bt.batch.resetFilter' as TranslationKey)}
              </button>
            ) : null}
          </div>
        </div>
        {visibleSignals.length ? (
          <div className="bt-table-wrap">
            <table className="bt-table">
              <thead>
                <tr>
                  <th onClick={() => toggleSort('symbol')}>{sortLabel('symbol')}</th>
                  <th>{t('bt.table.side')}</th>
                  <th>{t('bt.table.action' as TranslationKey)}</th>
                  <th onClick={() => toggleSort('time')}>{sortLabel('time')}</th>
                  <th onClick={() => toggleSort('qty')}>{sortLabel('qty')}</th>
                  <th onClick={() => toggleSort('price')}>{sortLabel('price')}</th>
                  <th>{t('bt.table.position' as TranslationKey)}</th>
                  <th onClick={() => toggleSort('realizedPnl')}>{sortLabel('realizedPnl')}</th>
                  <th onClick={() => toggleSort('realizedPnlPct')}>
                    {sortLabel('realizedPnlPct')}
                  </th>
                  <th>{t('bt.table.reason' as TranslationKey)}</th>
                </tr>
              </thead>
              <tbody>
                {visibleSignals.slice(0, RENDER_LIMIT).map((sig) => {
                  const closing = isClosingSignal(sig)
                  const posLabel =
                    sig.positionSide === 'flat' || sig.positionQty <= 0
                      ? 'FLAT'
                      : `${sig.positionSide.toUpperCase()} ${formatNumber(sig.positionQty, locale, 2)} @ ${formatPrice(sig.avgPrice, locale)}`
                  return (
                    <tr key={sig.key} onClick={() => setDrill(sig)}>
                      <td>{sig.symbol}</td>
                      <td>
                        <span className={`bt-side ${sig.side === 'buy' ? 'long' : 'short'}`}>
                          {sig.side === 'buy' ? 'BUY' : 'SELL'}
                        </span>
                      </td>
                      <td>{t(`bt.signal.${sig.action}` as TranslationKey)}</td>
                      <td className="tnum">{formatUtcTime(sig.time, locale)}</td>
                      <td className="tnum">{formatNumber(sig.qty, locale, 2)}</td>
                      <td className="tnum">{formatPrice(sig.price, locale)}</td>
                      <td className="tnum">{posLabel}</td>
                      <td
                        className={`tnum ${
                          !closing ? '' : sig.realizedPnl >= 0 ? 'pos' : 'neg'
                        }`}
                      >
                        {closing ? formatSignedNumber(sig.realizedPnl, locale, 2) : '—'}
                      </td>
                      <td
                        className={`tnum ${
                          !closing ? '' : sig.realizedPnlPct >= 0 ? 'pos' : 'neg'
                        }`}
                      >
                        {closing ? formatPercent(sig.realizedPnlPct, locale) : '—'}
                      </td>
                      <td>{sig.reason || '—'}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
            {visibleSignals.length > RENDER_LIMIT ? (
              <p className="bt-note bt-batch-truncated">
                {t('bt.batch.truncated', { shown: RENDER_LIMIT, total: visibleSignals.length })}
              </p>
            ) : null}
          </div>
        ) : (
          <p className="bt-note bt-log-empty">
            {allSignals.length
              ? t('bt.batch.filterEmpty')
              : summary.pendingCount || loadingResults
                ? t('bt.batch.loading')
                : t('bt.state.noTrades')}
          </p>
        )}
      </div>
    </section>
  )
}
