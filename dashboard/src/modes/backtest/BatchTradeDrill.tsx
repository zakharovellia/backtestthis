// Разбор сделки батча или одиночного прогона: дневка и часовик слева, минутка
// справа — тем же компонентом PriceChart и той же раскладкой, что и на вкладке «День».
// Отображает маркеры и уровни входа/выхода (и SL/TP), волны и индикаторы стратегии + графика.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { BacktestResult, WaveSegment } from '@/api/backtest'
import {
  fetchIndicatorDefinitions,
  fetchIndicatorSeries,
  type IndicatorDefinition,
  type IndicatorSeriesResult,
  type IndicatorSeriesSegment,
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
import { formatPercent, formatPrice, formatUtcTime } from './backtestFormat'
import { DRILL_INTERVALS, drillWindows, type BatchTrade, type TimeWindow } from './batchResult'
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
  trade: BatchTrade
  versionHash?: string | null
  runResult?: BacktestResult | null
  indicatorOverrides?: Record<string, Record<string, unknown>>
  onBack: () => void
}

function waveSegmentToIndicatorSegment(seg: WaveSegment): IndicatorSeriesSegment {
  return {
    ordinal: seg.ordinal,
    side: seg.side,
    status: seg.status,
    armed_at: seg.armedAt,
    ended_at: seg.endedAt,
    p1: seg.p1,
    n1: seg.n1,
    p2: seg.p2,
    n2: seg.n2,
    wave_end_price: seg.waveEndPrice,
    neck_end_price: seg.neckEndPrice,
    trigger_price: seg.triggerPrice,
    invalidation_reason: seg.invalidationReason,
  }
}

function exitTag(reason: string): string {
  const upper = reason.toUpperCase()
  if (upper.includes('STOP_LOSS') || upper === 'SL') return 'SL'
  if (upper.includes('TAKE_PROFIT') || upper === 'TP') return 'TP'
  if (upper.includes('SESSION')) return 'EOD'
  if (upper.includes('END_OF_TEST')) return 'END'
  return 'EXIT'
}

function strategySelections(
  indicators: StrategyIndicator[],
  overrides: Record<string, Record<string, unknown>>,
  definitions: IndicatorDefinition[],
): GraphIndicatorSetting[] {
  const known = new Set(definitions.map((item) => item.code))
  const out: GraphIndicatorSetting[] = []
  for (const ind of indicators) {
    const code = ind.indicator || ind.name
    if (!code || !known.has(code)) continue
    const extra = overrides[ind.alias] ?? overrides[code] ?? {}
    out.push({
      instanceId: `strat:${ind.alias || code}`,
      code,
      params: { ...ind.params, ...extra },
      visible: true,
      timeframe: 'auto',
    })
  }
  return out
}

