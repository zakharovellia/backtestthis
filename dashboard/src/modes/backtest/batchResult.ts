// Агрегация результатов батча (шаблонный бэктест по многим инструментам).
// Батч — это набор прогонов с общим batch_id; каждый прогон отдаётся
// существующим /api/FetchBacktestResult, а сводные метрики, средняя кривая
// капитала и объединённая таблица сделок считаются здесь на клиенте.
import {
  boundQuoteWindow,
  compareTimestamps,
  type BacktestResult,
  type BacktestRunSummary,
  type BacktestSide,
  type BacktestTrade,
  type EquityPoint,
} from './backtestResult'

/** Дневной батч-прогон: сводка из /api/FetchBacktestRuns + загруженный результат. */
export interface BatchRunEntry {
  run: BacktestRunSummary
  result: BacktestResult | null
  error: string | null
}

/** Сделка батча: поля сделки прогона + прогон и инструмент, к которым она относится. */
export interface BatchTrade extends BacktestTrade {
  key: string
  runId: string
  symbol: string
  exchange: string | null
  timeframe: string
}

export interface BatchSummary {
  instrumentCount: number
  /** Прогоны, завершившиеся успехом (не «загружено результатов» — их может быть меньше). */
  doneCount: number
  failedCount: number
  pendingCount: number
  totalPnl: number | null
  avgReturnPct: number | null
  totalTrades: number | null
  winRate: number | null
  profitFactor: number | null
  maxDrawdownPct: number | null
  longCount: number
  shortCount: number
  bestSymbol: string | null
  bestReturnPct: number | null
  worstSymbol: string | null
  worstReturnPct: number | null
}

export interface BatchTradeFilter {
  symbol: string
  side: 'all' | BacktestSide
  result: 'all' | 'win' | 'loss'
  query: string
}

export const EMPTY_BATCH_FILTER: BatchTradeFilter = {
  symbol: 'all',
  side: 'all',
  result: 'all',
  query: '',
}

export type BatchSortKey = 'entryTime' | 'exitTime' | 'symbol' | 'pnlPct' | 'pnlAbs' | 'bars'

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
/** Сколько дней дневного контекста грузим для минутного/часового разбора сделки. */
export const DRILL_DAILY_DAYS = 240
/** Сколько дней часового контекста грузим вокруг дня входа. */
export const DRILL_HOURLY_DAYS = 7
/** Отступ минутного окна вокруг сделки. */
export const DRILL_MINUTE_PAD_MIN = 30
/** Максимальная длительность минутного окна: длинная сделка иначе не грузится. */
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

