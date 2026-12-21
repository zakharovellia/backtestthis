import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { useAuth } from '@/auth/AuthContext'
import {
  fetchIndicatorDefinitions,
  fetchIndicatorSeries,
  type IndicatorDefinition,
  type IndicatorSeriesResult,
} from '@/api/indicators'
import { fetchQuotes, type Quote } from '@/api/quotes'
import { fetchSessionNotes, type SessionNote } from '@/api/sessionNotes'
import { fetchSymbols, type SymbolInfo } from '@/api/symbols'
import { filterVisibleSymbols, findSymbolInfo } from '@/api/symbolCatalog'
import { fetchTradingHours, type TradingHours } from '@/api/tradingHours'
import { ConfirmDialog } from '@/components/ConfirmDialog'
import { ErrorBoundary } from '@/components/ErrorBoundary'
import { TrashIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { useSettings } from '@/settings/SettingsContext'
import { readStoredString, writeStoredString } from '@/utils/localStorage'
import { timeZoneFor } from '@/utils/time'
import { DayToolbar, type DayPopoverKind } from './DayToolbar'
import type { DefinitionsState } from './IndicatorsPopover'
import { PriceChart, type ChartView, type PriceChartHandle } from './PriceChart'
import {
  addIndicator,
  clampSeriesFrom,
  indicatorStatuses,
  indicatorTimeframe,
  isIntradayOnly,
  mergeSeries,
  removeIndicator,
  selectChartRenders,
  selectionRequests,
  setIndicatorParam,
  setIndicatorTimeframe,
  setIndicatorVisible,
  timeframeSlotLabel,
  warmupFrom,
  warmupSeconds,
  type ChartInterval,
  type ChartSeriesInput,
  type GraphSeriesRender,
} from './graphIndicators'
import type { IndicatorTimeframe } from '@/settings/settings'
import { DayPopover, type PopoverRect } from './DayPopover'
import { IndicatorTfMenu } from './IndicatorsPopover'
import { SessionInspector } from './SessionInspector'
import { aggregateMinutes, mergeLiveBars } from './liveData'
import { INDICATOR_THROTTLE_MS, useLiveQuotes, useThrottledValue } from './useLiveQuotes'
import {
  D1_VISIBLE_SESSIONS,
  IDLE_DAY_PANE,
  H1_CONTEXT_SESSIONS,
  H1_VISIBLE_SESSIONS,
  HISTORY_DAYS,
  MINUTE_INTERVALS,
  SESSION_TIME_ZONE,
  activeTradingDate,
  buildLevelLinesAt,
  clampIndex,
  computeSessionSummaryAt,
  countSessions,
  dayPaneState,
  dayPaneStatusText,
  emptyDayHistory,
  firstBarOnOrAfter,
  formatShortDate,
  intervalSeconds,
  isoDateInTimeZone,
  isoDayEnd,
  isoDayStart,
  mergeDailyLiveBar,
  minuteBadge,
  minuteLabel,
  pluralForm,
  pricePrecisionFor,
  sessionBounds,
  sessionDateOf,
  sessionDates,
  sessionsWithCurrent,
  shiftIsoDate,
  shouldClearDayHistory,
  typicalAbsReturn,
  type DayPaneData,
  type DayPaneState,
  type MinuteInterval,
  type Timeframe,
} from './dayData'
import {
  countVisibleDrawings,
  createDrawingId,
  getDrawings,
  getDrawingsSnapshot,
  getLevels,
  setDrawingsSnapshot,
  withDrawingAdded,
  withDrawingErased,
  withLevelAdded,
  withVisibleDrawingsCleared,
  type DrawingTool,
  type DrawingsStore,
  type SegmentDrawing,
} from './drawings'
import { noteDateSet, sortNotes } from './notesData'
import './day.css'

interface KeyedSeries {
  key: string
  series: GraphSeriesRender[]
}

function errorText(error: unknown): string {
  if (typeof error === 'object' && error && 'response' in error) {
    const detail = (error as { response?: { data?: { detail?: unknown } } }).response?.data?.detail
    if (typeof detail === 'string') return detail
  }
  return error instanceof Error ? error.message : String(error)
}

type LoadState = 'idle' | 'loading' | 'ready' | 'empty' | 'error'
type SymbolsState = 'loading' | 'ready' | 'empty' | 'error'
type GraphErrorPane = '1D' | '1h' | 'M1'

const EMPTY_SERIES: KeyedSeries = { key: '', series: [] }
const EMPTY_GRAPH_ERRORS: Record<GraphErrorPane, string> = {
  '1D': '',
  '1h': '',
  M1: '',
}
const TIMEFRAMES: Timeframe[] = ['D1', 'H1', 'M1']
const TOOL_KEYS: Record<string, DrawingTool> = {
  v: 'cursor',
  l: 'level',
  t: 'trend',
  z: 'zone',
  e: 'eraser',
  'м': 'cursor',
  'д': 'level',
  'е': 'trend',
  'я': 'zone',
  'у': 'eraser',
}
const INSPECTOR_KEYS = new Set(['i', 'ш'])

function isTyping(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null
  if (!element) return false
  return (
    element.isContentEditable ||
    element.tagName === 'INPUT' ||
    element.tagName === 'TEXTAREA' ||
    element.tagName === 'SELECT'
  )
}

function decorateRenders(
  renders: GraphSeriesRender[],
  chartInterval: ChartInterval,
  minuteInterval: MinuteInterval,
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string,
): GraphSeriesRender[] {
  const third = timeframeSlotLabel('third', minuteInterval)
  const chartLabel =
    chartInterval === '1D' ? '1D' : chartInterval === '1h' ? '1H' : minuteBadge(chartInterval)
  return renders.map((render) => {
    const slot = render.timeframe ?? 'auto'
    const pinned = slot !== 'auto'
    const label = pinned ? timeframeSlotLabel(slot, minuteInterval) : t('day.ind.tf.auto')
    const reasonTitle =
      render.reason === 'intraday'
        ? t('day.ind.reason.intraday', { third })
        : render.reason === 'nodata'
          ? t('day.ind.reason.nodata', { tf: label })
          : ''
    if (render.status === 'hidden') {
      const hiddenBadge = reasonTitle ? t('day.ind.tf.badge.intraday', { third }) : label
      return {
        ...render,
        badge: reasonTitle ? hiddenBadge : t('day.ind.tf.legend.hidden', { tf: label, chart: chartLabel }),
        badgeTitle:
          reasonTitle || t('day.ind.tf.hiddenReason', { chart: chartLabel, tf: label }),
        badgeState: 'muted',
        valueText: t('day.ind.hidden'),
      }
    }
    if (render.status === 'empty') {
      return {
        ...render,
        badge: label,
        badgeTitle: reasonTitle || t('day.ind.tf.legend.empty', { tf: label }),
        badgeState: 'warn',
      }
    }
    return {
      ...render,
      badge: label,
      badgeTitle: '',
      badgeState: pinned ? 'pinned' : 'auto',
    }
  })
}

function paneText(state: DayPaneState, t: (key: TranslationKey) => string): string {
  const key = dayPaneStatusText(state)
  return key ? t(key) : ''
}

export function DayMode({ refreshSignal }: { refreshSignal: number }) {
  const { t, locale } = useI18n()
  const { settings, update } = useSettings()
  const { user } = useAuth()
  const timeZone = timeZoneFor(settings.timezone)

  const [symbols, setSymbols] = useState<SymbolInfo[]>([])
  const [symbolsState, setSymbolsState] = useState<SymbolsState>('loading')
  const [symbol, setSymbol] = useState(() => readStoredString('bt.day.symbol'))
  const [loadedSymbol, setLoadedSymbol] = useState('')
  const [daily, setDaily] = useState<Quote[]>([])
  const [dailyState, setDailyState] = useState<LoadState>('idle')
  const [sessionIndex, setSessionIndex] = useState(-1)
  const [dailySeries, setDailySeries] = useState<KeyedSeries>(EMPTY_SERIES)
  const [graphErrors, setGraphErrors] =
    useState<Record<GraphErrorPane, string>>(EMPTY_GRAPH_ERRORS)
  const [hourly, setHourly] = useState<DayPaneData>(IDLE_DAY_PANE)
  const [minute, setMinute] = useState<DayPaneData>(IDLE_DAY_PANE)
  const [hourlySeries, setHourlySeries] = useState<KeyedSeries>(EMPTY_SERIES)
  const [minuteSeries, setMinuteSeries] = useState<KeyedSeries>(EMPTY_SERIES)
  const [hours, setHours] = useState<TradingHours | null>(null)
  const [currentTradingDate, setCurrentTradingDate] = useState<string | null>(null)
  const [minuteInterval, setMinuteInterval] = useState<MinuteInterval>('1min')
  const [definitions, setDefinitions] = useState<IndicatorDefinition[]>([])
  const [definitionsState, setDefinitionsState] = useState<DefinitionsState>('loading')
  const [definitionsError, setDefinitionsError] = useState('')
  const [levels, setLevels] = useState(true)
  const [tool, setTool] = useState<DrawingTool>('cursor')
  const [expanded, setExpanded] = useState<Timeframe | null>(null)
  const [inspectorOpen, setInspectorOpen] = useState(true)
  const [store, setStore] = useState<DrawingsStore>(() => getDrawingsSnapshot())
  const [notes, setNotes] = useState<SessionNote[]>([])
  const [notesState, setNotesState] = useState<LoadState>('idle')
  const [notesVersion, setNotesVersion] = useState(0)
  const [popover, setPopover] = useState<DayPopoverKind>(null)
  const [pendingSeries, setPendingSeries] = useState(0)
  const [indMenu, setIndMenu] = useState<{
    instanceId: string
    chartInterval: ChartInterval
    rect: PopoverRect
  } | null>(null)
  const [confirmClear, setConfirmClear] = useState(false)

  const loadedSymbolRef = useRef('')
  const dailyStateRef = useRef<LoadState>(dailyState)
  dailyStateRef.current = dailyState
  const indMenuLegendRef = useRef<HTMLElement | null>(null)
  const indMenuIdRef = useRef('')
  const indMenuAnchorRef = useMemo<RefObject<HTMLElement | null>>(
    () => ({
      get current() {
        const legend = indMenuLegendRef.current
        const instanceId = indMenuIdRef.current
        if (!legend || !legend.isConnected || !instanceId) return null
        for (const element of legend.querySelectorAll<HTMLElement>('[data-ind]')) {
          if (element.dataset.ind === instanceId) return element
        }
        return null
      },
      set current(_value: HTMLElement | null) {
        // Derived live from the legend container.
      },
    }),
    [],
  )
  const pendingDateRef = useRef<string | null>(null)
  const hoursCacheRef = useRef(new Map<string, TradingHours>())
  const chartsRef = useRef<Record<Timeframe, PriceChartHandle | null>>({
    D1: null,
    H1: null,
    M1: null,
  })
  const chartRefSetters = useMemo(
    () => ({
      D1: (handle: PriceChartHandle | null) => {
        chartsRef.current.D1 = handle
      },
      H1: (handle: PriceChartHandle | null) => {
        chartsRef.current.H1 = handle
      },
      M1: (handle: PriceChartHandle | null) => {
        chartsRef.current.M1 = handle
      },
    }),
    [],
  )

  const sessions = useMemo(
    () => sessionsWithCurrent(sessionDates(daily), currentTradingDate),
    [daily, currentTradingDate],
  )
  const dateKey = sessionIndex >= 0 && sessionIndex < sessions.length ? sessions[sessionIndex] : null
  const firstSession = sessions[0] ?? null
  const hourlyFrom =
    sessionIndex >= 0 ? sessions[Math.max(0, sessionIndex - (H1_CONTEXT_SESSIONS - 1))] ?? null : null
  const symbolInfo = useMemo(() => findSymbolInfo(symbols, symbol), [symbols, symbol])
  const symbolExchange = symbolInfo?.exchange
  const symbolReady = Boolean(symbol && loadedSymbol === symbol)
  const graphError = graphErrors['1D'] || graphErrors['1h'] || graphErrors.M1
  const dailySeriesKey = symbol && dateKey ? `${symbol}:${dateKey}` : ''
  const visibleSymbols = useMemo(
    () => filterVisibleSymbols(symbols, settings.showInactiveSymbols, symbol),
    [symbols, settings.showInactiveSymbols, symbol],
  )
  const dailyPane = useMemo(
    () => dayPaneState({ symbols: symbolsState, daily: dailyState, pane: dailyState }),
    [symbolsState, dailyState],
  )
  const hourlyPane = useMemo(
    () => dayPaneState({ symbols: symbolsState, daily: dailyState, pane: hourly.status }),
    [symbolsState, dailyState, hourly.status],
  )
  const minutePane = useMemo(
    () => dayPaneState({ symbols: symbolsState, daily: dailyState, pane: minute.status }),
    [symbolsState, dailyState, minute.status],
  )
  const liveEnabled = Boolean(symbolReady && symbol && dateKey && currentTradingDate === dateKey)
  const liveResetKey = `${symbol}:${dateKey ?? ''}:${refreshSignal}`
  const live = useLiveQuotes(symbol, liveEnabled, symbolExchange, liveResetKey)
  const minuteQuotes = useMemo(() => {
    if (!dateKey || minute.date !== dateKey || !live.bars.length) return minute.quotes
    const barTimeZone = hours?.exchange_timezone || SESSION_TIME_ZONE
    const lastHistoryMs = minute.quotes.length
      ? Date.parse(minute.quotes[minute.quotes.length - 1].datetime)
      : Number.NEGATIVE_INFINITY
    const relevant = live.bars.filter((bar) => {
      if (sessionDateOf(bar.datetime, barTimeZone) !== dateKey) return false
      const barMs = Date.parse(bar.datetime)
      return Number.isFinite(barMs) && (!Number.isFinite(lastHistoryMs) || barMs >= lastHistoryMs)
    })
    return mergeLiveBars(minute.quotes, relevant)
  }, [minute.quotes, minute.date, dateKey, live.bars, hours?.exchange_timezone])
  const liveSessionMinutes = useMemo(() => {
    if (!liveEnabled || !dateKey) return []
    if (minute.date === dateKey) return minuteQuotes
    const barTimeZone = hours?.exchange_timezone || SESSION_TIME_ZONE
    const relevant = live.bars.filter(
      (bar) => sessionDateOf(bar.datetime, barTimeZone) === dateKey,
    )
    return mergeLiveBars([], relevant)
  }, [liveEnabled, dateKey, minute.date, minuteQuotes, live.bars, hours?.exchange_timezone])
  const hourlyQuotes = useMemo(() => {
    if (!liveEnabled || !dateKey || !liveSessionMinutes.length) return hourly.quotes
    const liveHourly = aggregateMinutes(liveSessionMinutes, 3600)
    return mergeLiveBars(hourly.quotes, liveHourly)
  }, [liveEnabled, dateKey, liveSessionMinutes, hourly.quotes])
  const dailyQuotes = useMemo(() => {
    if (!liveEnabled || !dateKey || !liveSessionMinutes.length) return daily
    const liveDaily = aggregateMinutes(liveSessionMinutes, 86400)
    const latest = liveDaily[liveDaily.length - 1]
    if (!latest) return daily
    return mergeDailyLiveBar(daily, latest, dateKey)
  }, [liveEnabled, dateKey, liveSessionMinutes, daily])
  const minuteBars = useMemo(
    () => aggregateMinutes(minuteQuotes, intervalSeconds(minuteInterval)),
    [minuteQuotes, minuteInterval],
  )
  const minuteSeriesKey = `${minute.key}:${minuteInterval}`
  const minuteSeriesBars = useThrottledValue(
    minuteBars,
    INDICATOR_THROTTLE_MS,
    minuteSeriesKey,
  )

  useEffect(() => {
    if (dateKey !== null) pendingDateRef.current = dateKey
  }, [dateKey])

  useEffect(() => {
    hoursCacheRef.current.clear()
  }, [refreshSignal])

  useEffect(() => {
    setDrawingsSnapshot(store)
  }, [store])

  const showToast = useCallback((text: string, sub?: string) => {
    toast({ type: 'info', title: text, sub })
  }, [])

  const resetSymbolState = useCallback(() => {
    const cleared = emptyDayHistory()
    setDaily(cleared.daily)
    setSessionIndex(cleared.sessionIndex)
    setDailySeries(EMPTY_SERIES)
    setHourly(cleared.hourly)
    setMinute(cleared.minute)
    setHourlySeries(EMPTY_SERIES)
    setMinuteSeries(EMPTY_SERIES)
    setGraphErrors(EMPTY_GRAPH_ERRORS)
    setNotes([])
    setNotesState('idle')
    setHours(null)
    setCurrentTradingDate(null)
    setExpanded(null)
    indMenuLegendRef.current = null
    indMenuIdRef.current = ''
    setIndMenu(null)
  }, [])

  const pickSymbol = useCallback(
    (next: string) => {
      if (next !== symbol) {
        resetSymbolState()
        setDailyState(next ? 'loading' : 'idle')
      }
      setSymbol(next)
      writeStoredString('bt.day.symbol', next)
    },
    [symbol, resetSymbolState],
  )

  useEffect(() => {
    let cancelled = false
    fetchSymbols({ includeInactive: true })
      .then((list) => {
        if (cancelled) return
        setSymbols(list)
        setSymbolsState(list.length ? 'ready' : 'empty')
        setSymbol((current) => {
          if (current && list.some((item) => item.symbol === current)) return current
          const preferred = list.find((item) => item.symbol === settings.defaultSymbol)
          const fallback = list.find((item) => item.is_active) ?? list[0]
          return preferred?.symbol ?? fallback?.symbol ?? ''
        })
        // Авто-подстановка — не выбор пользователя: сохранённый инструмент не трогаем,
        // иначе смена settings.defaultSymbol перестанет применяться после перезагрузки.
      })
      .catch(() => {
        if (!cancelled) setSymbolsState('error')
      })
    return () => {
      cancelled = true
    }
  }, [refreshSignal])

  useEffect(() => {
    if (shouldClearDayHistory(symbol, loadedSymbolRef.current)) {
      loadedSymbolRef.current = ''
      pendingDateRef.current = null
      setLoadedSymbol('')
      resetSymbolState()
      setDailyState('idle')
      return
    }
    if (!symbol) return
    let cancelled = false
    const sameSymbol = loadedSymbolRef.current === symbol
    if (!sameSymbol) {
      resetSymbolState()
      setDailyState('loading')
    } else if (dailyStateRef.current === 'idle' || dailyStateRef.current === 'error') {
      setDailyState('loading')
    }
    const now = new Date()
    const today = isoDateInTimeZone(now)
    Promise.all([
      fetchQuotes(symbol, isoDayStart(shiftIsoDate(today, -HISTORY_DAYS)), isoDayEnd(today), '1D'),
      fetchTradingHours(symbol, undefined, symbolExchange).catch(() => null),
    ])
      .then(([bars, tradingHours]) => {
        if (cancelled) return
        loadedSymbolRef.current = symbol
        const tradingDate = activeTradingDate(tradingHours, now)
        const dates = sessionsWithCurrent(sessionDates(bars), tradingDate)
        const wanted = pendingDateRef.current
        const keep = wanted ? dates.lastIndexOf(wanted) : -1
        setLoadedSymbol(symbol)
        setCurrentTradingDate(tradingDate)
        setDaily(bars)
        setSessionIndex(dates.length ? (keep >= 0 ? keep : dates.length - 1) : -1)
        setDailyState(dates.length ? 'ready' : 'empty')
      })
      .catch(() => {
        if (cancelled) return
        loadedSymbolRef.current = symbol
        setLoadedSymbol(symbol)
        setCurrentTradingDate(null)
        setDaily([])
        setSessionIndex(-1)
        setDailyState('error')
      })
    return () => {
      cancelled = true
    }
  }, [symbol, symbolExchange, refreshSignal, resetSymbolState])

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

  const loadGraphSeries = useCallback(
    async (interval: ChartInterval, from: string, to: string) => {
      const visible = settings.graphIndicators.filter((entry) => entry.visible)
      const known = new Set(definitions.map((definition) => definition.code))
      const requests = selectionRequests(visible, interval, minuteInterval).filter((entry) =>
        known.has(entry.code),
      )
      if (!requests.length || !definitions.length) return { series: [], error: '' }
      setPendingSeries((value) => value + 1)
      try {
        const systemCodes = new Set(
          definitions
            .filter((definition) => definition.kind === 'system')
            .map((definition) => definition.code),
        )
        const request = {
          symbol,
          exchange: symbolExchange,
          interval,
          date_from: clampSeriesFrom(from, to),
          date_to: to,
        }
        const results: IndicatorSeriesResult[] = []
        let error = ''
        const systemRequests = requests.filter((entry) => systemCodes.has(entry.code))
        const userRequests = requests.filter((entry) => !systemCodes.has(entry.code))
        const [systemOutcome, userOutcome] = await Promise.allSettled([
          systemRequests.length
            ? fetchIndicatorSeries({ ...request, indicators: systemRequests })
            : Promise.resolve(null),
          userRequests.length
            ? fetchIndicatorSeries({ ...request, indicators: userRequests })
            : Promise.resolve(null),
        ])
        for (const outcome of [systemOutcome, userOutcome]) {
          if (outcome.status === 'fulfilled') {
            if (outcome.value) results.push(...outcome.value.indicators)
          } else {
            error = errorText(outcome.reason)
          }
        }
        return { series: mergeSeries(visible, definitions, results), error }
      } finally {
        setPendingSeries((value) => Math.max(0, value - 1))
      }
    },
    [symbol, symbolExchange, definitions, settings.graphIndicators, minuteInterval],
  )

  useEffect(() => {
    if (!symbolReady || !daily.length || !dateKey || !settings.graphIndicators.length) {
      setDailySeries({ key: dailySeriesKey, series: [] })
      setGraphErrors((current) => (current['1D'] ? { ...current, '1D': '' } : current))
      return
    }
    const to = (daily[sessionIndex] ?? daily[daily.length - 1]).datetime
    let cancelled = false
    loadGraphSeries('1D', daily[0].datetime, to)
      .then(({ series, error }) => {
        if (!cancelled) {
          setDailySeries({ key: dailySeriesKey, series })
          setGraphErrors((current) =>
            current['1D'] === error ? current : { ...current, '1D': error },
          )
        }
      })
      .catch((error) => {
        if (!cancelled) {
          setDailySeries({ key: dailySeriesKey, series: [] })
          const message = errorText(error)
          setGraphErrors((current) =>
            current['1D'] === message ? current : { ...current, '1D': message },
          )
        }
      })
    return () => {
      cancelled = true
    }
  }, [
    symbolReady,
    daily,
    dateKey,
    dailySeriesKey,
    sessionIndex,
    loadGraphSeries,
    settings.graphIndicators.length,
  ])

  useEffect(() => {
    if (!symbolReady || !symbol || !dateKey || !hourlyFrom) return
    let cancelled = false
    const key = `${symbol}:${dateKey}`
    setHourly((current) => ({ ...current, status: 'loading' }))
    fetchQuotes(symbol, isoDayStart(hourlyFrom), isoDayEnd(dateKey), '1h')
      .then((quotes) => {
        if (cancelled) return
        setHourly({
          key,
          date: dateKey,
          quotes,
          status: quotes.length ? 'ready' : 'empty',
          interval: '1h',
        })
      })
      .catch(() => {
        if (!cancelled) setHourly({ key, date: dateKey, quotes: [], status: 'error', interval: '1h' })
      })
    return () => {
      cancelled = true
    }
  }, [symbolReady, symbol, dateKey, hourlyFrom, refreshSignal])

  useEffect(() => {
    if (!symbolReady || !symbol || !dateKey) return
    let cancelled = false
    const key = `${symbol}:${dateKey}:1min`
    setMinute((current) => ({ ...current, status: 'loading' }))
    const load = async () => {
      const cacheKey = `${symbol}:${symbolExchange ?? ''}:${dateKey}`
      let tradingHours: TradingHours | null = hoursCacheRef.current.get(cacheKey) ?? null
      if (!tradingHours) {
        tradingHours = await fetchTradingHours(symbol, dateKey, symbolExchange).catch(() => null)
        if (tradingHours) hoursCacheRef.current.set(cacheKey, tradingHours)
      }
      const bounded = Boolean(
        tradingHours?.is_trading_day &&
          tradingHours.trading_start_utc &&
          tradingHours.trading_end_utc,
      )
      const from = bounded ? (tradingHours!.trading_start_utc as string) : isoDayStart(dateKey)
      const to = bounded ? (tradingHours!.trading_end_utc as string) : isoDayEnd(dateKey)
      const quotes = await fetchQuotes(symbol, from, to, '1min')
      return { tradingHours, quotes }
    }
    load()
      .then(({ tradingHours, quotes }) => {
        if (cancelled) return
        setHours(tradingHours)
        setMinute({
          key,
          date: dateKey,
          quotes,
          status: quotes.length ? 'ready' : 'empty',
          interval: '1min',
        })
      })
      .catch(() => {
        if (!cancelled) {
          setHours(null)
          setMinute({ key, date: dateKey, quotes: [], status: 'error', interval: '1min' })
        }
      })
    return () => {
      cancelled = true
    }
  }, [symbolReady, symbol, symbolExchange, dateKey, refreshSignal, live.reloadKey])

  useEffect(() => {
    if (!symbolReady || !hourly.quotes.length || !settings.graphIndicators.length) {
      setHourlySeries({ key: hourly.key, series: [] })
      setGraphErrors((current) => (current['1h'] ? { ...current, '1h': '' } : current))
      return
    }
    const to = hourly.quotes[hourly.quotes.length - 1].datetime
    let cancelled = false
    loadGraphSeries('1h', hourly.quotes[0].datetime, to)
      .then(({ series, error }) => {
        if (!cancelled) {
          setHourlySeries({ key: hourly.key, series })
          setGraphErrors((current) =>
            current['1h'] === error ? current : { ...current, '1h': error },
          )
        }
      })
      .catch((error) => {
        if (!cancelled) {
          setHourlySeries({ key: hourly.key, series: [] })
          const message = errorText(error)
          setGraphErrors((current) =>
            current['1h'] === message ? current : { ...current, '1h': message },
          )
        }
      })
    return () => {
      cancelled = true
    }
  }, [symbolReady, hourly.key, hourly.quotes, loadGraphSeries, settings.graphIndicators.length])

  const minuteSeriesFrom = minuteSeriesBars.length
    ? warmupFrom(
        minuteSeriesBars[0].datetime,
        warmupSeconds(
          settings.graphIndicators.filter((entry) => entry.visible),
          definitions,
          minuteInterval,
          minuteInterval,
        ),
      )
    : ''
  const minuteSeriesTo = minuteSeriesBars.length
    ? minuteSeriesBars[minuteSeriesBars.length - 1].datetime
    : ''

  useEffect(() => {
    if (!symbolReady || !minuteSeriesFrom || !settings.graphIndicators.length) {
      setMinuteSeries({ key: minuteSeriesKey, series: [] })
      setGraphErrors((current) => (current.M1 ? { ...current, M1: '' } : current))
      return
    }
    let cancelled = false
    loadGraphSeries(minuteInterval, minuteSeriesFrom, minuteSeriesTo)
      .then(({ series, error }) => {
        if (!cancelled) {
          setMinuteSeries({ key: minuteSeriesKey, series })
          setGraphErrors((current) =>
            current.M1 === error ? current : { ...current, M1: error },
          )
        }
      })
      .catch((error) => {
        if (!cancelled) {
          setMinuteSeries({ key: minuteSeriesKey, series: [] })
          const message = errorText(error)
          setGraphErrors((current) =>
            current.M1 === message ? current : { ...current, M1: message },
          )
        }
      })
    return () => {
      cancelled = true
    }
  }, [
    symbolReady,
    minuteSeriesKey,
    minuteSeriesFrom,
    minuteSeriesTo,
    minuteInterval,
    loadGraphSeries,
    settings.graphIndicators.length,
  ])

  useEffect(() => {
    if (!symbolReady || !symbol || !firstSession) return
    let cancelled = false
    setNotesState('loading')
    fetchSessionNotes({ symbol, date_from: firstSession })
      .then((list) => {
        if (cancelled) return
        setNotes(sortNotes(list))
        setNotesState('ready')
      })
      .catch(() => {
        if (!cancelled) setNotesState('error')
      })
    return () => {
      cancelled = true
    }
  }, [symbolReady, symbol, firstSession, notesVersion, refreshSignal])

  const goToIndex = useCallback(
    (index: number) => {
      const next = clampIndex(index, sessions.length)
      if (next >= 0) setSessionIndex(next)
    },
    [sessions.length],
  )

  const openDate = useCallback(
    (isoDate: string) => {
      const index = sessions.lastIndexOf(isoDate)
      if (index >= 0) setSessionIndex(index)
    },
    [sessions],
  )

  const handleHover = useCallback(
    (pane: Timeframe, time: number | null) => {
      const span = pane === 'D1' ? 86400 : pane === 'H1' ? 3600 : intervalSeconds(minuteInterval)
      for (const other of TIMEFRAMES) {
        if (other === pane) continue
        chartsRef.current[other]?.setSync(time === null ? null : { time, span })
      }
    },
    [minuteInterval],
  )

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return
      if (isTyping(event.target)) return
      if (popover || indMenu || confirmClear || document.querySelector('.settings-backdrop')) return
      if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
        event.preventDefault()
        goToIndex(sessionIndex + (event.key === 'ArrowRight' ? 1 : -1))
        return
      }
      if (event.key === 'Escape') {
        if (expanded) setExpanded(null)
        return
      }
      const key = event.key.toLowerCase()
      const nextTool = TOOL_KEYS[key]
      if (nextTool) {
        event.preventDefault()
        setTool(nextTool)
        return
      }
      if (INSPECTOR_KEYS.has(key)) {
        event.preventDefault()
        setInspectorOpen((value) => !value)
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [popover, indMenu, confirmClear, expanded, sessionIndex, goToIndex])

  const precision = useMemo(
    () => pricePrecisionFor(dailyQuotes, hourlyQuotes, minuteQuotes),
    [dailyQuotes, hourlyQuotes, minuteQuotes],
  )
  const formats = useMemo(() => {
    const price = new Intl.NumberFormat(locale, {
      minimumFractionDigits: precision,
      maximumFractionDigits: precision,
    })
    const signedPrice = new Intl.NumberFormat(locale, {
      minimumFractionDigits: precision,
      maximumFractionDigits: precision,
      signDisplay: 'exceptZero',
    })
    const percent = new Intl.NumberFormat(locale, {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
      signDisplay: 'exceptZero',
    })
    const ratio = new Intl.NumberFormat(locale, {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    })
    const volume = new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 2 })
    const count = new Intl.NumberFormat(locale)
    return {
      price: (value: number) => price.format(value),
      signedPrice: (value: number) => signedPrice.format(value),
      percent: (value: number) => `${percent.format(value)}%`,
      ratio: (value: number) => ratio.format(value),
      volume: (value: number) => volume.format(value),
      count: (value: number) => count.format(value),
    }
  }, [locale, precision])

  const plural = useCallback(
    (base: 'day.sessions' | 'day.bars', count: number) =>
      t(`${base}.${pluralForm(locale, count)}` as TranslationKey, { count: formats.count(count) }),
    [t, locale, formats],
  )

  const summary = useMemo(
    () => (sessionIndex >= 0 ? computeSessionSummaryAt(dailyQuotes, sessionIndex) : null),
    [dailyQuotes, sessionIndex],
  )
  const priorLevels = useMemo(
    () => (levels && sessionIndex >= 0 ? buildLevelLinesAt(dailyQuotes, sessionIndex) : null),
    [dailyQuotes, sessionIndex, levels],
  )
  const typicalReturn = useMemo(() => typicalAbsReturn(dailyQuotes), [dailyQuotes])
  const dailyVisible = useMemo(
    () => (sessionIndex >= 0 ? dailyQuotes.slice(0, sessionIndex + 1) : []),
    [dailyQuotes, sessionIndex],
  )
  const lastDailyTime = dailyVisible.length ? dailyVisible[dailyVisible.length - 1].datetime : null
  const noteDates = useMemo(() => noteDateSet(notes), [notes])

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

  const onIndicatorMenu = useCallback(
    (chartInterval: ChartInterval, instanceId: string, anchor: HTMLElement) => {
      indMenuLegendRef.current = anchor.closest<HTMLElement>('.legend')
      indMenuIdRef.current = instanceId
      const rect = anchor.getBoundingClientRect()
      setIndMenu({
        instanceId,
        chartInterval,
        rect: {
          top: rect.top,
          left: rect.left,
          right: rect.right,
          bottom: rect.bottom,
          width: rect.width,
          height: rect.height,
        },
      })
    },
    [],
  )

  const closeIndMenu = useCallback(() => {
    indMenuLegendRef.current = null
    indMenuIdRef.current = ''
    setIndMenu(null)
  }, [])

  const visibleSelections = useMemo(
    () => settings.graphIndicators.filter((entry) => entry.visible),
    [settings.graphIndicators],
  )

  const menuInstance = useMemo(
    () =>
      indMenu
        ? (settings.graphIndicators.find((entry) => entry.instanceId === indMenu.instanceId) ??
          null)
        : null,
    [indMenu, settings.graphIndicators],
  )

  const menuDefinition = useMemo(
    () =>
      menuInstance
        ? definitions.find((definition) => definition.code === menuInstance.code)
        : undefined,
    [menuInstance, definitions],
  )

  const dailyBand = useMemo(
    () =>
      lastDailyTime ? { from: lastDailyTime, to: lastDailyTime } : null,
    [lastDailyTime],
  )
  const hourlyBand = useMemo(
    () => (dateKey ? sessionBounds(hourlyQuotes, dateKey) : null),
    [hourlyQuotes, dateKey],
  )
  const hourlySessions = useMemo(() => countSessions(hourlyQuotes), [hourlyQuotes])

  const dailyView = useMemo<ChartView>(
    () => ({ key: `${symbol}:${dateKey}`, kind: 'last', bars: D1_VISIBLE_SESSIONS }),
    [symbol, dateKey],
  )
  const hourlyView = useMemo<ChartView>(() => {
    const index = sessions.lastIndexOf(hourly.date)
    const startDate = index >= 0 ? sessions[Math.max(0, index - (H1_VISIBLE_SESSIONS - 1))] : null
    return {
      key: hourly.key,
      kind: 'from',
      time: startDate ? firstBarOnOrAfter(hourlyQuotes, startDate) : null,
    }
  }, [hourly.key, hourly.date, hourlyQuotes, sessions])
  const minuteView = useMemo<ChartView>(
    () => ({ key: `${minute.key}:${minuteInterval}`, kind: 'fit' }),
    [minute.key, minuteInterval],
  )

  const chartInputs = useMemo<ChartSeriesInput[]>(
    () => [
      {
        interval: '1D',
        renders: dailySeries.key === dailySeriesKey ? dailySeries.series : [],
      },
      {
        interval: '1h',
        renders: hourlySeries.key === hourly.key ? hourlySeries.series : [],
      },
      {
        interval: minuteInterval,
        renders: minuteSeries.key === minuteSeriesKey ? minuteSeries.series : [],
      },
    ],
    [
      dailySeries,
      dailySeriesKey,
      hourlySeries,
      hourly.key,
      minuteSeries,
      minuteSeriesKey,
      minuteInterval,
    ],
  )

  const dailyRenders = useMemo(
    () => selectChartRenders(visibleSelections, chartInputs, dailyVisible, '1D', minuteInterval),
    [visibleSelections, chartInputs, dailyVisible, minuteInterval],
  )
  const hourlyRenders = useMemo(
    () => selectChartRenders(visibleSelections, chartInputs, hourlyQuotes, '1h', minuteInterval),
    [visibleSelections, chartInputs, hourlyQuotes, minuteInterval],
  )
  const minuteRenders = useMemo(
    () =>
      selectChartRenders(
        visibleSelections,
        chartInputs,
        minuteBars,
        minuteInterval,
        minuteInterval,
      ),
    [visibleSelections, chartInputs, minuteBars, minuteInterval],
  )

  const chartSeries = useMemo(
    () => ({
      D1: decorateRenders(dailyRenders, '1D', minuteInterval, t),
      H1: decorateRenders(hourlyRenders, '1h', minuteInterval, t),
      M1: decorateRenders(minuteRenders, minuteInterval, minuteInterval, t),
    }),
    [dailyRenders, hourlyRenders, minuteRenders, minuteInterval, t],
  )

  const indicatorStates = useMemo(
    () =>
      indicatorStatuses(
        visibleSelections,
        definitions,
        [...dailyRenders, ...hourlyRenders, ...minuteRenders],
        dailyVisible.length,
        minuteInterval,
      ),
    [
      visibleSelections,
      definitions,
      dailyRenders,
      hourlyRenders,
      minuteRenders,
      dailyVisible.length,
      minuteInterval,
    ],
  )

  const sharedLevels = useMemo(() => (symbol ? getLevels(store, symbol) : []), [store, symbol])
  const paneDrawings = useMemo(
    () => ({
      D1: symbol && dateKey ? getDrawings(store, 'D1', symbol, dateKey) : [],
      H1: symbol && dateKey ? getDrawings(store, 'H1', symbol, dateKey) : [],
      M1: symbol && dateKey ? getDrawings(store, 'M1', symbol, dateKey) : [],
    }),
    [store, symbol, dateKey],
  )

  const addLevel = (price: number) => {
    if (!symbol) return
    setStore((current) =>
      withLevelAdded(current, symbol, { id: createDrawingId(), kind: 'level', price }),
    )
    showToast(t('day.toast.levelAdded'), formats.price(price))
  }

  const addSegment = (pane: Timeframe, drawing: SegmentDrawing) => {
    if (!symbol || !dateKey) return
    setStore((current) => withDrawingAdded(current, pane, symbol, dateKey, drawing))
  }

  const erase = (pane: Timeframe, drawingId: string) => {
    if (!symbol || !dateKey) return
    setStore((current) => withDrawingErased(current, pane, symbol, dateKey, drawingId))
  }

  const requestClear = () => {
    if (!symbol || !dateKey) return
    if (!countVisibleDrawings(store, symbol, dateKey)) {
      showToast(t('day.toast.noDrawings'))
      return
    }
    setConfirmClear(true)
  }

  const cancelClear = useCallback(() => setConfirmClear(false), [])

  const toggleExpand = (pane: Timeframe) =>
    setExpanded((current) => (current === pane ? null : pane))

  const sessionHours = useMemo(() => {
    if (!hours?.trading_start_utc || !hours.trading_end_utc) return null
    const formatter = new Intl.DateTimeFormat(locale, {
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
      timeZone,
    })
    return {
      from: formatter.format(new Date(hours.trading_start_utc)),
      to: formatter.format(new Date(hours.trading_end_utc)),
    }
  }, [hours, locale, timeZone])

  const dailyCaption = `${plural('day.sessions', dailyVisible.length)} · ${t('day.chart.d1.hint')}`
  const hourlyCaption = `${plural('day.sessions', hourlySessions)} · ${t('day.chart.h1.hint')}`
  const minuteCaption = dateKey
    ? [
        formatShortDate(dateKey, locale),
        sessionHours
          ? `${sessionHours.from}–${sessionHours.to} ${t(`status.tz.${settings.timezone}` as TranslationKey)}`
          : null,
        plural('day.bars', minuteBars.length),
      ]
        .filter(Boolean)
        .join(' · ')
    : ''

  const minuteSwitch = (
    <div className="seg seg-sm" role="group" aria-label={t('day.chart.m1.title')}>
      {MINUTE_INTERVALS.map((interval) => (
        <button
          key={interval}
          type="button"
          className={interval === minuteInterval ? 'on' : undefined}
          aria-pressed={interval === minuteInterval}
          onClick={() => setMinuteInterval(interval)}
        >
          {minuteLabel(interval)}
        </button>
      ))}
    </div>
  )

  const author = user?.login ?? ''

  return (
    <div className="day-mode">
      <DayToolbar
        symbols={visibleSymbols}
        symbol={symbol}
        symbolInfo={symbolInfo}
        onSelectSymbol={pickSymbol}
        sessions={sessions}
        sessionIndex={sessionIndex}
        onSelectSession={goToIndex}
        daily={dailyQuotes}
        typicalReturn={typicalReturn}
        noteDates={noteDates}
        summary={summary}
        formatPrice={formats.price}
        formatPercent={formats.percent}
        formatVolume={formats.volume}
        definitions={definitions}
        definitionsState={definitionsState}
        definitionsError={definitionsError}
        selections={settings.graphIndicators}
        onAddIndicator={onAddIndicator}
        onRemoveIndicator={onRemoveIndicator}
        onIndicatorParam={onIndicatorParam}
        onIndicatorVisible={onIndicatorVisible}
        minuteInterval={minuteInterval}
        indicatorStatuses={indicatorStates}
        seriesLoading={pendingSeries > 0}
        onIndicatorTimeframe={onIndicatorTimeframe}
        levels={levels}
        onLevelsToggle={() => setLevels((value) => !value)}
        volume={settings.volume}
        onVolumeToggle={() => update('volume', !settings.volume)}
        tool={tool}
        onSelectTool={setTool}
        onClearDrawings={requestClear}
        inspectorOpen={inspectorOpen}
        onToggleInspector={() => setInspectorOpen((value) => !value)}
        popover={popover}
        onPopoverChange={setPopover}
      />

      {symbolsState === 'error' ? (
        <div className="day-banner is-error">{t('day.error')}</div>
      ) : symbolsState === 'empty' ? (
        <div className="day-banner is-empty">{t('day.symbolsEmpty')}</div>
      ) : null}
      {graphError ? <div className="day-banner is-error">{graphError}</div> : null}

      <div className="day-body">
        <div className={`day-charts${expanded ? ` max-${expanded}` : ''}`}>
          <ErrorBoundary resetKey={`D1:${symbol}:${dateKey}`} className="pane glass pane-D1">
            <PriceChart
              ref={chartRefSetters.D1}
              pane="D1"
              badge="D1"
              title={t('day.chart.d1.title')}
              caption={dailyVisible.length ? dailyCaption : ''}
              quotes={dailyVisible}
              graphSeries={chartSeries.D1}
              priorLevels={null}
              sharedLevels={sharedLevels}
              drawings={paneDrawings.D1}
              tool={tool}
              band={dailyBand}
              view={dailyView}
              precision={precision}
              expanded={expanded === 'D1'}
              status={dailyPane.status}
              statusText={paneText(dailyPane, t)}
              onToggleExpand={() => toggleExpand('D1')}
              onOpenBar={(barTime) => openDate(sessionDateOf(barTime))}
              onAddLevel={addLevel}
              onAddSegment={(drawing) => addSegment('D1', drawing)}
              onErase={(drawingId) => erase('D1', drawingId)}
              onHover={(time) => handleHover('D1', time)}
              onIndicatorMenu={(instanceId, anchor) =>
                onIndicatorMenu('1D', instanceId, anchor)
              }
            />
          </ErrorBoundary>
          <ErrorBoundary resetKey={`H1:${symbol}:${dateKey}`} className="pane glass pane-H1">
            <PriceChart
              ref={chartRefSetters.H1}
              pane="H1"
              badge="H1"
              title={t('day.chart.h1.title')}
              caption={hourlyQuotes.length ? hourlyCaption : ''}
              quotes={hourlyQuotes}
              graphSeries={chartSeries.H1}
              priorLevels={priorLevels}
              sharedLevels={sharedLevels}
              drawings={paneDrawings.H1}
              tool={tool}
              band={hourlyBand}
              view={hourlyView}
              precision={precision}
              expanded={expanded === 'H1'}
              status={hourlyPane.status}
              statusText={paneText(hourlyPane, t)}
              onToggleExpand={() => toggleExpand('H1')}
              onAddLevel={addLevel}
              onAddSegment={(drawing) => addSegment('H1', drawing)}
              onErase={(drawingId) => erase('H1', drawingId)}
              onHover={(time) => handleHover('H1', time)}
              onIndicatorMenu={(instanceId, anchor) =>
                onIndicatorMenu('1h', instanceId, anchor)
              }
            />
          </ErrorBoundary>
          <ErrorBoundary resetKey={`M1:${symbol}:${dateKey}`} className="pane glass pane-M1">
            <PriceChart
              ref={chartRefSetters.M1}
              pane="M1"
              badge={minuteBadge(minuteInterval)}
              title={t('day.chart.m1.title')}
              caption={minuteCaption}
              quotes={minuteBars}
              graphSeries={chartSeries.M1}
              priorLevels={priorLevels}
              sharedLevels={sharedLevels}
              drawings={paneDrawings.M1}
              tool={tool}
              band={null}
              view={minuteView}
              precision={precision}
              expanded={expanded === 'M1'}
              status={minutePane.status}
              statusText={paneText(minutePane, t)}
              headerExtra={minuteSwitch}
              onToggleExpand={() => toggleExpand('M1')}
              onAddLevel={addLevel}
              onAddSegment={(drawing) => addSegment('M1', drawing)}
              onErase={(drawingId) => erase('M1', drawingId)}
              onHover={(time) => handleHover('M1', time)}
              onIndicatorMenu={(instanceId, anchor) =>
                onIndicatorMenu(minuteInterval, instanceId, anchor)
              }
            />
          </ErrorBoundary>
        </div>

        <SessionInspector
          open={inspectorOpen}
          symbol={symbol}
          dateKey={dateKey}
          author={author}
          summary={summary}
          status={dailyPane}
          notes={notes}
          notesLoading={notesState === 'loading'}
          notesError={notesState === 'error'}
          formatPrice={formats.price}
          formatSignedPrice={formats.signedPrice}
          formatPercent={formats.percent}
          formatRatio={formats.ratio}
          formatVolume={formats.volume}
          onNotesChanged={() => setNotesVersion((value) => value + 1)}
          onOpenDate={openDate}
        />
      </div>

      {menuInstance ? (
        <DayPopover
          anchorRef={indMenuAnchorRef}
          fallbackRect={indMenu?.rect ?? null}
          align="start"
          onClose={closeIndMenu}
        >
          <IndicatorTfMenu
            label={menuDefinition?.name ?? menuInstance.code}
            timeframe={indicatorTimeframe(menuInstance)}
            minuteInterval={minuteInterval}
            status={indicatorStates.get(menuInstance.instanceId)}
            intradayOnly={isIntradayOnly(menuInstance.code, menuInstance.params)}
            visible={menuInstance.visible}
            chartInterval={indMenu?.chartInterval ?? minuteInterval}
            onTimeframe={(next) => {
              onIndicatorTimeframe(menuInstance.instanceId, next)
              closeIndMenu()
            }}
            onVisible={(next) => {
              onIndicatorVisible(menuInstance.instanceId, next)
              closeIndMenu()
            }}
            onRemove={() => {
              onRemoveIndicator(menuInstance.instanceId)
              closeIndMenu()
            }}
          />
        </DayPopover>
      ) : null}

      {confirmClear ? (
        <ConfirmDialog
          title={t('day.clear.title')}
          message={t('day.clear.message', { symbol })}
          confirmLabel={t('day.clear.confirm')}
          cancelLabel={t('day.cancel')}
          icon={<TrashIcon size={20} />}
          destructive
          onCancel={cancelClear}
          onConfirm={() => {
            if (symbol && dateKey) {
              setStore((current) => withVisibleDrawingsCleared(current, symbol, dateKey))
            }
            setConfirmClear(false)
          }}
        />
      ) : null}
    </div>
  )
}