export function BatchTradeDrill({
  trade,
  versionHash,
  runResult,
  indicatorOverrides,
  onBack,
}: BatchTradeDrillProps) {
  const { t, locale } = useI18n()
  const { settings, update } = useSettings()
  const windows = useMemo(
    () => drillWindows(trade.entryTime, trade.exitTime),
    [trade.entryTime, trade.exitTime],
  )
  const [quotes, setQuotes] = useState<Record<PaneKey, Quote[]>>(NO_QUOTES)
  const [status, setStatus] = useState<Record<PaneKey, PaneStatus>>(LOADING)
  const [expanded, setExpanded] = useState<Timeframe | null>(null)
  const [definitions, setDefinitions] = useState<IndicatorDefinition[]>([])
  const [definitionsState, setDefinitionsState] = useState<DefinitionsState>('loading')
  const [definitionsError, setDefinitionsError] = useState('')
  const [strategyInds, setStrategyInds] = useState<StrategyIndicator[]>([])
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

  const combinedSelections = useMemo<GraphIndicatorSetting[]>(() => {
    const userVisible = settings.graphIndicators.filter((entry) => entry.visible)
    const userCodes = new Set(userVisible.map((entry) => entry.code))
    const stratList = strategySelections(
      strategyInds,
      indicatorOverrides ?? {},
      definitions,
    ).filter((entry) => !userCodes.has(entry.code))
    return [...stratList, ...userVisible]
  }, [settings.graphIndicators, strategyInds, indicatorOverrides, definitions])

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
        symbol: trade.symbol,
        exchange: trade.exchange || undefined,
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
  }, [definitions, combinedSelections, quotes, trade.symbol, trade.exchange])

  const seriesInputs = useMemo(
    () => [
      { interval: '1D' as const, renders: paneSeries.daily },
      { interval: '1h' as const, renders: paneSeries.hourly },
      { interval: '1min' as const, renders: paneSeries.minute },
    ],
    [paneSeries],
  )

  const waveOverlay = useMemo<GraphSeriesRender | null>(() => {
    const segments = runResult?.waveSegments ?? []
    if (!segments.length) return null
    return {
      instanceId: 'run:waves',
      code: 'waves',
      label: t('bt.wave.waves' as TranslationKey),
      scale: 'price',
      outputType: 'segments',
      lines: [],
      histogram: null,
      segments: segments.map(waveSegmentToIndicatorSegment),
    }
  }, [runResult?.waveSegments, t])

  const renderedByPane = useMemo(() => {
    const build = (interval: ChartInterval, bars: Quote[]) => {
      const list = selectChartRenders(combinedSelections, seriesInputs, bars, interval, '1min')
      return waveOverlay ? [...list, waveOverlay] : list
    }
    return {
      daily: build('1D', quotes.daily),
      hourly: build('1h', quotes.hourly),
      minute: build('1min', quotes.minute),
    }
  }, [combinedSelections, seriesInputs, quotes, waveOverlay])

  const statuses = useMemo(
    () =>
      indicatorStatuses(
        settings.graphIndicators.filter((entry) => entry.visible),
        definitions,
        [...renderedByPane.daily, ...renderedByPane.hourly, ...renderedByPane.minute],
        quotes.daily.length,
        '1min',
      ),
    [settings.graphIndicators, definitions, renderedByPane, quotes.daily.length],
  )

  const onAddIndicator = useCallback(
    (definition: IndicatorDefinition) => {
      update('graphIndicators', addIndicator(settings.graphIndicators, definition))
    },
    [update, settings.graphIndicators],
  )
  const onRemoveIndicator = useCallback(
    (instanceId: string) => {
      update('graphIndicators', removeIndicator(settings.graphIndicators, instanceId))
    },
    [update, settings.graphIndicators],
  )
  const onIndicatorParam = useCallback(
    (definition: IndicatorDefinition, instanceId: string, name: string, value: unknown) => {
      update(
        'graphIndicators',
        setIndicatorParam(settings.graphIndicators, definition, instanceId, name, value),
      )
    },
    [update, settings.graphIndicators],
  )
  const onIndicatorVisible = useCallback(
    (instanceId: string, visible: boolean) => {
      update('graphIndicators', setIndicatorVisible(settings.graphIndicators, instanceId, visible))
    },
    [update, settings.graphIndicators],
  )
  const onIndicatorTimeframe = useCallback(
    (instanceId: string, timeframe: IndicatorTimeframe) => {
      update(
        'graphIndicators',
        setIndicatorTimeframe(settings.graphIndicators, instanceId, timeframe),
      )
    },
    [update, settings.graphIndicators],
  )

  const precision = useMemo(
    () => pricePrecisionFor(quotes.daily, quotes.hourly, quotes.minute),
    [quotes],
  )

  const tradeMarkers = useMemo<PriceChartMarker[]>(() => {
    const list: PriceChartMarker[] = []
    if (trade.entryTime) {
      const isLong = trade.side === 'long'
      list.push({
        time: trade.entryTime,
        position: isLong ? 'belowBar' : 'aboveBar',
        shape: isLong ? 'arrowUp' : 'arrowDown',
        color: isLong ? CHART_COLORS.green : CHART_COLORS.red,
        text: isLong ? 'LONG' : 'SHORT',
      })
    }
    const runMarkers = (runResult?.markers ?? []).filter(
      (marker) => marker.tradeOrdinal === trade.ordinal,
    )
    for (const marker of runMarkers) {
      if (marker.kind === 'move_sl_be' || marker.kind === 'trail') {
        list.push({
          time: marker.time,
          position: trade.side === 'long' ? 'aboveBar' : 'belowBar',
          shape: 'square',
          color: marker.kind === 'move_sl_be' ? CHART_COLORS.teal : CHART_COLORS.purple,
          text: marker.kind === 'move_sl_be' ? 'BE' : 'TR',
        })
      }
    }
    if (trade.exitTime) {
      const tag = exitTag(trade.exitReason)
      list.push({
        time: trade.exitTime,
        position: trade.side === 'long' ? 'aboveBar' : 'belowBar',
        shape: tag === 'SL' ? 'square' : 'circle',
        color: trade.pnlPct >= 0 ? CHART_COLORS.green : CHART_COLORS.red,
        text: tag,
      })
    }
    return list
  }, [trade, runResult?.markers])

  const tradeLevels = useMemo<TradePriceLevel[]>(() => {
    const list: TradePriceLevel[] = [
      {
        id: 'entry',
        price: trade.entryPrice,
        color: CHART_COLORS.blue,
        title: `ENTRY ${formatPrice(trade.entryPrice, locale)}`,
        lineStyle: 'solid',
      },
      {
        id: 'exit',
        price: trade.exitPrice,
        color: trade.pnlPct >= 0 ? CHART_COLORS.green : CHART_COLORS.red,
        title: `${exitTag(trade.exitReason)} ${formatPrice(trade.exitPrice, locale)}`,
        lineStyle: 'dashed',
      },
    ]
    const entryMarker = (runResult?.markers ?? []).find(
      (marker) => marker.tradeOrdinal === trade.ordinal && marker.kind.startsWith('entry_'),
    )
    if (entryMarker?.stopLoss !== null && entryMarker?.stopLoss !== undefined) {
      list.push({
        id: 'sl',
        price: entryMarker.stopLoss,
        color: CHART_COLORS.red,
        title: 'SL',
        lineStyle: 'dotted',
      })
    }
    if (entryMarker?.takeProfit !== null && entryMarker?.takeProfit !== undefined) {
      list.push({
        id: 'tp',
        price: entryMarker.takeProfit,
        color: CHART_COLORS.green,
        title: 'TP',
        lineStyle: 'dotted',
      })
    }
    return list
  }, [trade, runResult?.markers, locale])

  const band =
    trade.entryTime && trade.exitTime
      ? { from: trade.entryTime, to: trade.exitTime }
      : null
  const caption = `${trade.symbol}${trade.exchange ? ` · ${trade.exchange}` : ''}`
  const statusText = (pane: PaneStatus) =>
    pane === 'error' ? t('day.error') : pane === 'empty' ? t('day.noData') : t('day.loading')
  const activeIndicatorsCount = combinedSelections.length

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
        <div className="bt-results-actions">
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
                selections={settings.graphIndicators}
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
                resetKey={`${item.key}:${trade.key}`}
                className={`pane glass pane-${item.pane}`}
              >
                <PriceChart
                  pane={item.pane}
                  badge={item.badge}
                  title={t(item.titleKey)}
                  caption={item.key === 'minute' ? formatUtcTime(trade.entryTime, locale) : caption}
                  quotes={quotes[item.key]}
                  graphSeries={renderedByPane[item.key]}
                  priorLevels={null}
                  sharedLevels={[]}
                  drawings={EMPTY_DRAWINGS}
                  markers={tradeMarkers}
                  tradeLevels={tradeLevels}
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
