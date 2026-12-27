// Разбор сигнала батча или одиночного прогона: дневка и часовик слева, минутка
// справа — тем же компонентом PriceChart и той же раскладкой, что и на вкладке «День».
// Отображает маркеры сигналов, уровни цены/средней/SL/TP, волны и индикаторы стратегии.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { BacktestResult } from '@/api/backtest'
import {
  fetchIndicatorDefinitions,
  fetchIndicatorSeries,
  type IndicatorDefinition,
  type IndicatorDrawing,
  type IndicatorSeriesResult,
} from '@/api/indicators'
import { fetchQuotes, type Quote } from '@/api/quotes'
import { fetchStrategyIndicators, type StrategyIndicator } from '@/api/strategies'
import { ErrorBoundary } from '@/components/ErrorBoundary'
import { WaveIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { DayPopover } from '@/modes/day/DayPopover'
import { IndicatorsPopover, type DefinitionsState } from '@/modes/day/IndicatorsPopover'
import {
  PriceChart,
  type ChartView,
  type PriceChartMarker,
  type TradePriceLevel,
} from '@/modes/day/PriceChart'
import { CHART_COLORS, pricePrecisionFor, type Timeframe } from '@/modes/day/dayData'
import type { Drawing } from '@/modes/day/drawings'
import {
  addIndicator,
  clampSeriesFrom,
  indicatorStatuses,
  mergeSeries,
  removeIndicator,
  selectChartRenders,
  selectionRequests,
  setIndicatorParam,
  setIndicatorTimeframe,
  setIndicatorVisible,
  warmupFrom,
  warmupSeconds,
  type ChartInterval,
  type GraphSeriesRender,
} from '@/modes/day/graphIndicators'
import { useSettings } from '@/settings/SettingsContext'
import type { GraphIndicatorSetting, IndicatorTimeframe } from '@/settings/settings'
import { formatNumber, formatPercent, formatPrice, formatSignedNumber, formatUtcTime } from './backtestFormat'
import { isClosingSignal, selectBacktestStrategyIndicators } from './backtestResult'
import { DRILL_INTERVALS, drillWindows, type BatchSignal, type TimeWindow } from './batchResult'
import '@/modes/day/day.css'

type PaneKey = 'daily' | 'hourly' | 'minute'
type PaneStatus = 'loading' | 'ready' | 'empty' | 'error'

const PANES: Array<{
  key: PaneKey
  pane: Timeframe
  interval: ChartInterval
  badge: string
  titleKey: 'day.chart.d1.title' | 'day.chart.h1.title' | 'day.chart.m1.title'
}> = [
  { key: 'daily', pane: 'D1', interval: '1D', badge: 'D1', titleKey: 'day.chart.d1.title' },
  { key: 'hourly', pane: 'H1', interval: '1h', badge: 'H1', titleKey: 'day.chart.h1.title' },
  { key: 'minute', pane: 'M1', interval: '1min', badge: 'M1', titleKey: 'day.chart.m1.title' },
]

const NO_QUOTES: Record<PaneKey, Quote[]> = { daily: [], hourly: [], minute: [] }
const EMPTY_DRAWINGS: Drawing[] = []
const NO_SERIES: Record<PaneKey, GraphSeriesRender[]> = { daily: [], hourly: [], minute: [] }
const LOADING: Record<PaneKey, PaneStatus> = {
  daily: 'loading',
  hourly: 'loading',
  minute: 'loading',
}

interface BatchTradeDrillProps {
  signal: BatchSignal
  versionHash?: string | null
  runResult?: BacktestResult | null
  indicatorOverrides?: Record<string, Record<string, unknown>>
  onPrev?: () => void
  onNext?: () => void
  onBack: () => void
}

export function BatchTradeDrill({
  signal,
  versionHash,
  runResult,
  indicatorOverrides,
  onPrev,
  onNext,
  onBack,
}: BatchTradeDrillProps) {
  const { t, locale } = useI18n()
  const { settings, update } = useSettings()
  const windows = useMemo(() => drillWindows(signal.time), [signal.time])
  const [quotes, setQuotes] = useState<Record<PaneKey, Quote[]>>(NO_QUOTES)
  const [status, setStatus] = useState<Record<PaneKey, PaneStatus>>(LOADING)
  const [expanded, setExpanded] = useState<Timeframe | null>(null)
  const [definitions, setDefinitions] = useState<IndicatorDefinition[]>([])
  const [definitionsState, setDefinitionsState] = useState<DefinitionsState>('loading')
  const [definitionsError, setDefinitionsError] = useState('')
  const [strategyInds, setStrategyInds] = useState<StrategyIndicator[]>([])
  // Local drill-down extra overlays (never inherits global Day-mode indicators!).
  const [extraIndicators, setExtraIndicators] = useState<GraphIndicatorSetting[]>([])
  const [paneSeries, setPaneSeries] = useState<Record<PaneKey, GraphSeriesRender[]>>(NO_SERIES)
  const [seriesLoading, setSeriesLoading] = useState(false)
  const [popoverOpen, setPopoverOpen] = useState(false)
  const indicatorsBtnRef = useRef<HTMLButtonElement | null>(null)

  const effectiveVersionHash = versionHash ?? runResult?.run.versionHash ?? null

  useEffect(() => {
    let cancelled = false
    setDefinitionsState('loading')
    fetchIndicatorDefinitions()
      .then((list) => {
        if (cancelled) return
        setDefinitions(list)
        setDefinitionsState('ready')
      })
      .catch((error) => {
        if (cancelled) return
        setDefinitionsError(String(error))
        setDefinitionsState('error')
      })
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    if (!effectiveVersionHash) {
      setStrategyInds([])
      return
    }
    let cancelled = false
    fetchStrategyIndicators(effectiveVersionHash)
      .then((list) => {
        if (!cancelled) setStrategyInds(list)
      })
      .catch(() => {
        if (!cancelled) setStrategyInds([])
      })
    return () => {
      cancelled = true
    }
  }, [effectiveVersionHash])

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
      fetchQuotes(signal.symbol, window.from, window.to, interval, signal.exchange ?? undefined)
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
  }, [windows, signal.symbol, signal.exchange])

  const combinedSelections = useMemo<GraphIndicatorSetting[]>(() => {
    const extraVisible = extraIndicators.filter((entry) => entry.visible)
    const extraCodes = new Set(extraVisible.map((entry) => entry.code))
    const stratList = selectBacktestStrategyIndicators(
      strategyInds,
      indicatorOverrides ?? {},
      definitions,
    ).filter((entry) => !extraCodes.has(entry.code))
    return [...stratList, ...extraVisible]
  }, [extraIndicators, strategyInds, indicatorOverrides, definitions])

  useEffect(() => {
    if (!definitions.length || !combinedSelections.length) {
      setPaneSeries(NO_SERIES)
      setSeriesLoading(false)
      return
    }
    const known = new Set(definitions.map((item) => item.code))
    const systemCodes = new Set(
      definitions.filter((item) => item.kind === 'system').map((item) => item.code),
    )
    const loadPane = async (interval: ChartInterval, bars: Quote[]): Promise<GraphSeriesRender[]> => {
      if (!bars.length) return []
      const requests = selectionRequests(combinedSelections, interval, '1min').filter((entry) =>
        known.has(entry.code),
      )
      if (!requests.length) return []
      const from = warmupFrom(
        bars[0].datetime,
        warmupSeconds(combinedSelections, definitions, interval, '1min'),
      )
      const to = bars[bars.length - 1].datetime
      const base = {
        symbol: signal.symbol,
        exchange: signal.exchange || undefined,
        interval,
        date_from: clampSeriesFrom(from, to),
        date_to: to,
      }
      const sysReqs = requests.filter((entry) => systemCodes.has(entry.code))
      const usrReqs = requests.filter((entry) => !systemCodes.has(entry.code))
      const [sysRes, usrRes] = await Promise.allSettled([
        sysReqs.length ? fetchIndicatorSeries({ ...base, indicators: sysReqs }) : Promise.resolve(null),
        usrReqs.length ? fetchIndicatorSeries({ ...base, indicators: usrReqs }) : Promise.resolve(null),
      ])
      const results: IndicatorSeriesResult[] = []
      for (const outcome of [sysRes, usrRes]) {
        if (outcome.status === 'fulfilled' && outcome.value) {
          results.push(...outcome.value.indicators)
        }
      }
      return mergeSeries(combinedSelections, definitions, results)
    }

    let cancelled = false
    setSeriesLoading(true)
    Promise.all([
      loadPane('1D', quotes.daily),
      loadPane('1h', quotes.hourly),
      loadPane('1min', quotes.minute),
    ])
      .then(([daily, hourly, minute]) => {
        if (cancelled) return
        setPaneSeries({ daily, hourly, minute })
      })
      .finally(() => {
        if (!cancelled) setSeriesLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [definitions, combinedSelections, quotes, signal.symbol, signal.exchange])

  const seriesInputs = useMemo(
    () => [
      { interval: '1D' as const, renders: paneSeries.daily },
      { interval: '1h' as const, renders: paneSeries.hourly },
      { interval: '1min' as const, renders: paneSeries.minute },
    ],
    [paneSeries],
  )

  const runDrawings = useMemo<IndicatorDrawing[]>(() => {
    const out: IndicatorDrawing[] = []
    for (const raw of runResult?.drawings ?? []) {
      const t1 = Number(raw.t1_ms)
      const p1 = Number(raw.p1)
      const t2 = Number(raw.t2_ms)
      const p2 = Number(raw.p2)
      if (!Number.isFinite(t1) || !Number.isFinite(p1) || !Number.isFinite(t2) || !Number.isFinite(p2)) {
        continue
      }
      out.push({
        id: typeof raw.id === 'string' ? raw.id : '',
        kind: typeof raw.kind === 'string' ? raw.kind : 'line',
        t1_ms: t1,
        p1,
        t2_ms: t2,
        p2,
        color: typeof raw.color === 'string' ? raw.color : '#64d2ff',
        label: typeof raw.label === 'string' ? raw.label : '',
        style: typeof raw.style === 'string' ? raw.style : 'solid',
      })
    }
    return out
  }, [runResult?.drawings])

  const renderedByPane = useMemo(() => {
    const attachRunDrawings = (list: GraphSeriesRender[]): GraphSeriesRender[] => {
      if (!runDrawings.length) return list
      const existingIds = new Set<string>()
      for (const render of list) {
        for (const d of render.drawings ?? []) {
          if (d.id) existingIds.add(d.id)
        }
      }
      const extra = runDrawings.filter((d) => !d.id || !existingIds.has(d.id))
      if (!extra.length) return list
      return [
        ...list,
        {
          instanceId: '__run_drawings__',
          code: '__run_drawings__',
          label: '',
          scale: 'price',
          outputType: 'segments',
          lines: [],
          histogram: null,
          segments: [],
          drawings: extra,
        },
      ]
    }
    return {
      daily: selectChartRenders(combinedSelections, seriesInputs, quotes.daily, '1D', '1min'),
      hourly: attachRunDrawings(
        selectChartRenders(combinedSelections, seriesInputs, quotes.hourly, '1h', '1min'),
      ),
      minute: attachRunDrawings(
        selectChartRenders(combinedSelections, seriesInputs, quotes.minute, '1min', '1min'),
      ),
    }
  }, [combinedSelections, seriesInputs, quotes, runDrawings])

  const statuses = useMemo(
    () =>
      indicatorStatuses(
        extraIndicators.filter((entry) => entry.visible),
        definitions,
        [...renderedByPane.daily, ...renderedByPane.hourly, ...renderedByPane.minute],
        quotes.daily.length,
        '1min',
      ),
    [extraIndicators, definitions, renderedByPane, quotes.daily.length],
  )

  const onAddIndicator = useCallback((definition: IndicatorDefinition) => {
    setExtraIndicators((current) => addIndicator(current, definition))
  }, [])
  const onRemoveIndicator = useCallback((instanceId: string) => {
    setExtraIndicators((current) => removeIndicator(current, instanceId))
  }, [])
  const onIndicatorParam = useCallback(
    (definition: IndicatorDefinition, instanceId: string, name: string, value: unknown) => {
      setExtraIndicators((current) => setIndicatorParam(current, definition, instanceId, name, value))
    },
    [],
  )
  const onIndicatorVisible = useCallback((instanceId: string, visible: boolean) => {
    setExtraIndicators((current) => setIndicatorVisible(current, instanceId, visible))
  }, [])
  const onIndicatorTimeframe = useCallback(
    (instanceId: string, timeframe: IndicatorTimeframe) => {
      setExtraIndicators((current) => setIndicatorTimeframe(current, instanceId, timeframe))
    },
    [],
  )

  const precision = useMemo(
    () => pricePrecisionFor(quotes.daily, quotes.hourly, quotes.minute),
    [quotes],
  )

  const signalMarkers = useMemo<PriceChartMarker[]>(() => {
    const list: PriceChartMarker[] = []
    const runSignals = runResult?.signals.length ? runResult.signals : [signal]
    for (const s of runSignals) {
      const isBuy = s.side === 'buy'
      const isExit = s.action === 'reduce' || s.action === 'close'
      const isCurrent = s.ordinal === signal.ordinal
      list.push({
        time: s.time,
        position: isExit ? 'inBar' : isBuy ? 'belowBar' : 'aboveBar',
        shape: isExit ? 'circle' : isBuy ? 'arrowUp' : 'arrowDown',
        color: isCurrent
          ? CHART_COLORS.yellow
          : isExit
            ? s.realizedPnl >= 0
              ? CHART_COLORS.green
              : CHART_COLORS.red
            : isBuy
              ? CHART_COLORS.green
              : CHART_COLORS.red,
        text: `${s.side.toUpperCase()} ${s.action.toUpperCase()}`,
      })
    }
    for (const marker of runResult?.markers ?? []) {
      if (marker.kind === 'move_sl_be' || marker.kind === 'trail') {
        list.push({
          time: marker.time,
          position: marker.side === 'long' ? 'aboveBar' : 'belowBar',
          shape: 'square',
          color: marker.kind === 'move_sl_be' ? CHART_COLORS.teal : CHART_COLORS.purple,
          text: marker.kind === 'move_sl_be' ? 'BE' : 'TR',
        })
      }
    }
    return list
  }, [signal, runResult?.signals, runResult?.markers])

  const signalLevels = useMemo<TradePriceLevel[]>(() => {
    const list: TradePriceLevel[] = [
      {
        id: 'fill',
        price: signal.price,
        color: CHART_COLORS.blue,
        title: `${signal.side.toUpperCase()} ${formatPrice(signal.price, locale)}`,
        lineStyle: 'solid',
      },
    ]
    if (signal.positionQty > 0 && signal.avgPrice > 0 && Math.abs(signal.avgPrice - signal.price) > 1e-9) {
      list.push({
        id: 'avg',
        price: signal.avgPrice,
        color: CHART_COLORS.teal,
        title: `AVG ${formatPrice(signal.avgPrice, locale)}`,
        lineStyle: 'dashed',
      })
    }
    if (signal.stopLoss !== null) {
      list.push({
        id: 'sl',
        price: signal.stopLoss,
        color: CHART_COLORS.red,
        title: 'SL',
        lineStyle: 'dotted',
      })
    }
    if (signal.takeProfit !== null) {
      list.push({
        id: 'tp',
        price: signal.takeProfit,
        color: CHART_COLORS.green,
        title: 'TP',
        lineStyle: 'dotted',
      })
    }
    return list
  }, [signal, locale])

  const caption = `${signal.symbol}${signal.exchange ? ` · ${signal.exchange}` : ''}`
  const statusText = (pane: PaneStatus) =>
    pane === 'error' ? t('day.error') : pane === 'empty' ? t('day.noData') : t('day.loading')
  const activeIndicatorsCount = combinedSelections.length
  const closing = isClosingSignal(signal)

  return (
    <section className="bt-results bt-drill">
      <header className="bt-results-head glass">
        <button type="button" className="btn sm" onClick={onBack}>
          {t('bt.batch.drillBack')}
        </button>
        <div className="bt-results-title">
          <b>
            {t('bt.batch.drillTitle', {
              n: signal.ordinal,
              symbol: signal.symbol,
              side: `${signal.side.toUpperCase()} · ${t(`bt.signal.${signal.action}` as TranslationKey)}`,
            })}
          </b>
          <small>
            {formatUtcTime(signal.time, locale)} · {formatNumber(signal.qty, locale, 2)} @{' '}
            {formatPrice(signal.price, locale)}
            {signal.positionSide !== 'flat' && signal.positionQty > 0
              ? ` · ${signal.positionSide.toUpperCase()} ${formatNumber(signal.positionQty, locale, 2)} @ ${formatPrice(signal.avgPrice, locale)}`
              : ' · FLAT'}
            {closing ? (
              <>
                {' · '}
                <span className={signal.realizedPnl >= 0 ? 'pos' : 'neg'}>
                  {formatSignedNumber(signal.realizedPnl, locale, 2)} (
                  {formatPercent(signal.realizedPnlPct, locale)})
                </span>
              </>
            ) : null}
            {signal.reason ? ` · ${signal.reason}` : ''}
          </small>
        </div>
        <div className="bt-results-actions">
          {onPrev || onNext ? (
            <div className="segmented" role="group">
              <button type="button" disabled={!onPrev} onClick={onPrev}>
                {t('bt.batch.drillPrev' as TranslationKey)}
              </button>
              <button type="button" disabled={!onNext} onClick={onNext}>
                {t('bt.batch.drillNext' as TranslationKey)}
              </button>
            </div>
          ) : null}
          <button
            type="button"
            className={`btn sm${popoverOpen ? ' tinted' : ''}`}
            ref={indicatorsBtnRef}
            aria-haspopup="dialog"
            aria-expanded={popoverOpen}
            onClick={() => setPopoverOpen((value) => !value)}
          >
            <WaveIcon size={14} />
            <span>{t('day.indicators')}</span>
            {activeIndicatorsCount ? (
              <span className="btn-badge">{activeIndicatorsCount}</span>
            ) : null}
          </button>
          {popoverOpen ? (
            <DayPopover
              anchorRef={indicatorsBtnRef}
              align="end"
              onClose={() => setPopoverOpen(false)}
            >
              <IndicatorsPopover
                definitions={definitions}
                state={definitionsState}
                error={definitionsError}
                selections={extraIndicators}
                onAdd={onAddIndicator}
                onRemove={onRemoveIndicator}
                onParam={onIndicatorParam}
                onVisible={onIndicatorVisible}
                minuteInterval="1min"
                statuses={statuses}
                seriesLoading={seriesLoading}
                onTimeframe={onIndicatorTimeframe}
                levels={false}
                onLevelsToggle={() => undefined}
                volume={settings.volume}
                onVolumeToggle={() => update('volume', !settings.volume)}
              />
            </DayPopover>
          ) : null}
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
                resetKey={`${item.key}:${signal.key}`}
                className={`pane glass pane-${item.pane}`}
              >
                <PriceChart
                  pane={item.pane}
                  badge={item.badge}
                  title={t(item.titleKey)}
                  caption={item.key === 'minute' ? formatUtcTime(signal.time, locale) : caption}
                  quotes={quotes[item.key]}
                  graphSeries={renderedByPane[item.key]}
                  priorLevels={null}
                  sharedLevels={[]}
                  drawings={EMPTY_DRAWINGS}
                  markers={signalMarkers}
                  tradeLevels={signalLevels}
                  tool="cursor"
                  band={null}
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
