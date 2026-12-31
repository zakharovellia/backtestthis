// Агрегация результатов батча (шаблонный бэктест по многим инструментам).
// Батч — это набор прогонов с общим batch_id; каждый прогон отдаётся
// существующим /api/FetchBacktestResult, а сводные метрики, средняя кривая
// капитала и объединённая таблица сигналов считаются здесь на клиенте.
import {
  boundQuoteWindow,
  compareTimestamps,
  isClosingSignal,
  type BacktestResult,
  type BacktestRunSummary,
  type BacktestSignal,
  type EquityPoint,
  type SignalSide,
} from './backtestResult'

/** Дневной батч-прогон: сводка из /api/FetchBacktestRuns + загруженный результат. */
export interface BatchRunEntry {
  run: BacktestRunSummary
  result: BacktestResult | null
  error: string | null
}

/** Сигнал батча: поля сигнала прогона + прогон и инструмент, к которым он относится. */
export interface BatchSignal extends BacktestSignal {
  key: string
  runId: string
  exchange: string | null
}

export interface BatchSummary {
  instrumentCount: number
  /** Прогоны, завершившиеся успехом (не «загружено результатов» — их может быть меньше). */
  doneCount: number
  failedCount: number
  pendingCount: number
  totalPnl: number | null
  totalReturnPct: number | null
  avgReturnPct: number | null
  totalSignals: number | null
  closedCount: number
  winRate: number | null
  profitFactor: number | null
  maxDrawdownPct: number | null
  buyCount: number
  sellCount: number
  bestSymbol: string | null
  bestReturnPct: number | null
  worstSymbol: string | null
  worstReturnPct: number | null
}

export interface BatchSignalFilter {
  symbol: string
  side: 'all' | SignalSide
  result: 'all' | 'win' | 'loss'
  query: string
  dateFrom?: string
  dateTo?: string
}

export const EMPTY_BATCH_FILTER: BatchSignalFilter = {
  symbol: 'all',
  side: 'all',
  result: 'all',
  query: '',
  dateFrom: '',
  dateTo: '',
}

export interface RunGroup {
  key: string
  batchId: string | null
  lead: BacktestRunSummary
  runs: BacktestRunSummary[]
  symbolCount: number
  totalTrades: number
  doneCount: number
  pendingCount: number
  failedCount: number
  totalReturnPct: number | null
  avgReturnPct: number | null
  status: BacktestRunSummary['status']
}

export type BatchSortKey = 'time' | 'symbol' | 'qty' | 'price' | 'realizedPnl' | 'realizedPnlPct'

export interface TimeWindow {
  from: string
  to: string
}

export interface DrillWindows {
  daily: TimeWindow
  hourly: TimeWindow
  minute: TimeWindow
}

const DAY_MS = 86_400_000
const MINUTE_MS = 60_000
/** Сколько дней дневного контекста грузим для минутного/часового разбора сигнала. */
export const DRILL_DAILY_DAYS = 240
/** Сколько дней часового контекста грузим вокруг дня сигнала. */
export const DRILL_HOURLY_DAYS = 7
/** Отступ минутного окна вокруг сигнала. */
export const DRILL_MINUTE_PAD_MIN = 30
/** Максимальная длительность минутного окна: длинный отрезок иначе не грузится. */
export const DRILL_MINUTE_MAX_DAYS = 2
/** Сколько точек средней кривой капитала отдаём в график. */
export const AGGREGATE_EQUITY_LIMIT = 1_500
/** Интервалы котировок для трёх панелей разбора. */
export const DRILL_INTERVALS = { daily: '1D', hourly: '1h', minute: '1min' } as const

function hasResult(entry: BatchRunEntry): boolean {
  return entry.result !== null && entry.run.status === 'done'
}

