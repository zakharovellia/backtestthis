import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  cancelBacktest,
  deleteBacktestRun,
  fetchBacktestEvents,
  fetchBacktestResult,
  fetchBacktestRun,
  fetchBacktestRuns,
  startBacktest,
  type BacktestEvent,
  type BacktestResult,
  type BacktestRun,
  type BacktestRunSummary,
  type BacktestSignal,
  type EventFilterState,
  type EventsPage,
  type StartBacktestPayload,
} from '@/api/backtest'
import { apiErrorMessage } from '@/api/client'
import { fetchQuotes, type Quote } from '@/api/quotes'
import { fetchInstrumentTemplates } from '@/api/templates'
import {
  instrumentPayload,
  runInstruments,
  type InstrumentTemplate,
} from '@/components/templates/templateModel'
import {
  cancelStrategyGeneration,
  deleteStrategy,
  deleteStrategyGeneration,
  fetchStrategies,
  fetchStrategyIndicators,
  fetchStrategyVersion,
  fetchStrategyVersions,
  updateStrategy,
  type ParamSchemaItem,
  type Strategy,
  type StrategyIndicator,
  type StrategyVersion,
  type StrategyVersionSummary,
} from '@/api/strategies'
import { fetchSymbols } from '@/api/symbols'
import { useAuth } from '@/auth/AuthContext'
import { symbolActiveMap, type SymbolInfo } from '@/api/symbolCatalog'
import { ChartIcon, ChevronRightIcon, SidebarIcon } from '@/components/Icons'
import { confirmDialog } from '@/components/ConfirmHost'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { isoDateInTimeZone } from '@/modes/day/dayData'
import { backtestRisk } from '@/settings/accountRisk'
import { useAccounts } from '@/settings/AccountsContext'
import { useSettings } from '@/settings/SettingsContext'
import {
  LaunchPanel,
  type IndicatorParamValues,
  type LaunchForm,
  type ParamValues,
  type StrategyParamSchemaView,
} from './LaunchPanel'
import { BacktestProgress } from './BacktestProgress'
import { BatchResultsDashboard } from './BatchResultsDashboard'
import { BatchTradeDrill } from './BatchTradeDrill'
import { groupRunBatches, type BatchSignal, type RunGroup } from './batchResult'
import { ResultsDashboard } from './ResultsDashboard'
import { NewStrategyModal } from './NewStrategyModal'
import { EditStrategyVersionModal } from './EditStrategyVersionModal'
import { StrategyBank } from './StrategyBank'
import { StrategyDetailsModal } from './StrategyDetailsModal'
import {
  DEFAULT_BANK_FILTERS,
  type BankFilters,
  type BankTab,
} from './bankModel'
import {
  QUOTE_BAR_LIMIT,
  boundQuoteWindow,
  eventKindFilter,
  mergeEventsPage,
  periodRange,
  quoteWindowBounds,
  resultIsCurrent,
  runInProgress,
  signalsToCsv,
  type PeriodPreset,
  type QuoteWindowNotice,
} from './backtestResult'
import { readStoredString, writeStoredString } from '@/utils/localStorage'
import './backtest.css'

function sleep(milliseconds: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, milliseconds))
}

function fieldValue(value: unknown): string {
  if (value === null || value === undefined) return ''
  return String(value)
}

function summaryFromRun(run: BacktestRun): BacktestRunSummary {
  const {
    initialCapital: _initialCapital,
    positionSizePct: _positionSizePct,
    riskPct: _riskPct,
    commissionPct: _commissionPct,
    slippagePct: _slippagePct,
    paramsSnapshot: _paramsSnapshot,
    progressCompleted: _progressCompleted,
    progressTotal: _progressTotal,
    stage: _stage,
    error: _error,
    ...summary
  } = run
  return summary
}

function runFromSummary(summary: BacktestRunSummary): BacktestRun {
  return {
    ...summary,
    initialCapital: 0,
    positionSizePct: 0,
    riskPct: null,
    commissionPct: 0,
    slippagePct: 0,
    paramsSnapshot: { strategy: {}, indicators: {} },
    progressCompleted: 0,
    progressTotal: 0,
    stage: null,
    error: null,
  }
}

/// В пикере бэктеста не нужны мусор из синка: spot-индексы `@N` и числовые
/// псевдотикеры. Классы инструментов отсекаются при загрузке каталога.
function isBacktestTradeable(info: SymbolInfo): boolean {
  return !info.symbol.startsWith('@') && !/^[0-9]+$/.test(info.symbol)
}

function schemaView(schema: ParamSchemaItem[]): StrategyParamSchemaView[] {
  return schema.map((item) => ({
    name: item.name,
    label: item.label,
    kind: item.kind,
    options: item.options.map((option) =>
      typeof option === 'object' && option !== null
        ? {
            value: String((option as { value?: unknown }).value ?? ''),
            label: String((option as { label?: unknown }).label ?? (option as { value?: unknown }).value ?? ''),
          }
        : { value: String(option), label: String(option) },
    ),
  }))
}

function indicatorDefaultsOf(indicators: StrategyIndicator[]): IndicatorParamValues {
  const result: IndicatorParamValues = {}
  for (const indicator of indicators) {
    result[indicator.alias] = Object.fromEntries(
      Object.entries(indicator.params).map(([name, value]) => [name, fieldValue(value)]),
    )
  }
  return result
}

/// Приводит значение поля к типу параметра из схемы версии: поля ввода хранят
/// строки, а бэкенд валидирует значения строго (boolean/integer/number/string).
function coerceParam(kind: string | undefined, raw: string): unknown {
  const trimmed = raw.trim()
  if (trimmed === '') return raw
  switch (kind) {
    case 'boolean':
      return trimmed === 'true' || trimmed === '1'
    case 'integer': {
      const numeric = Number(trimmed)
      return Number.isFinite(numeric) ? Math.trunc(numeric) : raw
    }
    case 'number': {
      const numeric = Number(trimmed)
      return Number.isFinite(numeric) ? numeric : raw
    }
    case 'string':
      return raw
    default: {
      const numeric = Number(trimmed)
      return Number.isFinite(numeric) ? numeric : raw
    }
  }
}

function paramKinds(schema: ParamSchemaItem[]): Record<string, string> {
  return Object.fromEntries(schema.map((item) => [item.name, item.kind]))
}

function toParamPayload(
  values: ParamValues,
  kinds: Record<string, string> = {},
): Record<string, unknown> {
  const payload: Record<string, unknown> = {}
  for (const [name, value] of Object.entries(values)) {
    if (value.trim() === '') continue
    payload[name] = coerceParam(kinds[name], value)
  }
  return payload
}

function toIndicatorPayload(
  values: IndicatorParamValues,
  kinds: Record<string, Record<string, string>> = {},
): Record<string, Record<string, unknown>> {
  const payload: Record<string, Record<string, unknown>> = {}
  for (const [alias, params] of Object.entries(values)) {
    const converted = toParamPayload(params, kinds[alias] ?? {})
    if (Object.keys(converted).length) payload[alias] = converted
  }
  return payload
}