/** Сделки всех загруженных прогонов батча в порядке прогонов и ординалов. */
export function batchTrades(entries: BatchRunEntry[]): BatchTrade[] {
  const trades: BatchTrade[] = []
  for (const entry of entries) {
    if (!entry.result) continue
    for (const trade of entry.result.trades) {
      trades.push({
        ...trade,
        key: `${entry.run.runId}:${trade.ordinal}`,
        runId: entry.run.runId,
        symbol: trade.symbol || entry.run.symbol,
        exchange: entry.run.exchange,
        timeframe: entry.run.timeframe,
      })
    }
  }
  return trades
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
 * считаются по фактическим сделкам, как в движке: прибыль/убыток — по pnl_abs.
 * Просадка берётся по уже посчитанной средней кривой капитала (`equity`),
 * потому что просадка портфеля — это просадка среднего, а не худшего прогона.
 */
export function batchSummary(entries: BatchRunEntry[], equity: EquityPoint[] = []): BatchSummary {
  const trades = batchTrades(entries)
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
  let longCount = 0
  let shortCount = 0
  let grossProfit = 0
  let grossLoss = 0
  for (const trade of trades) {
    if (trade.side === 'long') longCount += 1
    else shortCount += 1
    if (trade.pnlAbs > 0) {
      wins += 1
      grossProfit += trade.pnlAbs
      decided += 1
    } else if (trade.pnlAbs < 0) {
      grossLoss += Math.abs(trade.pnlAbs)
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
    avgReturnPct: returnCount ? returnSum / returnCount : null,
    totalTrades: loaded.length ? trades.length : null,
    winRate: decided ? (wins / decided) * 100 : null,
    profitFactor: grossLoss > 0 ? grossProfit / grossLoss : null,
    maxDrawdownPct,
    longCount,
    shortCount,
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

function tradeMatchesQuery(trade: BatchTrade, query: string): boolean {
  const needle = query.trim().toLowerCase()
  if (!needle) return true
  return [
    trade.symbol,
    trade.timeframe,
    trade.side,
    trade.entryTime,
    trade.exitTime,
    trade.entryReason,
    trade.exitReason,
  ].some((value) => value.toLowerCase().includes(needle))
}

export function filterBatchTrades(
  trades: BatchTrade[],
  filter: BatchTradeFilter,
): BatchTrade[] {
  return trades.filter((trade) => {
    if (filter.symbol !== 'all' && trade.symbol !== filter.symbol) return false
    if (filter.side !== 'all' && trade.side !== filter.side) return false
    if (filter.result === 'win' && trade.pnlAbs <= 0) return false
    if (filter.result === 'loss' && trade.pnlAbs >= 0) return false
    return tradeMatchesQuery(trade, filter.query)
  })
}

export function sortBatchTrades(
  trades: BatchTrade[],
  key: BatchSortKey,
  direction: 'asc' | 'desc',
): BatchTrade[] {
  const sign = direction === 'asc' ? 1 : -1
  return trades.slice().sort((a, b) => {
    let delta = 0
    if (key === 'pnlPct') delta = a.pnlPct - b.pnlPct
    else if (key === 'pnlAbs') delta = a.pnlAbs - b.pnlAbs
    else if (key === 'bars') delta = (a.bars ?? 0) - (b.bars ?? 0)
    else if (key === 'symbol') delta = a.symbol.localeCompare(b.symbol)
    else if (key === 'exitTime') delta = compareTimestamps(a.exitTime, b.exitTime)
    else delta = compareTimestamps(a.entryTime, b.entryTime)
    if (delta !== 0) return delta * sign
    // Детерминированный порядок при равных значениях: сначала время входа, затем ключ сделки.
    const byEntry = compareTimestamps(a.entryTime, b.entryTime)
    return byEntry !== 0 ? byEntry : a.key.localeCompare(b.key)
  })
}

/**
 * Окна котировок для разбора сделки: дневка (контекст), часовик вокруг дня
 * входа и минутка вокруг самой сделки. Минутка ограничена DRILL_MINUTE_MAX_DAYS:
 * иначе длинная сделка не влезает в лимит баров /api/FetchQuotes.
 * null — если штампы времени некорректны.
 */
export function drillWindows(entryTime: string, exitTime: string): DrillWindows | null {
  const entry = Date.parse(entryTime)
  if (Number.isNaN(entry)) return null
  const parsedExit = Date.parse(exitTime)
  const exit = Number.isNaN(parsedExit) || parsedExit < entry ? entry : parsedExit

  const entryDay = Math.floor(entry / DAY_MS) * DAY_MS
  const exitDay = Math.floor(exit / DAY_MS) * DAY_MS
  const exitDayEnd = exitDay + DAY_MS - 1000
  const minuteStart = entry - DRILL_MINUTE_PAD_MIN * MINUTE_MS
  const minuteEnd = Math.min(
    exit + DRILL_MINUTE_PAD_MIN * MINUTE_MS,
    minuteStart + DRILL_MINUTE_MAX_DAYS * DAY_MS,
  )

  return {
    daily: boundQuoteWindow(
      {
        from: new Date(entryDay - DRILL_DAILY_DAYS * DAY_MS).toISOString(),
        to: new Date(exitDayEnd).toISOString(),
      },
      DRILL_INTERVALS.daily,
    ),
    hourly: boundQuoteWindow(
      {
        from: new Date(entryDay - DRILL_HOURLY_DAYS * DAY_MS).toISOString(),
        to: new Date(exitDayEnd).toISOString(),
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