function kpiOf(entry: BatchRunEntry, code: string): number | null {
  const value = entry.result?.kpis[code]
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

/** Сигналы всех загруженных прогонов батча в порядке прогонов и ординалов. */
export function batchSignals(entries: BatchRunEntry[]): BatchSignal[] {
  const signals: BatchSignal[] = []
  for (const entry of entries) {
    if (!entry.result) continue
    for (const signal of entry.result.signals) {
      signals.push({
        ...signal,
        key: `${entry.run.runId}:${signal.ordinal}`,
        runId: entry.run.runId,
        symbol: signal.symbol || entry.run.symbol,
        exchange: entry.run.exchange,
      })
    }
  }
  return signals
}

/** Инструменты батча (для фильтра таблицы), включая ещё не посчитанные. */
export function batchSymbols(entries: BatchRunEntry[]): string[] {
  const symbols = new Set<string>()
  for (const entry of entries) {
    if (entry.run.symbol) symbols.add(entry.run.symbol)
  }
  return [...symbols].sort((a, b) => a.localeCompare(b))
}

/**
 * Сводка по батчу. Возврат считается по каждому инструменту отдельно
 * (равные веса и одинаковый стартовый капитал), поэтому «общая» доходность —
 * среднее RETURN_PCT, а Σ P&L — сумма NET_PROFIT. Win rate и profit factor
 * считаются по закрывающим сигналам (reduce/close/reverse) по realizedPnl.
 * Просадка берётся по уже посчитанной средней кривой капитала (`equity`),
 * потому что просадка портфеля — это просадка среднего, а не худшего прогона.
 */
export function batchSummary(entries: BatchRunEntry[], equity: EquityPoint[] = []): BatchSummary {
  const signals = batchSignals(entries)
  const loaded = entries.filter(hasResult)

  let totalPnl: number | null = null
  let bestSymbol: string | null = null
  let bestReturnPct: number | null = null
  let worstSymbol: string | null = null
  let worstReturnPct: number | null = null
  let returnSum = 0
  let returnCount = 0

  for (const entry of loaded) {
    const netProfit = kpiOf(entry, 'NET_PROFIT')
    if (netProfit !== null) totalPnl = (totalPnl ?? 0) + netProfit
    const returnPct = kpiOf(entry, 'RETURN_PCT')
    if (returnPct === null) continue
    returnSum += returnPct
    returnCount += 1
    if (bestReturnPct === null || returnPct > bestReturnPct) {
      bestReturnPct = returnPct
      bestSymbol = entry.run.symbol
    }
    if (worstReturnPct === null || returnPct < worstReturnPct) {
      worstReturnPct = returnPct
      worstSymbol = entry.run.symbol
    }
  }

  let wins = 0
  let decided = 0
  let closedCount = 0
  let buyCount = 0
  let sellCount = 0
  let grossProfit = 0
  let grossLoss = 0
  for (const sig of signals) {
    if (sig.side === 'buy') buyCount += 1
    else sellCount += 1
    if (!isClosingSignal(sig)) continue
    closedCount += 1
    if (sig.realizedPnl > 0) {
      wins += 1
      grossProfit += sig.realizedPnl
      decided += 1
    } else if (sig.realizedPnl < 0) {
      grossLoss += Math.abs(sig.realizedPnl)
      decided += 1
    }
  }

  let maxDrawdownPct: number | null = null
  for (const point of equity) {
    if (point.drawdownPct === null) continue
    maxDrawdownPct = Math.max(maxDrawdownPct ?? 0, point.drawdownPct)
  }

  return {
    instrumentCount: entries.length,
    doneCount: entries.filter((entry) => entry.run.status === 'done').length,
    failedCount: entries.filter(
      (entry) => entry.run.status === 'error' || entry.run.status === 'cancelled',
    ).length,
    pendingCount: entries.filter(
      (entry) => entry.run.status === 'pending' || entry.run.status === 'running',
    ).length,
    totalPnl,
    totalReturnPct: returnCount ? returnSum : null,
    avgReturnPct: returnCount ? returnSum / returnCount : null,
    totalSignals: loaded.length ? signals.length : null,
    closedCount,
    winRate: decided ? (wins / decided) * 100 : null,
    profitFactor: grossLoss > 0 ? grossProfit / grossLoss : null,
    maxDrawdownPct,
    buyCount,
    sellCount,
    bestSymbol,
    bestReturnPct,
    worstSymbol,
    worstReturnPct,
  }
}

interface NormalizedPoint {
  time: string
  ms: number
  value: number
  buyHold: number | null
}

function normalizedCurve(equity: EquityPoint[]): NormalizedPoint[] {
  const ordered = equity
    .filter((point) => point.datetime !== '')
    .slice()
    .sort((a, b) => compareTimestamps(a.datetime, b.datetime))
  const base = ordered[0]?.equity ?? 0
  if (!(base > 0)) return []
  const points: NormalizedPoint[] = []
  for (const point of ordered) {
    points.push({
      time: point.datetime,
      ms: Date.parse(point.datetime),
      value: (point.equity / base) * 100,
      buyHold: point.buyHoldEquity !== null ? (point.buyHoldEquity / base) * 100 : null,
    })
  }
  return points
}

function pointAfter(point: NormalizedPoint, time: string, timeMs: number): boolean {
  if (!Number.isNaN(point.ms) && !Number.isNaN(timeMs)) return point.ms > timeMs
  return point.time > time
}

function pointAtOrBefore(point: NormalizedPoint, time: string, timeMs: number): boolean {
  if (!Number.isNaN(point.ms) && !Number.isNaN(timeMs)) return point.ms <= timeMs
  return point.time <= time
}

/**
 * Средняя по инструментам кривая капитала: каждая нормируется к 100 на старте,
 * затем точки усредняются по всем инструментам, которые на этот момент уже
 * торгуются (ещё не начавшиеся прогоны не тянут среднее вниз). Просадка
 * считается по самой средней кривой — это просадка портфеля равных весов.
 */
export function aggregateEquity(
  entries: BatchRunEntry[],
  limit = AGGREGATE_EQUITY_LIMIT,
): EquityPoint[] {
  const curves: NormalizedPoint[][] = []
  for (const entry of entries) {
    const curve = entry.result ? normalizedCurve(entry.result.equity) : []
    if (curve.length) curves.push(curve)
  }
  if (!curves.length) return []

  const times = new Set<string>()
  for (const curve of curves) {
    for (const point of curve) times.add(point.time)
  }
  const ordered = [...times].sort(compareTimestamps)
  const stride = Math.max(1, Math.ceil(ordered.length / Math.max(1, limit)))
  const sampled: string[] = []
  for (let index = 0; index < ordered.length; index += stride) sampled.push(ordered[index])
  const last = ordered[ordered.length - 1]
  if (sampled[sampled.length - 1] !== last) sampled.push(last)

  const cursors = curves.map(() => 0)
  const points: EquityPoint[] = []
  let peak = 0
  for (const time of sampled) {
    const timeMs = Date.parse(time)
    let sum = 0
    let count = 0
    let buyHoldSum = 0
    let buyHoldCount = 0
    for (let index = 0; index < curves.length; index += 1) {
      const curve = curves[index]
      // Кривая могла ещё не начаться на этом штампе — тогда инструмент не учитываем.
      if (!curve.length || pointAfter(curve[0], time, timeMs)) continue
      while (
        cursors[index] + 1 < curve.length &&
        pointAtOrBefore(curve[cursors[index] + 1], time, timeMs)
      ) {
        cursors[index] += 1
      }
      const point = curve[cursors[index]]
      sum += point.value
      count += 1
      if (point.buyHold !== null) {
        buyHoldSum += point.buyHold
        buyHoldCount += 1
      }
    }
    if (!count) continue
    const equity = sum / count
    peak = Math.max(peak, equity)
    points.push({
      datetime: time,
      equity,
      buyHoldEquity: buyHoldCount ? buyHoldSum / buyHoldCount : null,
      drawdownPct: peak > 0 ? ((peak - equity) / peak) * 100 : 0,
    })
  }
  return points
}

function parseFilterBound(raw: string | undefined, endOfDay: boolean): number | null {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return null
  const iso = /^\d{4}-\d{2}-\d{2}$/.test(trimmed)
    ? `${trimmed}${endOfDay ? 'T23:59:59.999Z' : 'T00:00:00.000Z'}`
    : trimmed
  const ms = Date.parse(iso)
  return Number.isNaN(ms) ? null : ms
}

export function isBatchFilterActive(filter: BatchSignalFilter): boolean {
  return (
    filter.symbol !== 'all' ||
    filter.side !== 'all' ||
    filter.result !== 'all' ||
    filter.query.trim() !== '' ||
    (filter.dateFrom ?? '').trim() !== '' ||
    (filter.dateTo ?? '').trim() !== ''
  )
}

function hasTradeLevelFilter(filter: BatchSignalFilter): boolean {
  return filter.side !== 'all' || filter.result !== 'all' || filter.query.trim() !== ''
}

/**
 * Кривая капитала по текущему фильтру:
 * - без фильтра: полная средняя кривая портфеля (`aggregateEquity`);
 * - фильтр только по инструменту и/или датам: обрезаем и перебазируем кривые
 *   соответствующих инструментов на окно `[dateFrom, dateTo]`;
 * - фильтр по стороне/исходу/поиску: кумулятивная кривая по закрывающим сигналам
 *   отфильтрованной выборки (от базы 100).
 */
export function filteredEquity(
  entries: BatchRunEntry[],
  visibleSignals: BatchSignal[],
  filter: BatchSignalFilter,
  limit = AGGREGATE_EQUITY_LIMIT,
): EquityPoint[] {
  if (!isBatchFilterActive(filter)) {
    return aggregateEquity(entries, limit)
  }
  if (!hasTradeLevelFilter(filter)) {
    const fromMs = parseFilterBound(filter.dateFrom, false)
    const toMs = parseFilterBound(filter.dateTo, true)
    const matchingEntries: BatchRunEntry[] = []
    for (const entry of entries) {
      if (filter.symbol !== 'all' && entry.run.symbol !== filter.symbol) continue
      if (!entry.result) continue
      const sliced = entry.result.equity.filter((point) => {
        const ms = Date.parse(point.datetime)
        if (Number.isNaN(ms)) return true
        if (fromMs !== null && ms < fromMs) return false
        if (toMs !== null && ms > toMs) return false
        return true
      })
      if (!sliced.length) continue
      matchingEntries.push({
        ...entry,
        result: { ...entry.result, equity: sliced },
      })
    }
    return aggregateEquity(matchingEntries, limit)
  }

  const closing = visibleSignals
    .filter((sig) => isClosingSignal(sig))
    .slice()
    .sort((a, b) => compareTimestamps(a.time, b.time))
  if (!closing.length) return []

  const points: EquityPoint[] = []
  let eq = 100
  let peak = 100
  for (const sig of closing) {
    eq = Math.max(0.01, eq * (1 + sig.realizedPnlPct / 100))
    peak = Math.max(peak, eq)
    points.push({
      datetime: sig.time,
      equity: eq,
      buyHoldEquity: null,
      drawdownPct: peak > 0 ? ((peak - eq) / peak) * 100 : 0,
    })
  }
  return points
}

/**
 * Сводные метрики по текущему фильтру: при пустом фильтре идентичны `batchSummary`,
 * при активном фильтре пересчитываются ровно по `visibleSignals` и `equity`.
 */
export function filteredBatchSummary(
  entries: BatchRunEntry[],
  visibleSignals: BatchSignal[],
  equity: EquityPoint[],
  filter: BatchSignalFilter,
): BatchSummary {
  if (!isBatchFilterActive(filter)) {
    return batchSummary(entries, equity)
  }
  const base = batchSummary(entries, equity)
  let totalPnl = 0
  let closedCount = 0
  let wins = 0
  let decided = 0
  let buyCount = 0
  let sellCount = 0
  let grossProfit = 0
  let grossLoss = 0
  const symbolReturn = new Map<string, number>()
  const visibleSymbols = new Set<string>()

  for (const sig of visibleSignals) {
    if (sig.symbol) visibleSymbols.add(sig.symbol)
    if (sig.side === 'buy') buyCount += 1
    else sellCount += 1
    if (!isClosingSignal(sig)) continue
    closedCount += 1
    totalPnl += sig.realizedPnl
    symbolReturn.set(sig.symbol, (symbolReturn.get(sig.symbol) ?? 0) + sig.realizedPnlPct)
    if (sig.realizedPnl > 0) {
      wins += 1
      grossProfit += sig.realizedPnl
      decided += 1
    } else if (sig.realizedPnl < 0) {
      grossLoss += Math.abs(sig.realizedPnl)
      decided += 1
    }
  }

  let bestSymbol: string | null = null
  let bestReturnPct: number | null = null
  let worstSymbol: string | null = null
  let worstReturnPct: number | null = null
  let returnSum = 0
  let returnCount = 0

  for (const [sym, ret] of symbolReturn) {
    returnSum += ret
    returnCount += 1
    if (bestReturnPct === null || ret > bestReturnPct) {
      bestReturnPct = ret
      bestSymbol = sym
    }
    if (worstReturnPct === null || ret < worstReturnPct) {
      worstReturnPct = ret
      worstSymbol = sym
    }
  }

  // Если фильтр только по инструменту/датам, считаем доходность каждого
  // подходящего инструмента по его обрезанной кривой капитала (сложный процент),
  // чтобы суммарная доходность была честной суммой процентов по инструментам.
  let totalReturnPct: number | null = returnCount ? returnSum : null
  let avgReturnPct: number | null = returnCount ? returnSum / returnCount : null
  if (!hasTradeLevelFilter(filter)) {
    const fromMs = parseFilterBound(filter.dateFrom, false)
    const toMs = parseFilterBound(filter.dateTo, true)
    let curveReturnSum = 0
    let curveReturnCount = 0
    for (const entry of entries) {
      if (filter.symbol !== 'all' && entry.run.symbol !== filter.symbol) continue
      if (!entry.result) continue
      const sliced = entry.result.equity.filter((point) => {
        const ms = Date.parse(point.datetime)
        if (Number.isNaN(ms)) return true
        if (fromMs !== null && ms < fromMs) return false
        if (toMs !== null && ms > toMs) return false
        return true
      })
      if (sliced.length >= 2 && sliced[0].equity > 0) {
        const first = sliced[0].equity
        const last = sliced[sliced.length - 1].equity
        curveReturnSum += ((last - first) / first) * 100
        curveReturnCount += 1
      }
    }
    if (curveReturnCount > 0) {
      totalReturnPct = curveReturnSum
      avgReturnPct = curveReturnSum / curveReturnCount
    } else if (equity.length >= 2) {
      const first = equity[0].equity
      const last = equity[equity.length - 1].equity
      if (first > 0) {
        avgReturnPct = ((last - first) / first) * 100
        totalReturnPct = avgReturnPct
      }
    }
  }

  let maxDrawdownPct: number | null = null
  for (const point of equity) {
    if (point.drawdownPct === null) continue
    maxDrawdownPct = Math.max(maxDrawdownPct ?? 0, point.drawdownPct)
  }

  const instrumentCount =
    filter.symbol !== 'all'
      ? 1
      : visibleSymbols.size || entries.filter((e) => e.run.status === 'done').length

  return {
    ...base,
    instrumentCount,
    totalPnl: closedCount > 0 ? totalPnl : visibleSignals.length > 0 ? 0 : null,
    totalReturnPct,
    avgReturnPct,
    totalSignals: visibleSignals.length,
    closedCount,
    winRate: decided ? (wins / decided) * 100 : null,
    profitFactor: grossLoss > 0 ? grossProfit / grossLoss : null,
    maxDrawdownPct,
    buyCount,
    sellCount,
    bestSymbol,
    bestReturnPct,
    worstSymbol,
    worstReturnPct,
  }
}

function groupStatusOf(runs: BacktestRunSummary[]): {
  doneCount: number
  pendingCount: number
  failedCount: number
  totalReturnPct: number | null
  avgReturnPct: number | null
  status: BacktestRunSummary['status']
} {
  let doneCount = 0
  let pendingCount = 0
  let runningCount = 0
  let failedCount = 0
  let returnSum = 0
  let returnCount = 0
  for (const run of runs) {
    if (run.status === 'done') {
      doneCount += 1
      if (run.netProfitPct !== null && Number.isFinite(run.netProfitPct)) {
        returnSum += run.netProfitPct
        returnCount += 1
      }
    } else if (run.status === 'running') {
      pendingCount += 1
      runningCount += 1
    } else if (run.status === 'pending') {
      pendingCount += 1
    } else {
      failedCount += 1
    }
  }
  let status: BacktestRunSummary['status'] = runs[0]?.status ?? 'pending'
  if (runningCount > 0) status = 'running'
  else if (pendingCount > 0) status = 'pending'
  else if (doneCount > 0) status = 'done'
  return {
    doneCount,
    pendingCount,
    failedCount,
    totalReturnPct: returnCount > 0 ? returnSum : null,
    avgReturnPct: returnCount > 0 ? returnSum / returnCount : null,
    status,
  }
}

/** Группирует список прогонов по batchId (для компактного селекта и вкладки прогонов). */
export function groupRunBatches(runs: BacktestRunSummary[]): RunGroup[] {
  const groups: RunGroup[] = []
  const byBatch = new Map<string, RunGroup>()
  for (const run of runs) {
    if (run.batchId) {
      const existing = byBatch.get(run.batchId)
      if (existing) {
        existing.runs.push(run)
        existing.symbolCount = existing.runs.length
        existing.totalTrades += run.tradeCount ?? 0
        continue
      }
      const group: RunGroup = {
        key: `batch:${run.batchId}`,
        batchId: run.batchId,
        lead: run,
        runs: [run],
        symbolCount: 1,
        totalTrades: run.tradeCount ?? 0,
        doneCount: 0,
        pendingCount: 0,
        failedCount: 0,
        totalReturnPct: null,
        avgReturnPct: null,
        status: run.status,
      }
      byBatch.set(run.batchId, group)
      groups.push(group)
    } else {
      groups.push({
        key: `run:${run.runId}`,
        batchId: null,
        lead: run,
        runs: [run],
        symbolCount: 1,
        totalTrades: run.tradeCount ?? 0,
        doneCount: 0,
        pendingCount: 0,
        failedCount: 0,
        totalReturnPct: null,
        avgReturnPct: null,
        status: run.status,
      })
    }
  }
  for (const group of groups) {
    Object.assign(group, groupStatusOf(group.runs))
  }
  return groups
}

function signalMatchesQuery(signal: BatchSignal, query: string): boolean {
  const needle = query.trim().toLowerCase()
  if (!needle) return true
  return [signal.symbol, signal.side, signal.action, signal.time, signal.reason].some((value) =>
    value.toLowerCase().includes(needle),
  )
}

export function filterBatchSignals(
  signals: BatchSignal[],
  filter: BatchSignalFilter,
): BatchSignal[] {
  const fromMs = parseFilterBound(filter.dateFrom, false)
  const toMs = parseFilterBound(filter.dateTo, true)
  return signals.filter((signal) => {
    if (filter.symbol !== 'all' && signal.symbol !== filter.symbol) return false
    if (filter.side !== 'all' && signal.side !== filter.side) return false
    if (filter.result === 'win' && signal.realizedPnl <= 0) return false
    if (filter.result === 'loss' && signal.realizedPnl >= 0) return false
    if (fromMs !== null || toMs !== null) {
      const ms = Date.parse(signal.time)
      if (!Number.isNaN(ms)) {
        if (fromMs !== null && ms < fromMs) return false
        if (toMs !== null && ms > toMs) return false
      }
    }
    return signalMatchesQuery(signal, filter.query)
  })
}

export function sortBatchSignals(
  signals: BatchSignal[],
  key: BatchSortKey,
  direction: 'asc' | 'desc',
): BatchSignal[] {
  const sign = direction === 'asc' ? 1 : -1
  return signals.slice().sort((a, b) => {
    let delta = 0
    if (key === 'realizedPnlPct') delta = a.realizedPnlPct - b.realizedPnlPct
    else if (key === 'realizedPnl') delta = a.realizedPnl - b.realizedPnl
    else if (key === 'qty') delta = a.qty - b.qty
    else if (key === 'price') delta = a.price - b.price
    else if (key === 'symbol') delta = a.symbol.localeCompare(b.symbol)
    else delta = compareTimestamps(a.time, b.time)
    if (delta !== 0) return delta * sign
    // Детерминированный порядок при равных значениях: сначала время сигнала, затем ключ.
    const byTime = compareTimestamps(a.time, b.time)
    return byTime !== 0 ? byTime : a.key.localeCompare(b.key)
  })
}

/**
 * Окна котировок для разбора сигнала: дневка (контекст), часовик вокруг дня
 * сигнала и минутка вокруг самого сигнала (или отрезка [time, endTime]).
 * null — если штамп времени некорректен.
 */
export function drillWindows(time: string, endTime?: string): DrillWindows | null {
  const start = Date.parse(time)
  if (Number.isNaN(start)) return null
  const parsedEnd = endTime ? Date.parse(endTime) : NaN
  const end = Number.isNaN(parsedEnd) || parsedEnd < start ? start : parsedEnd

  const startDay = Math.floor(start / DAY_MS) * DAY_MS
  const endDay = Math.floor(end / DAY_MS) * DAY_MS
  const endDayEnd = endDay + DAY_MS - 1000
  const minuteStart = start - DRILL_MINUTE_PAD_MIN * MINUTE_MS
  const minuteEnd = Math.min(
    end + DRILL_MINUTE_PAD_MIN * MINUTE_MS,
    minuteStart + DRILL_MINUTE_MAX_DAYS * DAY_MS,
  )

  return {
    daily: boundQuoteWindow(
      {
        from: new Date(startDay - DRILL_DAILY_DAYS * DAY_MS).toISOString(),
        to: new Date(endDayEnd).toISOString(),
      },
      DRILL_INTERVALS.daily,
    ),
    hourly: boundQuoteWindow(
      {
        from: new Date(startDay - DRILL_HOURLY_DAYS * DAY_MS).toISOString(),
        to: new Date(endDayEnd).toISOString(),
      },
      DRILL_INTERVALS.hourly,
    ),
    minute: boundQuoteWindow(
      {
        from: new Date(minuteStart).toISOString(),
        to: new Date(minuteEnd).toISOString(),
      },
      DRILL_INTERVALS.minute,
    ),
  }
}

/**
 * Пул с ограничением параллелизма: батч из десятков прогонов нельзя тянуть
 * одним Promise.all, иначе браузер открывает столько запросов, сколько
 * инструментов. Порядок результатов совпадает с порядком входных элементов.
 */
export async function mapLimit<T, R>(
  items: T[],
  limit: number,
  task: (item: T, index: number) => Promise<R>,
): Promise<R[]> {
  const results = new Array<R>(items.length)
  const size = Math.max(1, Math.min(Math.floor(limit) || 1, items.length))
  let next = 0
  const workers = Array.from({ length: size }, async () => {
    for (;;) {
      const index = next
      next += 1
      if (index >= items.length) return
      results[index] = await task(items[index], index)
    }
  })
  await Promise.all(workers)
  return results
}