function replaceRun(runs: BacktestRunSummary[], summary: BacktestRunSummary): BacktestRunSummary[] {
  return [summary, ...runs.filter((item) => item.runId !== summary.runId)]
}

export interface BacktestModeProps {
  refreshSignal: number
  templatesVersion?: number
  onOpenTemplates?: () => void
}

export function BacktestMode({
  refreshSignal,
  templatesVersion = 0,
  onOpenTemplates,
}: BacktestModeProps) {
  const { t } = useI18n()
  const { user } = useAuth()
  const login = user?.login ?? null
  const { settings, update: updateSetting } = useSettings()
  const { accounts } = useAccounts()
  const today = isoDateInTimeZone(new Date())
  const initialRange = periodRange('6m', today)

  const [strategies, setStrategies] = useState<Strategy[]>([])
  const [versions, setVersions] = useState<StrategyVersionSummary[]>([])
  const [versionLoading, setVersionLoading] = useState(false)
  const [version, setVersion] = useState<StrategyVersion | null>(null)
  const [indicators, setIndicators] = useState<StrategyIndicator[]>([])
  const [strategyParams, setStrategyParams] = useState<ParamValues>({})
  const [strategyDefaults, setStrategyDefaults] = useState<ParamValues>({})
  const [indicatorParams, setIndicatorParams] = useState<IndicatorParamValues>({})
  const [indicatorDefaults, setIndicatorDefaults] = useState<IndicatorParamValues>({})
  const [symbols, setSymbols] = useState<SymbolInfo[]>([])
  const [templates, setTemplates] = useState<InstrumentTemplate[]>([])

  const [form, setForm] = useState<LaunchForm>(() => ({
    strategyId: '',
    versionHash: '',
    instrumentMode: 'single',
    templateId: '',
    symbol: readStoredString('bt.symbol'),
    exchange: readStoredString('bt.exchange'),
    timeframe: '',
    dateFrom: initialRange.from,
    dateTo: initialRange.to,
    capital: '1000000',
    positionSize: '100',
    riskPct: '',
    commission: '0.04',
    slippage: '0.02',
  }))

  const [runs, setRuns] = useState<BacktestRunSummary[]>([])
  const [runsLoading, setRunsLoading] = useState(true)
  const [runsError, setRunsError] = useState<string | null>(null)
  const [runsRefresh, setRunsRefresh] = useState(0)
  const [batchRuns, setBatchRuns] = useState<BacktestRunSummary[]>([])
  const [activeRun, setActiveRun] = useState<BacktestRun | null>(null)
  const [railOpen, setRailOpen] = useState(() => {
    try {
      const saved = window.localStorage.getItem('bt.side')
      if (saved !== null) return saved === '1'
    } catch {
      /* localStorage может быть недоступен */
    }
    return window.innerWidth > 1240
  })

  const toggleRail = useCallback(() => {
    setRailOpen((open) => {
      const next = !open
      try {
        window.localStorage.setItem('bt.side', next ? '1' : '0')
      } catch {
        /* localStorage может быть недоступен */
      }
      return next
    })
  }, [])

  const collapseRailOnNarrow = useCallback(() => {
    if (typeof window === 'undefined' || window.innerWidth > 1240) return
    setRailOpen(false)
    try {
      window.localStorage.setItem('bt.side', '0')
    } catch {
      /* localStorage может быть недоступен */
    }
  }, [])
  const [result, setResult] = useState<BacktestResult | null>(null)
  const [quotes, setQuotes] = useState<Quote[]>([])
  const [quotesNotice, setQuotesNotice] = useState<QuoteWindowNotice | null>(null)
  const [eventsPage, setEventsPage] = useState<EventsPage>({
    items: [],
    total: 0,
    limit: 100,
    nextCursor: null,
  })
  const [eventFilter, setEventFilter] = useState<EventFilterState>({
    groups: [],
    side: 'all',
    query: '',
  })
  const [loadingMoreEvents, setLoadingMoreEvents] = useState(false)
  const [loadingResults, setLoadingResults] = useState(false)
  const [running, setRunning] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [cancellingRunIds, setCancellingRunIds] = useState<Set<string>>(() => new Set())
  const [deletingRunIds, setDeletingRunIds] = useState<Set<string>>(() => new Set())
  const [launchError, setLaunchError] = useState<string | null>(null)
  const [pollError, setPollError] = useState<string | null>(null)
  const [focusTime, setFocusTime] = useState<string | null>(null)
  const [selectedSignalOrdinal, setSelectedSignalOrdinal] = useState<number | null>(null)
  const [selectedEventOrdinal, setSelectedEventOrdinal] = useState<number | null>(null)
  const [drillSignal, setDrillSignal] = useState<BatchSignal | null>(null)

  const [filters, setFilters] = useState<BankFilters>(DEFAULT_BANK_FILTERS)
  const [tab, setTab] = useState<BankTab>('rating')
  const [newOpen, setNewOpen] = useState(false)
  const [detailId, setDetailId] = useState<string | null>(null)
  const [editTarget, setEditTarget] = useState<{
    strategy: Strategy
    baseVersion: StrategyVersion | null
  } | null>(null)
  const [strategiesLoading, setStrategiesLoading] = useState(true)
  const [strategiesError, setStrategiesError] = useState<string | null>(null)
  const [strategiesVersion, setStrategiesVersion] = useState(0)
  const [versionsRefresh, setVersionsRefresh] = useState(0)

  const pollTokenRef = useRef(0)
  const eventsTokenRef = useRef(0)
  const initialEventsRunRef = useRef<string | null>(null)
  const activeRunIdRef = useRef<string | null>(null)
  const batchIdRef = useRef<string | null>(null)
  const cancellingIdsRef = useRef(new Set<string>())
  const deletingIdsRef = useRef(new Set<string>())
  const mainScrollRef = useRef<HTMLDivElement | null>(null)

  const applyActiveRun = useCallback((run: BacktestRun | null) => {
    activeRunIdRef.current = run?.runId ?? null
    setActiveRun(run)
  }, [])

  const applyBatchRuns = useCallback((list: BacktestRunSummary[]) => {
    setBatchRuns(list)
    setRuns((current) => list.reduce((acc, item) => replaceRun(acc, item), current))
  }, [])

  useEffect(() => {
    const scroller = mainScrollRef.current
    if (scroller?.scrollTo) scroller.scrollTo({ top: 0 })
    if (typeof window !== 'undefined' && typeof window.scrollTo === 'function') {
      try {
        window.scrollTo({ top: 0 })
      } catch {
        /* jsdom has no layout */
      }
    }
  }, [activeRun?.runId, result?.run.runId])

  /// Прогоны батча тянем отдельным запросом: экран сводки показывает все
  /// инструменты, а не только открытый прогон. Ответ устаревшего батча
  /// отбрасываем, чтобы быстрый переход между запусками не подменял данные.
  const loadBatchRuns = useCallback(
    async (batchId: string) => {
      batchIdRef.current = batchId
      try {
        const list = await fetchBacktestRuns({ batchId, limit: 100 })
        if (batchIdRef.current !== batchId || !list.length) return
        applyBatchRuns(list)
      } catch {
        /* следующий поллинг повторит запрос */
      }
    },
    [applyBatchRuns],
  )

  const refreshBatch = useCallback(async () => {
    const batchId = batchIdRef.current
    if (batchId) await loadBatchRuns(batchId)
  }, [loadBatchRuns])

  const selectedRisk = backtestRisk(accounts, settings.riskToBacktest, form.positionSize)
  useEffect(() => {
    setForm((current) =>
      current.positionSize === selectedRisk ? current : { ...current, positionSize: selectedRisk },
    )
  }, [selectedRisk])

  const visibleSymbols = useMemo(() => {
    const tradeable = symbols.filter(isBacktestTradeable)
    if (settings.showInactiveSymbols) return tradeable
    return tradeable.filter((info) => info.is_active || info.symbol === form.symbol)
  }, [symbols, settings.showInactiveSymbols, form.symbol])

  const strategySchema = useMemo(
    () => schemaView(version?.strategySchema ?? []),
    [version],
  )

  const strategyParamKinds = useMemo(
    () => paramKinds(version?.strategySchema ?? []),
    [version],
  )

  const indicatorParamKinds = useMemo(() => {
    const kinds: Record<string, Record<string, string>> = {}
    for (const indicator of indicators) kinds[indicator.alias] = paramKinds(indicator.paramsSchema)
    return kinds
  }, [indicators])

  useEffect(() => {
    let cancelled = false
    setStrategiesLoading(true)
    fetchStrategies()
      .then((list) => {
        if (cancelled) return
        setStrategies(list)
        setStrategiesError(null)
      })
      .catch((error) => {
        if (cancelled) return
        setStrategies([])
        setStrategiesError(apiErrorMessage(error))
      })
      .finally(() => {
        if (!cancelled) setStrategiesLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [refreshSignal, strategiesVersion])

  useEffect(() => {
    let cancelled = false
    fetchSymbols({ includeInactive: true })
      .then((list) => {
        if (!cancelled) setSymbols(list)
      })
      .catch(() => {
        if (!cancelled) setSymbols([])
      })
    return () => {
      cancelled = true
    }
  }, [refreshSignal])

  const hasGeneratingStrategy = useMemo(
    () => strategies.some((strategy) => strategy.generation_status === 'implementing'),
    [strategies],
  )
  useEffect(() => {
    if (!hasGeneratingStrategy) return
    let cancelled = false
    let timer = 0
    const poll = async () => {
      try {
        const list = await fetchStrategies()
        if (!cancelled) setStrategies(list)
      } catch {
        /* transient poll failure */
      }
      if (!cancelled) {
        timer = window.setTimeout(() => void poll(), 3000)
      }
    }
    timer = window.setTimeout(() => void poll(), 3000)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [hasGeneratingStrategy])

  useEffect(() => {
    const tradeable = symbols.filter(isBacktestTradeable)
    // Символ из localStorage мог исчезнуть из каталога: такой сбрасываем на дефолт.
    if (form.symbol && tradeable.some((info) => info.symbol === form.symbol)) return
    const first = tradeable.find((info) => info.is_active) ?? tradeable[0]
    if (!first) return
    setForm((current) =>
      current.symbol && tradeable.some((info) => info.symbol === current.symbol)
        ? current
        : { ...current, symbol: first.symbol, exchange: first.exchange },
    )
  }, [symbols, form.symbol])

  useEffect(() => {
    let cancelled = false
    fetchInstrumentTemplates()
      .then((list) => {
        if (cancelled) return
        setTemplates(list)
        setForm((current) => {
          if (!current.templateId) return current
          return list.some((item) => item.id === current.templateId)
            ? current
            : { ...current, templateId: '' }
        })
      })
      .catch(() => {
        if (!cancelled) setTemplates([])
      })
    return () => {
      cancelled = true
    }
  }, [templatesVersion, refreshSignal])

  useEffect(() => {
    let cancelled = false
    setRunsLoading(true)
    fetchBacktestRuns({ limit: 200 })
      .then((list) => {
        if (cancelled) return
        setRuns(list)
        setRunsError(null)
      })
      .catch((error) => {
        if (cancelled) return
        setRuns([])
        setRunsError(apiErrorMessage(error))
      })
      .finally(() => {
        if (!cancelled) setRunsLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [refreshSignal, runsRefresh])

  useEffect(() => {
    if (!form.strategyId) {
      setVersionLoading(false)
      setVersions([])
      setForm((current) => (current.versionHash ? { ...current, versionHash: '' } : current))
      return
    }
    let cancelled = false
    setVersionLoading(true)
    fetchStrategyVersions(form.strategyId)
      .then((list) => {
        if (cancelled) return
        setVersions(list)
        setForm((current) => {
          if (list.some((item) => item.versionHash === current.versionHash)) return current
          const preferred = list.find((item) => item.isActive) ?? list[0]
          return { ...current, versionHash: preferred ? preferred.versionHash : '' }
        })
      })
      .catch((error) => {
        if (cancelled) return
        setVersions([])
        setLaunchError(apiErrorMessage(error))
      })
      .finally(() => {
        if (!cancelled) setVersionLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [form.strategyId, versionsRefresh])

  useEffect(() => {
    if (!form.versionHash) {
      setVersion(null)
      setIndicators([])
      setStrategyParams({})
      setStrategyDefaults({})
      setIndicatorParams({})
      setIndicatorDefaults({})
      return
    }
    let cancelled = false
    Promise.all([
      fetchStrategyVersion(form.versionHash),
      fetchStrategyIndicators(form.versionHash),
    ])
      .then(([detail, indicatorList]) => {
        if (cancelled) return
        setVersion(detail)
        setIndicators(indicatorList)
        const schema = detail?.strategySchema ?? []
        const defaults: ParamValues = Object.fromEntries(
          schema.map((item) => [item.name, fieldValue(item.defaultValue)]),
        )
        setStrategyDefaults(defaults)
        setStrategyParams({ ...defaults })
        const indicatorBase = indicatorDefaultsOf(indicatorList)
        setIndicatorDefaults(indicatorBase)
        setIndicatorParams(
          Object.fromEntries(
            Object.entries(indicatorBase).map(([alias, values]) => [alias, { ...values }]),
          ),
        )
      })
      .catch((error) => {
        if (cancelled) return
        setVersion(null)
        setIndicators([])
        setLaunchError(apiErrorMessage(error))
      })
    return () => {
      cancelled = true
    }
  }, [form.versionHash])

  useEffect(
    () => () => {
      pollTokenRef.current += 1
    },
    [],
  )

  /// Свечи для графика — вспомогательные данные: FetchQuotes отвечает 422 на
  /// диапазон шире 10 000 баров, и отчёт прогона не должен из-за этого
  /// пропадать. Сначала просим окно в границах лимита, а если сервер всё
  /// равно отказал — показываем результаты с пометкой о недоступных свечах.
  const loadQuotes = useCallback(
    async (run: BacktestRun): Promise<{ candles: Quote[]; notice: QuoteWindowNotice | null }> => {
      const interval = '1min'
      const requested = quoteWindowBounds(run.dateFrom, run.dateTo)
      const window = boundQuoteWindow(requested, interval)
      const clipped: QuoteWindowNotice | null =
        window.from === requested.from
          ? null
          : { kind: 'clipped', from: window.from, limit: QUOTE_BAR_LIMIT }
      try {
        const candles = await fetchQuotes(
          run.symbol,
          window.from,
          window.to,
          interval,
          run.exchange ?? undefined,
        )
        return { candles, notice: clipped }
      } catch (error) {
        return { candles: [], notice: { kind: 'failed', reason: apiErrorMessage(error) } }
      }
    },
    [],
  )

  const loadResults = useCallback(
    async (run: BacktestRun, token: number) => {
      setLoadingResults(true)
      setQuotesNotice(null)
      const candlesPromise = loadQuotes(run)
      try {
        const detail = await fetchBacktestResult(run.runId)
        if (!resultIsCurrent(token, pollTokenRef.current, run.runId, activeRunIdRef.current)) {
          return
        }
        initialEventsRunRef.current = run.runId
        setResult(detail)
        setEventsPage(detail.eventsPage)
        const candles = await candlesPromise
        if (!resultIsCurrent(token, pollTokenRef.current, run.runId, activeRunIdRef.current)) {
          return
        }
        setQuotes(candles.candles)
        setQuotesNotice(candles.notice)
      } catch (error) {
        if (pollTokenRef.current === token) setPollError(apiErrorMessage(error))
      } finally {
        if (pollTokenRef.current === token) setLoadingResults(false)
      }
    },
    [loadQuotes],
  )

  const pollRun = useCallback(
    async (runId: string, token: number) => {
      for (let attempt = 0; attempt < 1200; attempt += 1) {
        await sleep(1500)
        if (pollTokenRef.current !== token) return
        let run: BacktestRun
        try {
          run = await fetchBacktestRun(runId)
        } catch (error) {
          if (pollTokenRef.current !== token) return
          setPollError(apiErrorMessage(error))
          continue
        }
        if (pollTokenRef.current !== token) return
        setPollError(null)
        applyActiveRun(run)
        setRuns((current) => replaceRun(current, summaryFromRun(run)))
        if (run.status === 'done') {
          await loadResults(run, token)
          return
        }
        if (!runInProgress(run.status)) return
      }
    },
    [applyActiveRun, loadResults],
  )

  const openRun = useCallback(
    async (summary: BacktestRunSummary) => {
      pollTokenRef.current += 1
      const token = pollTokenRef.current
      eventsTokenRef.current += 1
      initialEventsRunRef.current = null
      setLoadingResults(summary.status === 'done')
      setLoadingMoreEvents(false)
      setLaunchError(null)
      setPollError(null)
      setResult(null)
      setQuotes([])
      setQuotesNotice(null)
      setEventsPage({ items: [], total: 0, limit: 100, nextCursor: null })
      setEventFilter({ groups: [], side: 'all', query: '' })
      setDrillSignal(null)
      setSelectedSignalOrdinal(null)
      setSelectedEventOrdinal(null)
      setFocusTime(null)
      batchIdRef.current = null
      setBatchRuns([])
      applyActiveRun(runFromSummary(summary))
      if (typeof window !== 'undefined') {
        const url = new URL(window.location.href)
        url.searchParams.set('run', summary.runId)
        window.history.replaceState(null, '', `${url.pathname}${url.search}${window.location.hash}`)
      }
      try {
        const run = await fetchBacktestRun(summary.runId)
        if (pollTokenRef.current !== token) return
        applyActiveRun(run)
        setRuns((current) => replaceRun(current, summaryFromRun(run)))
        collapseRailOnNarrow()
        if (run.batchId) void loadBatchRuns(run.batchId)
        if (run.status === 'done') {
          await loadResults(run, token)
        } else {
          setLoadingResults(false)
          if (runInProgress(run.status)) {
            void pollRun(run.runId, token)
          }
        }
      } catch (error) {
        if (pollTokenRef.current !== token) return
        setLoadingResults(false)
        const message = apiErrorMessage(error)
        setLaunchError(message)
        setPollError(message)
      }
    },
    [applyActiveRun, collapseRailOnNarrow, loadBatchRuns, loadResults, pollRun],
  )

  useEffect(() => {
    if (typeof window === 'undefined') return
    const runId = new URLSearchParams(window.location.search).get('run')
    const strategyId = new URLSearchParams(window.location.search).get('strategy')
    if (strategyId) {
      setDetailId(strategyId)
    }
    if (!runId) return
    let cancelled = false
    pollTokenRef.current += 1
    const token = pollTokenRef.current
    fetchBacktestRun(runId)
      .then((run) => {
        if (cancelled || pollTokenRef.current !== token) return
        applyActiveRun(run)
        setRuns((current) => replaceRun(current, summaryFromRun(run)))
        if (run.batchId) void loadBatchRuns(run.batchId)
        if (run.status === 'done') {
          void loadResults(run, token)
        } else if (runInProgress(run.status)) {
          void pollRun(run.runId, token)
        }
      })
      .catch(() => undefined)
    return () => {
      cancelled = true
      pollTokenRef.current += 1
    }
  }, [])

  const updateForm = (patch: Partial<LaunchForm>) => {
    setLaunchError(null)
    setForm((current) => ({ ...current, ...patch }))
    if (patch.symbol !== undefined) {
      // Явный выбор пользователя: переживает перезагрузку и смену вкладок.
      writeStoredString('bt.symbol', patch.symbol)
      writeStoredString('bt.exchange', patch.exchange ?? form.exchange)
    }
  }

  const clearRunParam = () => {
    if (typeof window === 'undefined') return
    const url = new URL(window.location.href)
    if (!url.searchParams.has('run')) return
    url.searchParams.delete('run')
    window.history.replaceState(null, '', `${url.pathname}${url.search}${window.location.hash}`)
  }

  const backToBank = () => {
    pollTokenRef.current += 1
    eventsTokenRef.current += 1
    initialEventsRunRef.current = null
    applyActiveRun(null)
    batchIdRef.current = null
    setBatchRuns([])
    setResult(null)
    setQuotes([])
    setQuotesNotice(null)
    setEventsPage({ items: [], total: 0, limit: 100, nextCursor: null })
    setEventFilter({ groups: [], side: 'all', query: '' })
    setLoadingResults(false)
    setLoadingMoreEvents(false)
    setLaunchError(null)
    setPollError(null)
    setDrillSignal(null)
    setSelectedSignalOrdinal(null)
    setSelectedEventOrdinal(null)
    setFocusTime(null)
    clearRunParam()
  }

  const selectStrategy = (id: string) => {
    setLaunchError(null)
    setForm((current) => ({ ...current, strategyId: id, versionHash: '' }))
  }

  const selectVersion = (hash: string) => {
    setLaunchError(null)
    setForm((current) => ({ ...current, versionHash: hash }))
  }

  const selectedTemplate = templates.find((item) => item.id === form.templateId) ?? null

  const launchInstruments = runInstruments({
    mode: form.instrumentMode,
    symbol: form.symbol,
    exchange: form.exchange,
    template: selectedTemplate,
  })

  const launchRun = async (
    payload: StartBacktestPayload,
    meta: {
      strategyId: string | null
      strategyName: string
      instruments: Array<{ symbol: string; exchange: string }>
    },
  ) => {
    if (running) return
    pollTokenRef.current += 1
    const token = pollTokenRef.current
    eventsTokenRef.current += 1
    initialEventsRunRef.current = null
    setRunning(true)
    setLoadingResults(false)
    setLoadingMoreEvents(false)
    setLaunchError(null)
    setPollError(null)
    setResult(null)
    setQuotes([])
    setQuotesNotice(null)
    setEventsPage({ items: [], total: 0, limit: 100, nextCursor: null })
    setEventFilter({ groups: [], side: 'all', query: '' })
    setDrillSignal(null)
    setSelectedSignalOrdinal(null)
    setSelectedEventOrdinal(null)
    setFocusTime(null)
    batchIdRef.current = null
    setBatchRuns([])
    try {
      const response = await startBacktest(payload)
      if (pollTokenRef.current !== token) return
      const now = new Date().toISOString()
      const runIds = response.runIds.length ? response.runIds : [response.runId]
      const summaries: BacktestRunSummary[] = runIds.map((runId, index) => {
        const instrument = meta.instruments[index] ?? meta.instruments[0]
        return {
          runId,
          batchId: response.batchId || null,
          batchOrdinal: index,
          strategyId: meta.strategyId,
          strategyName: meta.strategyName,
          versionHash: response.versionHash,
          symbol: instrument?.symbol ?? '',
          exchange: instrument?.exchange || null,
          timeframe: payload.timeframe ?? null,
          dateFrom: payload.dateFrom,
          dateTo: payload.dateTo,
          status: 'pending',
          netProfitPct: null,
          tradeCount: null,
          createdAt: now,
          startedAt: null,
          finishedAt: null,
        }
      })
      const summary = summaries[0]
      setRuns((current) => summaries.reduce((list, item) => replaceRun(list, item), current))
      applyActiveRun({
        ...summary,
        initialCapital: payload.initialCapital,
        positionSizePct: payload.positionSizePct,
        riskPct: payload.riskPct ?? null,
        commissionPct: payload.commissionPct,
        slippagePct: payload.slippagePct,
        paramsSnapshot: {
          strategy: payload.strategyParams ?? {},
          indicators: payload.indicatorParams ?? {},
        },
        progressCompleted: 0,
        progressTotal: 0,
        stage: null,
        error: null,
      })
      collapseRailOnNarrow()
      if (typeof window !== 'undefined') {
        const url = new URL(window.location.href)
        url.searchParams.set('run', response.runId)
        window.history.replaceState(null, '', `${url.pathname}${url.search}${window.location.hash}`)
      }
      batchIdRef.current = null
      setBatchRuns(runIds.length > 1 ? summaries : [])
      if (response.batchId) void loadBatchRuns(response.batchId)
      void pollRun(response.runId, token)
    } catch (error) {
      if (pollTokenRef.current !== token) return
      const message = apiErrorMessage(error)
      setLaunchError(
        message.includes('409') ? `${t('bt.launch.conflict')} ${message}` : message,
      )
    } finally {
      setRunning(false)
    }
  }

  const runBacktest = async () => {
    if (running) return
    if (!form.versionHash || !launchInstruments.length) return
    const parsedRiskPct = Number(form.riskPct)
    const payload: StartBacktestPayload = {
      versionHash: form.versionHash,
      instruments: instrumentPayload(launchInstruments),
      timeframe: form.timeframe || undefined,
      dateFrom: form.dateFrom,
      dateTo: form.dateTo,
      initialCapital: Number(form.capital) || 0,
      positionSizePct: Number(form.positionSize) || 0,
      riskPct: Number.isFinite(parsedRiskPct) && parsedRiskPct > 0 ? parsedRiskPct : undefined,
      commissionPct: Number(form.commission) || 0,
      slippagePct: Number(form.slippage) || 0,
      strategyParams: toParamPayload(strategyParams, strategyParamKinds),
      indicatorParams: toIndicatorPayload(indicatorParams, indicatorParamKinds),
    }
    await launchRun(payload, {
      strategyId: form.strategyId || null,
      strategyName: strategies.find((item) => item.id === form.strategyId)?.name ?? '',
      instruments: launchInstruments,
    })
  }

  const retryActiveRun = async (run: BacktestRun) => {
    if (running || !run.versionHash || !run.symbol) return
    const instruments = [{ symbol: run.symbol, exchange: run.exchange ?? '' }]
    const payload: StartBacktestPayload = {
      versionHash: run.versionHash,
      instruments: instrumentPayload(instruments),
      timeframe: run.timeframe ?? undefined,
      dateFrom: run.dateFrom,
      dateTo: run.dateTo,
      initialCapital: run.initialCapital,
      positionSizePct: run.positionSizePct,
      riskPct: run.riskPct && run.riskPct > 0 ? run.riskPct : undefined,
      commissionPct: run.commissionPct,
      slippagePct: run.slippagePct,
      strategyParams: run.paramsSnapshot.strategy,
      indicatorParams: run.paramsSnapshot.indicators,
    }
    await launchRun(payload, {
      strategyId: run.strategyId,
      strategyName: run.strategyName,
      instruments,
    })
  }

  const cancelRun = async (run: BacktestRunSummary) => {
    if (cancellingIdsRef.current.has(run.runId)) return
    cancellingIdsRef.current.add(run.runId)
    setCancellingRunIds((current) => new Set(current).add(run.runId))
    setCancelling(true)
    try {
      await cancelBacktest({ runId: run.runId, batchId: run.batchId ?? undefined })
    } catch (error) {
      setLaunchError(apiErrorMessage(error))
    } finally {
      cancellingIdsRef.current.delete(run.runId)
      setCancellingRunIds((current) => {
        const next = new Set(current)
        next.delete(run.runId)
        return next
      })
      setCancelling(cancellingIdsRef.current.size > 0)
    }
  }

  const removeRunIds = async (runIds: string[]) => {
    const targets = [...new Set(runIds)].filter((id) => !deletingIdsRef.current.has(id))
    if (!targets.length) return
    for (const id of targets) deletingIdsRef.current.add(id)
    setDeletingRunIds((current) => {
      const next = new Set(current)
      for (const id of targets) next.add(id)
      return next
    })
    const deleted = new Set<string>()
    try {
      for (const id of targets) {
        try {
          await deleteBacktestRun(id)
          deleted.add(id)
        } catch (error) {
          setLaunchError(apiErrorMessage(error))
        }
      }
    } finally {
      for (const id of targets) deletingIdsRef.current.delete(id)
      setDeletingRunIds((current) => {
        const next = new Set(current)
        for (const id of targets) next.delete(id)
        return next
      })
    }
    if (!deleted.size) return
    setRuns((current) => current.filter((item) => !deleted.has(item.runId)))
    setBatchRuns((current) => current.filter((item) => !deleted.has(item.runId)))
    if (activeRun && deleted.has(activeRun.runId)) {
      pollTokenRef.current += 1
      eventsTokenRef.current += 1
      initialEventsRunRef.current = null
      applyActiveRun(null)
      batchIdRef.current = null
      setBatchRuns([])
      setResult(null)
      setQuotes([])
      setQuotesNotice(null)
      setEventsPage({ items: [], total: 0, limit: 100, nextCursor: null })
      setEventFilter({ groups: [], side: 'all', query: '' })
      setLoadingResults(false)
      setLoadingMoreEvents(false)
      setPollError(null)
      setDrillSignal(null)
      setSelectedSignalOrdinal(null)
      setSelectedEventOrdinal(null)
      setFocusTime(null)
      clearRunParam()
    }
  }

  const removeRun = async (runId: string) => {
    await removeRunIds([runId])
  }

  const removeRunGroup = async (group: RunGroup) => {
    let targetRuns = group.runs
    if (group.batchId) {
      try {
        const fullBatch = await fetchBacktestRuns({ batchId: group.batchId, limit: 200 })
        if (fullBatch.length) targetRuns = fullBatch
      } catch {
        /* удаляем известные прогоны группы */
      }
    }
    const deletable = targetRuns
      .filter((run) => !runInProgress(run.status))
      .map((run) => run.runId)
    await removeRunIds(deletable)
  }

  const showBank = !activeRun
  const showProgress = Boolean(activeRun && !result && runInProgress(activeRun.status))
  const showTerminal = Boolean(
    activeRun && !result && (activeRun.status === 'error' || activeRun.status === 'cancelled'),
  )
  const showResults = Boolean(activeRun && result)
  // Единый экран результатов (сводные метрики + эквити + таблица сделок с фильтрами
  // и провалом в 3 графика D1/H1/M1) для батча и для любого завершённого прогона.
  const showBatch = batchRuns.length > 1 || Boolean(activeRun && result)
  const unifiedRuns = useMemo(
    () => (batchRuns.length > 0 ? batchRuns : activeRun ? [activeRun] : []),
    [batchRuns, activeRun],
  )
  const runGroups = useMemo(() => groupRunBatches(runs), [runs])
  const activeGroupKey = useMemo(() => {
    if (!activeRun) return ''
    return activeRun.batchId ? `batch:${activeRun.batchId}` : `run:${activeRun.runId}`
  }, [activeRun])

  const loadMoreEvents = async () => {
    if (!activeRun || eventsPage.nextCursor === null || loadingMoreEvents) return
    const pollToken = pollTokenRef.current
    const eventsToken = eventsTokenRef.current
    setLoadingMoreEvents(true)
    try {
      const page = await fetchBacktestEvents({
        runId: activeRun.runId,
        kinds: eventKindFilter(eventFilter.groups),
        side: eventFilter.side === 'all' ? undefined : eventFilter.side,
        cursor: eventsPage.nextCursor,
        limit: 100,
      })
      if (pollTokenRef.current !== pollToken || eventsTokenRef.current !== eventsToken) return
      setEventsPage((current) => mergeEventsPage(current, page))
    } catch (error) {
      if (pollTokenRef.current !== pollToken || eventsTokenRef.current !== eventsToken) return
      setPollError(apiErrorMessage(error))
    } finally {
      if (pollTokenRef.current === pollToken && eventsTokenRef.current === eventsToken) {
        setLoadingMoreEvents(false)
      }
    }
  }

  useEffect(() => {
    if (!showResults || showBatch || !activeRun || !result) return
    const isDefaultFilter = eventFilter.groups.length === 0 && eventFilter.side === 'all'
    if (isDefaultFilter && initialEventsRunRef.current === activeRun.runId) {
      initialEventsRunRef.current = null
      return
    }
    initialEventsRunRef.current = null
    eventsTokenRef.current += 1
    const eventsToken = eventsTokenRef.current
    const pollToken = pollTokenRef.current
    let cancelled = false
    setLoadingMoreEvents(true)
    fetchBacktestEvents({
      runId: activeRun.runId,
      kinds: eventKindFilter(eventFilter.groups),
      side: eventFilter.side === 'all' ? undefined : eventFilter.side,
      cursor: 0,
      limit: 100,
    })
      .then((page) => {
        if (cancelled || pollTokenRef.current !== pollToken || eventsTokenRef.current !== eventsToken) {
          return
        }
        setEventsPage(page)
        setSelectedEventOrdinal(null)
      })
      .catch((error) => {
        if (cancelled || pollTokenRef.current !== pollToken || eventsTokenRef.current !== eventsToken) {
          return
        }
        setPollError(apiErrorMessage(error))
      })
      .finally(() => {
        if (!cancelled && eventsTokenRef.current === eventsToken) setLoadingMoreEvents(false)
      })
    return () => {
      cancelled = true
    }
  }, [showResults, showBatch, activeRun, result, eventFilter.groups, eventFilter.side])

  const selectEvent = (event: BacktestEvent) => {
    setSelectedEventOrdinal(event.ordinal)
    setFocusTime(event.time)
    if (event.tradeOrdinal !== null) {
      setSelectedSignalOrdinal(event.tradeOrdinal)
    }
  }

  const selectSignalOrdinal = (ordinal: number | null) => {
    setSelectedSignalOrdinal(ordinal)
    if (ordinal === null || !result) return
    const sig = result.signals.find((item) => item.ordinal === ordinal)
    if (sig) setFocusTime(sig.time)
  }

  const openSignal = (signal: BacktestSignal) => {
    if (!result) return
    setSelectedSignalOrdinal(signal.ordinal)
    setFocusTime(signal.time)
    setDrillSignal({
      ...signal,
      key: `${result.run.runId}:${signal.ordinal}`,
      runId: result.run.runId,
      symbol: signal.symbol || result.run.symbol,
      exchange: result.run.exchange,
    })
  }

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (drillSignal || !result || newOpen || detailId || editTarget || showBatch) return
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
      const target = event.target as HTMLElement | null
      if (
        target &&
        (target.isContentEditable ||
          target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT')
      ) {
        return
      }
      if (!result.signals.length) return
      const index = result.signals.findIndex((sig) => sig.ordinal === selectedSignalOrdinal)
      const next =
        index < 0
          ? event.key === 'ArrowRight'
            ? 0
            : result.signals.length - 1
          : (index + (event.key === 'ArrowRight' ? 1 : -1) + result.signals.length) %
            result.signals.length
      const sig = result.signals[next]
      setSelectedSignalOrdinal(sig.ordinal)
      setFocusTime(sig.time)
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [result, drillSignal, selectedSignalOrdinal, newOpen, detailId, editTarget, showBatch])

  const exportCsv = () => {
    if (!result) return
    const blob = new Blob([signalsToCsv(result.signals)], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `backtest-${activeRun?.symbol ?? 'signals'}.csv`
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const runLive = () => {
    if (!activeRun) return
    toast({ title: t('bt.liveUnavailable'), type: 'info' })
    window.location.hash = '#live'
  }

  const applyPreset = (preset: PeriodPreset) => {
    const range = periodRange(preset, today)
    updateForm({ dateFrom: range.from, dateTo: range.to })
  }

  const recalcStrategy = (strategy: Strategy) => {
    selectStrategy(strategy.id)
    toast({ title: t('bt.rail.picked', { name: strategy.name }), type: 'info' })
  }

  const closeDetails = () => {
    setDetailId(null)
    if (typeof window === 'undefined') return
    const url = new URL(window.location.href)
    if (url.searchParams.has('strategy')) {
      url.searchParams.delete('strategy')
      window.history.replaceState(null, '', `${url.pathname}${url.search}${window.location.hash}`)
    }
  }

  const handleTogglePublic = async (strategy: Strategy) => {
    try {
      await updateStrategy({ id: strategy.id, is_public: !strategy.is_public })
      setStrategiesVersion((value) => value + 1)
    } catch (error) {
      toast({ title: apiErrorMessage(error), type: 'error' })
    }
  }

  const handleDeleteStrategy = async (strategy: Strategy) => {
    const generation = Boolean(strategy.generation_task_id && !strategy.active_version_hash)
    const ok = await confirmDialog({
      title: t((generation ? 'bt.gen.cancelTitle' : 'ns.deleteTitle') as TranslationKey, {
        name: strategy.name,
      }),
      message: t('ns.deleteMsg'),
      ok: t('ns.deleteOk'),
      cancel: t('ns.cancel'),
      danger: true,
      icon: 'trash',
    })
    if (!ok) return
    try {
      if (generation && strategy.generation_task_id) {
        if (strategy.generation_status === 'implementing') {
          await cancelStrategyGeneration(strategy.generation_task_id)
        } else {
          await deleteStrategyGeneration(strategy.generation_task_id)
        }
      } else {
        await deleteStrategy(strategy.id)
      }
    } catch (error) {
      toast({ title: apiErrorMessage(error), type: 'error' })
      return
    }
    setStrategiesVersion((value) => value + 1)
    setDetailId((current) => (current === strategy.id ? null : current))
    setForm((current) =>
      current.strategyId === strategy.id
        ? { ...current, strategyId: '', versionHash: '' }
        : current,
    )
    toast({ title: t('ns.deleteToast'), type: 'info' })
  }

  const handleCreated = (strategyId: string) => {
    setStrategiesVersion((value) => value + 1)
    setVersionsRefresh((value) => value + 1)
    setTab('mine')
    selectStrategy(strategyId)
    toast({ title: t('ns.savedToast'), type: 'success' })
  }

  const handleVersionSaved = (strategyId: string, versionHash: string) => {
    setStrategiesVersion((value) => value + 1)
    setVersionsRefresh((value) => value + 1)
    if (form.strategyId === strategyId && versionHash) {
      setForm((current) => ({ ...current, versionHash }))
    }
    toast({ title: t('sv.savedToast' as TranslationKey), type: 'success' })
  }

  const handleVersionActivated = (strategyId: string, versionHash: string) => {
    setStrategiesVersion((value) => value + 1)
    setVersionsRefresh((value) => value + 1)
    if (form.strategyId === strategyId) {
      setForm((current) => ({ ...current, versionHash }))
    }
  }

  const symbolIsActive = useMemo(() => symbolActiveMap(symbols), [symbols])

  const activeSymbolActive = activeRun ? symbolIsActive.get(activeRun.symbol) ?? true : true
  const canRun = Boolean(form.versionHash && launchInstruments.length) && !running
  const runBlockReason = !form.versionHash
    ? t('bt.launch.blockNoVersion')
    : form.instrumentMode === 'template'
      ? !selectedTemplate
        ? t('bt.launch.blockNoTemplate')
        : !launchInstruments.length
          ? t('bt.launch.blockTemplateEmpty')
          : null
      : t('bt.launch.blockNoSymbol')

  return (
    <div className={`backtest-mode${railOpen ? '' : ' rail-closed'}`}>
      <LaunchPanel
        strategies={strategies}
        onSelectStrategy={selectStrategy}
        versions={versions}
        versionLoading={versionLoading}
        onSelectVersion={selectVersion}
        symbols={visibleSymbols}
        templates={templates}
        onOpenTemplates={onOpenTemplates}
        showInactive={settings.showInactiveSymbols}
        onToggleInactive={() => updateSetting('showInactiveSymbols', !settings.showInactiveSymbols)}
        form={form}
        onFormChange={updateForm}
        onPreset={applyPreset}
        strategySchema={strategySchema}
        strategyParams={strategyParams}
        strategyDefaults={strategyDefaults}
        onStrategyParam={(name, value) =>
          setStrategyParams((current) => ({ ...current, [name]: value }))
        }
        onResetStrategy={() => setStrategyParams({ ...strategyDefaults })}
        indicators={indicators}
        indicatorParams={indicatorParams}
        indicatorDefaults={indicatorDefaults}
        onIndicatorParam={(alias, name, value) =>
          setIndicatorParams((current) => ({
            ...current,
            [alias]: { ...(current[alias] ?? {}), [name]: value },
          }))
        }
        onResetIndicators={() =>
          setIndicatorParams(
            Object.fromEntries(
              Object.entries(indicatorDefaults).map(([alias, values]) => [alias, { ...values }]),
            ),
          )
        }
        running={running}
        launchError={launchError}
        onRun={() => void runBacktest()}
        today={today}
        canRun={canRun}
        runBlockReason={runBlockReason}
        onHideRail={toggleRail}
      />

      <div className="bt-main">
        <div className={`bt-crumbs${showBank && runGroups.length === 0 ? ' is-bank' : ''}`}>
          <button
            type="button"
            className="bt-rail-toggle"
            aria-expanded={railOpen}
            aria-label={t((railOpen ? 'bt.rail.hide' : 'bt.rail.show') as TranslationKey)}
            title={t((railOpen ? 'bt.rail.hide' : 'bt.rail.show') as TranslationKey)}
            onClick={toggleRail}
          >
            <SidebarIcon size={15} />
          </button>
          <span className="bt-crumb-ico" aria-hidden="true">
            <ChartIcon size={14} />
          </span>
          <button
            type="button"
            className={showBank ? 'is-cur' : undefined}
            onClick={backToBank}
          >
            {t('bt.bank.title')}
          </button>
          {activeRun ? (
            <>
              <ChevronRightIcon size={11} />
              <span className="bt-crumb-cur">
                {activeRun.strategyName || activeRun.versionHash.slice(0, 12)} ·{' '}
                {batchRuns.length > 1
                  ? t('bt.batch.runsCount' as TranslationKey, { count: batchRuns.length })
                  : activeRun.symbol}
              </span>
            </>
          ) : null}
          <span className="bt-grow" />
          {runGroups.length ? (
            <select
              className="select bt-crumb-runs"
              aria-label={t('bt.batch.runsPick' as TranslationKey)}
              value={activeGroupKey}
              onChange={(event) => {
                const picked = runGroups.find((item) => item.key === event.target.value)
                if (picked) void openRun(picked.lead)
              }}
            >
              <option value="">{t('bt.batch.runsPick' as TranslationKey)}…</option>
              {runGroups.map((group) => {
                const name = group.lead.strategyName || group.lead.versionHash.slice(0, 8)
                const scope =
                  group.symbolCount > 1
                    ? t('bt.batch.runsCount' as TranslationKey, { count: group.symbolCount })
                    : group.lead.symbol
                return (
                  <option key={group.key} value={group.key}>
                    {name} · {scope} ({group.lead.dateFrom}–{group.lead.dateTo})
                  </option>
                )
              })}
            </select>
          ) : null}
          {activeRun && !runInProgress(activeRun.status) ? (
            <button
              type="button"
              className="btn sm bt-crumb-del"
              title={t('bt.deleteRun')}
              aria-label={t('bt.deleteRun')}
              disabled={deletingRunIds.has(activeRun.runId)}
              onClick={() => void removeRun(activeRun.runId)}
            >
              ×
            </button>
          ) : null}
          {activeRun ? (
            <button
              type="button"
              className="btn sm"
              onClick={backToBank}
            >
              {t('bt.results.back')}
            </button>
          ) : null}
        </div>

        {pollError ? <div className="bt-error day-error">{pollError}</div> : null}

        <div className="bt-main-scroll" ref={mainScrollRef}>
          {showBank ? (
            <StrategyBank
              strategies={strategies}
              loading={strategiesLoading}
              error={strategiesError}
              filters={filters}
              onFiltersChange={(patch) => setFilters((current) => ({ ...current, ...patch }))}
              tab={tab}
              onTabChange={setTab}
              login={login}
              onOpen={setDetailId}
              onRecalc={recalcStrategy}
              onAdd={() => setNewOpen(true)}
              onDelete={(strategy) => void handleDeleteStrategy(strategy)}
              onTogglePublic={(strategy) => void handleTogglePublic(strategy)}
              onRetry={() => setStrategiesVersion((value) => value + 1)}
              runGroups={runGroups}
              runsLoading={runsLoading}
              runsError={runsError}
              deletingRunIds={deletingRunIds}
              onOpenRun={(run) => void openRun(run)}
              onDeleteGroup={(group) => void removeRunGroup(group)}
              onRetryRuns={() => setRunsRefresh((value) => value + 1)}
            />
          ) : showBatch ? (
            <BatchResultsDashboard
              key={unifiedRuns[0]?.batchId ?? unifiedRuns[0]?.runId ?? 'batch'}
              runs={unifiedRuns}
              seed={result}
              indicatorOverrides={activeRun?.paramsSnapshot?.indicators}
              refreshRuns={refreshBatch}
            />
          ) : showProgress || showTerminal ? (
            <BacktestProgress
              run={activeRun as BacktestRun}
              cancelling={cancelling || Boolean(activeRun && cancellingRunIds.has(activeRun.runId))}
              errorText={pollError}
              onCancel={() => void cancelRun(activeRun as BacktestRun)}
              onRetry={() => void retryActiveRun(activeRun as BacktestRun)}
            />
          ) : showResults && drillSignal && result ? (
            <BatchTradeDrill
              signal={drillSignal}
              versionHash={result.run.versionHash}
              runResult={result}
              indicatorOverrides={activeRun?.paramsSnapshot?.indicators}
              onBack={() => setDrillSignal(null)}
            />
          ) : showResults ? (
            <ResultsDashboard
              result={result as BacktestResult}
              indicatorOverrides={activeRun?.paramsSnapshot?.indicators}
              quotes={quotes}
              quotesNotice={quotesNotice}
              eventsPage={eventsPage}
              eventFilter={eventFilter}
              onEventFilterChange={(patch) =>
                setEventFilter((current) => ({ ...current, ...patch }))
              }
              loadingMoreEvents={loadingMoreEvents}
              onLoadMoreEvents={() => void loadMoreEvents()}
              onSelectEvent={selectEvent}
              selectedEventOrdinal={selectedEventOrdinal}
              focusTime={focusTime}
              selectedSignalOrdinal={selectedSignalOrdinal}
              onSelectSignal={selectSignalOrdinal}
              onOpenSignal={openSignal}
              onExportCsv={() => exportCsv()}
              onRunLive={runLive}
              symbolActive={activeSymbolActive}
            />
          ) : loadingResults ? (
            <div className="bt-state glass">
              <span className="bt-spinner lg" aria-hidden="true" />
              <h3>{t('bt.state.loading')}</h3>
            </div>
          ) : activeRun && activeRun.status === 'done' ? (
            <div className="bt-state glass" role="alert">
              <span className="bt-state-ico is-error" aria-hidden="true">
                !
              </span>
              <h3>{t('bt.error')}</h3>
              {pollError ? <p>{pollError}</p> : null}
              <div className="bt-state-actions">
                <button
                  type="button"
                  className="btn primary"
                  onClick={() => {
                    const token = pollTokenRef.current + 1
                    pollTokenRef.current = token
                    setPollError(null)
                    void loadResults(activeRun, token)
                  }}
                >
                  {t('bt.state.retry')}
                </button>
              </div>
            </div>
          ) : (
            <div className="bt-state glass">
              <h3>{t('bt.state.empty')}</h3>
              <p className="bt-note">{t('bt.state.emptyHint')}</p>
            </div>
          )}
        </div>
      </div>

      <NewStrategyModal
        open={newOpen}
        onClose={() => setNewOpen(false)}
        onCreated={handleCreated}
        onStarted={() => setStrategiesVersion((value) => value + 1)}
      />
      <StrategyDetailsModal
        strategy={detailId ? strategies.find((item) => item.id === detailId) ?? null : null}
        manageable={
          detailId
            ? (() => {
                const found = strategies.find((item) => item.id === detailId)
                return Boolean(found && (found.owner === login || user?.role === 'admin'))
              })()
            : false
        }
        onClose={closeDetails}
        onRecalc={(strategy) => {
          closeDetails()
          recalcStrategy(strategy)
        }}
        onEditVersion={(strategy, baseVersion) => {
          closeDetails()
          setEditTarget({ strategy, baseVersion })
        }}
        onVersionActivated={handleVersionActivated}
        onTogglePublic={(strategy) => void handleTogglePublic(strategy)}
        onDelete={(strategy) => {
          closeDetails()
          void handleDeleteStrategy(strategy)
        }}
      />
      <EditStrategyVersionModal
        strategy={editTarget?.strategy ?? null}
        baseVersion={editTarget?.baseVersion ?? null}
        onClose={() => setEditTarget(null)}
        onSaved={handleVersionSaved}
        onStarted={() => setStrategiesVersion((value) => value + 1)}
      />
    </div>
  )
}
