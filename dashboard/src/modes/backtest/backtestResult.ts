export type BacktestStatus = 'pending' | 'running' | 'done' | 'error' | 'cancelled'
export type BacktestSide = 'long' | 'short'

export type BacktestMarkerKind =
  | 'entry_market'
  | 'entry_break'
  | 'entry_touch'
  | 'exit_tp'
  | 'exit_sl'
  | 'exit_timeout'
  | 'move_sl_be'
  | 'trail'

export type BacktestEventKind =
  | 'setup_armed'
  | 'setup_reset'
  | 'trigger_armed'
  | 'entry_skipped'
  | BacktestMarkerKind

export type LogGroup = 'entry' | 'exit' | 'stop' | 'be' | 'timeout' | 'note'

export const LOG_GROUPS: LogGroup[] = ['entry', 'exit', 'stop', 'be', 'timeout', 'note']

export const MARKER_KINDS: BacktestMarkerKind[] = [
  'entry_market',
  'entry_break',
  'entry_touch',
  'exit_tp',
  'exit_sl',
  'exit_timeout',
  'move_sl_be',
  'trail',
]

export const EVENT_KINDS: BacktestEventKind[] = [
  'setup_armed',
  'setup_reset',
  'trigger_armed',
  'entry_skipped',
  ...MARKER_KINDS,
]

export interface BacktestRunSummary {
  runId: string
  batchId: string | null
  batchOrdinal: number | null
  strategyId: string | null
  strategyName: string
  versionHash: string
  symbol: string
  exchange: string | null
  timeframe: string
  dateFrom: string
  dateTo: string
  status: BacktestStatus
  netProfitPct: number | null
  tradeCount: number | null
  createdAt: string
  startedAt: string | null
  finishedAt: string | null
}

export interface BacktestParamsSnapshot {
  strategy: Record<string, unknown>
  indicators: Record<string, Record<string, unknown>>
}

export interface BacktestRun extends BacktestRunSummary {
  initialCapital: number
  positionSizePct: number
  commissionPct: number
  slippagePct: number
  paramsSnapshot: BacktestParamsSnapshot
  progressCompleted: number
  progressTotal: number
  stage: string | null
  error: string | null
}

export interface EquityPoint {
  datetime: string
  equity: number
  buyHoldEquity: number | null
  drawdownPct: number | null
}

export interface BacktestTrade {
  id: string
  ordinal: number
  symbol: string
  side: BacktestSide
  qty: number
  entryTime: string
  entryPrice: number
  entryReason: string
  exitTime: string
  exitPrice: number
  exitReason: string
  pnlAbs: number
  pnlPct: number
  bars: number | null
  maePct: number | null
  mfePct: number | null
}

export interface WavePoint {
  time: string
  price: number
}

export interface WaveSegment {
  ordinal: number
  side: BacktestSide
  status: string
  armedAt: string
  endedAt: string
  p1: WavePoint
  n1: WavePoint
  p2: WavePoint
  n2: WavePoint
  waveEndPrice: number | null
  neckEndPrice: number | null
  triggerPrice: number | null
  invalidationReason: string | null
}

export interface WaveLines {
  zigzag: WavePoint[]
  wave: WavePoint[]
  neck: WavePoint[]
  trigger: WavePoint[]
}

export interface BacktestMarker {
  ordinal: number
  time: string
  kind: BacktestMarkerKind
  side: BacktestSide
  tradeOrdinal: number | null
  price: number
  stopLoss: number | null
  takeProfit: number | null
  qty: number | null
  message: string
}

export interface BacktestEvent {
  ordinal: number
  time: string
  kind: BacktestEventKind
  isMarker: boolean
  side: BacktestSide
  tradeOrdinal: number | null
  message: string
  price: number | null
  stopLoss: number | null
  takeProfit: number | null
  qty: number | null
  payload: Record<string, unknown>
}

export interface EventsPage {
  items: BacktestEvent[]
  total: number
  limit: number
  nextCursor: number | null
}

export interface BacktestMonthlyReturn {
  month: string
  returnPct: number
}

export interface BacktestPnlBucket {
  fromPct: number
  toPct: number
  count: number
}

export type BacktestKpis = Record<string, number | null>

export interface BacktestResult {
  run: BacktestRunSummary
  kpis: BacktestKpis
  equity: EquityPoint[]
  trades: BacktestTrade[]
  waveSegments: WaveSegment[]
  waveSegmentsTruncated: boolean
  markers: BacktestMarker[]
  markersTruncated: boolean
  eventsPage: EventsPage
  monthlyReturns: BacktestMonthlyReturn[]
  pnlHistogram: BacktestPnlBucket[]
}

export interface TradeFilterState {
  side: 'all' | BacktestSide
  result: 'all' | 'win' | 'loss'
}

export interface EventFilterState {
  groups: LogGroup[]
  side: 'all' | BacktestSide
  query: string
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function optionalText(value: unknown): string | null {
  return typeof value === 'string' && value !== '' ? value : null
}

function numberValue(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && value.trim() !== '') {
    const parsed = Number(value)
    return Number.isFinite(parsed) ? parsed : null
  }
  return null
}

function numberOr(value: unknown, fallback: number): number {
  return numberValue(value) ?? fallback
}

export function parseBacktestStatus(value: unknown): BacktestStatus {
  switch (value) {
    case 'pending':
    case 'running':
    case 'done':
    case 'error':
    case 'cancelled':
      return value
    case undefined:
    case null:
    case '':
      return 'pending'
    default:
      return 'error'
  }
}

export function parseSide(value: unknown, fallback: BacktestSide = 'long'): BacktestSide {
  return value === 'short' ? 'short' : value === 'long' ? 'long' : fallback
}

export function parseMarkerKind(value: unknown): BacktestMarkerKind {
  return MARKER_KINDS.includes(value as BacktestMarkerKind)
    ? (value as BacktestMarkerKind)
    : 'entry_break'
}

export function parseEventKind(value: unknown): BacktestEventKind {
  return EVENT_KINDS.includes(value as BacktestEventKind)
    ? (value as BacktestEventKind)
    : 'setup_armed'
}

function parseWavePoint(value: unknown): WavePoint {
  const raw = isRecord(value) ? value : {}
  return { time: text(raw.time), price: numberOr(raw.price, 0) }
}

function parseRunSummary(raw: unknown): BacktestRunSummary {
  const record = isRecord(raw) ? raw : {}
  return {
    runId: text(record.run_id),
    batchId: optionalText(record.batch_id),
    batchOrdinal: numberValue(record.batch_ordinal),
    strategyId: optionalText(record.strategy_id),
    strategyName: text(record.strategy_name),
    versionHash: text(record.version_hash),
    symbol: text(record.symbol),
    exchange: optionalText(record.exchange),
    timeframe: text(record.timeframe),
    dateFrom: text(record.date_from),
    dateTo: text(record.date_to),
    status: parseBacktestStatus(record.status),
    netProfitPct: numberValue(record.net_profit_pct),
    tradeCount: numberValue(record.trade_count),
    createdAt: text(record.created_at),
    startedAt: optionalText(record.started_at),
    finishedAt: optionalText(record.finished_at),
  }
}

function parseParamsSnapshot(raw: unknown): BacktestParamsSnapshot {
  const record = isRecord(raw) ? raw : {}
  const strategy = isRecord(record.strategy) ? record.strategy : {}
  const indicators: Record<string, Record<string, unknown>> = {}
  if (isRecord(record.indicators)) {
    for (const [alias, params] of Object.entries(record.indicators)) {
      if (isRecord(params)) indicators[alias] = params
    }
  }
  return { strategy, indicators }
}

export function parseBacktestRun(raw: unknown): BacktestRun {
  const record = isRecord(raw) ? raw : {}
  return {
    ...parseRunSummary(raw),
    initialCapital: numberOr(record.initial_capital, 0),
    positionSizePct: numberOr(record.position_size_pct, 0),
    commissionPct: numberOr(record.commission_pct, 0),
    slippagePct: numberOr(record.slippage_pct, 0),
    paramsSnapshot: parseParamsSnapshot(record.params_snapshot),
    progressCompleted: numberOr(record.progress_completed, 0),
    progressTotal: numberOr(record.progress_total, 0),
    stage: optionalText(record.stage),
    error: optionalText(record.error),
  }
}

export function parseBacktestRuns(raw: unknown): BacktestRunSummary[] {
  const list = isRecord(raw) && Array.isArray(raw.runs) ? raw.runs : []
  return list.map((item) => parseRunSummary(item))
}

export function parseKpis(raw: unknown): BacktestKpis {
  const kpis: BacktestKpis = {}
  if (Array.isArray(raw)) {
    for (const item of raw) {
      if (!isRecord(item)) continue
      const code = text(item.code)
      if (code) kpis[code] = numberValue(item.value)
    }
    return kpis
  }
  if (isRecord(raw)) {
    for (const [code, value] of Object.entries(raw)) {
      kpis[code] = numberValue(value)
    }
  }
  return kpis
}

export function parseEquity(raw: unknown): EquityPoint[] {
  const list = Array.isArray(raw) ? raw : []
  const points: EquityPoint[] = []
  for (const item of list) {
    if (!isRecord(item)) continue
    const datetime = text(item.datetime)
    const equity = numberValue(item.equity)
    if (!datetime || equity === null) continue
    points.push({
      datetime,
      equity,
      buyHoldEquity: numberValue(item.buy_hold_equity),
      drawdownPct: numberValue(item.drawdown_pct),
    })
  }
  return points
}

export function parseTrades(raw: unknown): BacktestTrade[] {
  const list = Array.isArray(raw) ? raw : []
  const trades: BacktestTrade[] = []
  for (const item of list) {
    if (!isRecord(item)) continue
    const id = text(item.id)
    const entryTime = text(item.entry_time)
    if (!id && !entryTime) continue
    trades.push({
      id,
      ordinal: numberValue(item.ordinal) ?? trades.length + 1,
      symbol: text(item.symbol),
      side: parseSide(item.side),
      qty: numberOr(item.qty, 0),
      entryTime,
      entryPrice: numberOr(item.entry_price, 0),
      entryReason: text(item.entry_reason),
      exitTime: text(item.exit_time),
      exitPrice: numberOr(item.exit_price, 0),
      exitReason: text(item.exit_reason),
      pnlAbs: numberOr(item.pnl_abs, 0),
      pnlPct: numberOr(item.pnl_pct, 0),
      bars: numberValue(item.bars),
      maePct: numberValue(item.mae_pct),
      mfePct: numberValue(item.mfe_pct),
    })
  }
  return trades
}

export function parseWaveSegments(raw: unknown): WaveSegment[] {
  const list = Array.isArray(raw) ? raw : []
  const segments: WaveSegment[] = []
  for (const item of list) {
    if (!isRecord(item)) continue
    segments.push({
      ordinal: numberValue(item.ordinal) ?? segments.length + 1,
      side: parseSide(item.side),
      status: text(item.status) || 'armed',
      armedAt: text(item.armed_at),
      endedAt: text(item.ended_at),
      p1: parseWavePoint(item.p1),
      n1: parseWavePoint(item.n1),
      p2: parseWavePoint(item.p2),
      n2: parseWavePoint(item.n2),
      waveEndPrice: numberValue(item.wave_end_price),
      neckEndPrice: numberValue(item.neck_end_price),
      triggerPrice: numberValue(item.trigger_price),
      invalidationReason: optionalText(item.invalidation_reason),
    })
  }
  return segments
}

export function parseMarkers(raw: unknown): BacktestMarker[] {
  const list = Array.isArray(raw) ? raw : []
  const markers: BacktestMarker[] = []
  for (const item of list) {
    if (!isRecord(item)) continue
    const time = text(item.time)
    if (!time) continue
    markers.push({
      ordinal: numberValue(item.ordinal) ?? markers.length + 1,
      time,
      kind: parseMarkerKind(item.kind),
      side: parseSide(item.side),
      tradeOrdinal: numberValue(item.trade_ordinal),
      price: numberOr(item.price, 0),
      stopLoss: numberValue(item.stop_loss),
      takeProfit: numberValue(item.take_profit),
      qty: numberValue(item.qty),
      message: text(item.message),
    })
  }
  return markers
}

function parseEvent(raw: unknown): BacktestEvent | null {
  if (!isRecord(raw)) return null
  const time = text(raw.time)
  if (!time) return null
  return {
    ordinal: numberValue(raw.ordinal) ?? 0,
    time,
    kind: parseEventKind(raw.kind),
    isMarker: raw.is_marker === true,
    side: parseSide(raw.side),
    tradeOrdinal: numberValue(raw.trade_ordinal),
    message: text(raw.message),
    price: numberValue(raw.price),
    stopLoss: numberValue(raw.stop_loss),
    takeProfit: numberValue(raw.take_profit),
    qty: numberValue(raw.qty),
    payload: isRecord(raw.payload) ? raw.payload : {},
  }
}

export function parseEventsPage(raw: unknown): EventsPage {
  const record = isRecord(raw) ? raw : {}
  const list = Array.isArray(record.items) ? record.items : []
  const items: BacktestEvent[] = []
  for (const item of list) {
    const event = parseEvent(item)
    if (event) items.push(event)
  }
  return {
    items,
    total: numberOr(record.total, items.length),
    limit: numberOr(record.limit, 100),
    nextCursor: numberValue(record.next_cursor),
  }
}

export function parseMonthlyReturns(raw: unknown): BacktestMonthlyReturn[] {
  const list = Array.isArray(raw) ? raw : []
  const months: BacktestMonthlyReturn[] = []
  for (const item of list) {
    if (!isRecord(item)) continue
    const month = text(item.month)
    if (!month) continue
    months.push({ month, returnPct: numberOr(item.return_pct, 0) })
  }
  return months
}

export function parsePnlHistogram(raw: unknown): BacktestPnlBucket[] {
  const list = Array.isArray(raw) ? raw : []
  const buckets: BacktestPnlBucket[] = []
  for (const item of list) {
    if (!isRecord(item)) continue
    buckets.push({
      fromPct: numberOr(item.from_pct, 0),
      toPct: numberOr(item.to_pct, 0),
      count: numberOr(item.count, 0),
    })
  }
  return buckets
}

export function parseBacktestResult(raw: unknown): BacktestResult {
  const record = isRecord(raw) ? raw : {}
  return {
    run: parseRunSummary(record.run),
    kpis: parseKpis(record.kpis),
    equity: parseEquity(record.equity),
    trades: parseTrades(record.trades),
    waveSegments: parseWaveSegments(record.wave_segments),
    waveSegmentsTruncated: record.wave_segments_truncated === true,
    markers: parseMarkers(record.markers),
    markersTruncated: record.markers_truncated === true,
    eventsPage: parseEventsPage(record.events_page),
    monthlyReturns: parseMonthlyReturns(record.monthly_returns),
    pnlHistogram: parsePnlHistogram(record.pnl_histogram),
  }
}

export function mergeEventsPage(previous: EventsPage, next: EventsPage): EventsPage {
  const seen = new Set(previous.items.map((item) => item.ordinal))
  const items = previous.items.slice()
  for (const item of next.items) {
    if (seen.has(item.ordinal)) continue
    seen.add(item.ordinal)
    items.push(item)
  }
  return { items, total: next.total, limit: next.limit, nextCursor: next.nextCursor }
}

export function runIsTerminal(status: BacktestStatus): boolean {
  return status === 'done' || status === 'error' || status === 'cancelled'
}

export function runInProgress(status: BacktestStatus): boolean {
  return status === 'pending' || status === 'running'
}

export function progressPercent(run: {
  progressCompleted: number
  progressTotal: number
}): number | null {
  if (run.progressTotal <= 0) return null
  return Math.min(100, Math.max(0, (run.progressCompleted / run.progressTotal) * 100))
}

export function eventGroup(kind: BacktestEventKind): LogGroup {
  switch (kind) {
    case 'entry_market':
    case 'entry_break':
    case 'entry_touch':
    case 'trigger_armed':
    case 'entry_skipped':
      return 'entry'
    case 'exit_tp':
    case 'exit_sl':
      return 'exit'
    case 'trail':
      return 'stop'
    case 'move_sl_be':
      return 'be'
    case 'exit_timeout':
      return 'timeout'
    default:
      return 'note'
  }
}

export function eventKindCounts(events: BacktestEvent[]): Record<LogGroup, number> {
  const counts: Record<LogGroup, number> = {
    entry: 0,
    exit: 0,
    stop: 0,
    be: 0,
    timeout: 0,
    note: 0,
  }
  for (const event of events) counts[eventGroup(event.kind)] += 1
  return counts
}

function eventMatchesQuery(event: BacktestEvent, query: string): boolean {
  const needle = query.trim().toLowerCase()
  if (!needle) return true
  return (
    event.message.toLowerCase().includes(needle) ||
    event.kind.toLowerCase().includes(needle) ||
    event.time.toLowerCase().includes(needle)
  )
}

export function filterEvents(events: BacktestEvent[], filter: EventFilterState): BacktestEvent[] {
  const groups = new Set(filter.groups)
  return events.filter((event) => {
    if (groups.size && !groups.has(eventGroup(event.kind))) return false
    if (filter.side !== 'all' && event.side !== filter.side) return false
    return eventMatchesQuery(event, filter.query)
  })
}

export function filterTrades(trades: BacktestTrade[], filter: TradeFilterState): BacktestTrade[] {
  return trades.filter((trade) => {
    if (filter.side !== 'all' && trade.side !== filter.side) return false
    if (filter.result === 'win' && trade.pnlPct <= 0) return false
    if (filter.result === 'loss' && trade.pnlPct >= 0) return false
    return true
  })
}

export function compareTimestamps(a: string, b: string): number {
  const ta = Date.parse(a)
  const tb = Date.parse(b)
  if (!Number.isNaN(ta) && !Number.isNaN(tb)) return ta - tb
  return a.localeCompare(b)
}

export type TradeSortKey = 'ordinal' | 'entryTime' | 'exitTime' | 'pnlPct' | 'bars'

export function sortTrades(
  trades: BacktestTrade[],
  key: TradeSortKey,
  direction: 'asc' | 'desc',
): BacktestTrade[] {
  const sign = direction === 'asc' ? 1 : -1
  return trades.slice().sort((a, b) => {
    if (key === 'pnlPct') return (a.pnlPct - b.pnlPct) * sign
    if (key === 'bars') return ((a.bars ?? 0) - (b.bars ?? 0)) * sign
    if (key === 'entryTime') return compareTimestamps(a.entryTime, b.entryTime) * sign
    if (key === 'exitTime') return compareTimestamps(a.exitTime, b.exitTime) * sign
    return (a.ordinal - b.ordinal) * sign
  })
}

export function intervalForTimeframe(timeframe: string): string {
  switch (timeframe.trim().toUpperCase()) {
    case 'M1':
    case '1MIN':
      return '1min'
    case 'M3':
    case '3MIN':
      return '3min'
    case 'M5':
    case '5MIN':
      return '5min'
    case 'M15':
    case '15MIN':
      return '15min'
    case 'M30':
    case '30MIN':
      return '30min'
    case 'H1':
    case '1H':
      return '1h'
    case 'H2':
    case '2H':
      return '2h'
    case 'H4':
    case '4H':
      return '4h'
    case 'D1':
    case '1D':
    default:
      return '1D'
  }
}

/// FetchQuotes answers 422 above this many bars in the requested range.
export const QUOTE_BAR_LIMIT = 10000

export interface QuoteWindow {
  from: string
  to: string
}

/// What the results screen says about the candles when they are not the whole
/// run: clipped to the API bar limit, or not loaded at all.
export type QuoteWindowNotice =
  | { kind: 'clipped'; from: string; limit: number }
  | { kind: 'failed'; reason: string }

const INTERVAL_SECONDS: Record<string, number> = {
  '1min': 60,
  '3min': 180,
  '5min': 300,
  '15min': 900,
  '30min': 1800,
  '1h': 3600,
  '2h': 7200,
  '4h': 14400,
  '1D': 86400,
}

function quoteIntervalSeconds(interval: string): number {
  return INTERVAL_SECONDS[interval] ?? INTERVAL_SECONDS['1D']
}

/// The run stores its range as a date (`2026-01-01`) or as a full timestamp.
/// Appending `T00:00:00Z` to a timestamp would build `...ZT00:00:00Z`, which
/// FetchQuotes answers with 422, so already-ISO bounds pass through untouched.
function isIsoTimestamp(value: string): boolean {
  return value.includes('T') || value.endsWith('Z')
}

export function quoteWindowBounds(dateFrom: string, dateTo: string): QuoteWindow {
  return {
    from: isIsoTimestamp(dateFrom) ? dateFrom : `${dateFrom}T00:00:00Z`,
    to: isIsoTimestamp(dateTo) ? dateTo : `${dateTo}T23:59:59Z`,
  }
}

/// Clips a window that holds more than the API's bar limit down to its last
/// `limit` bars, aligned to the interval grid, so the chart still gets the
/// newest candles instead of a 422. A window that already fits, or whose
/// bounds do not parse, comes back untouched.
export function boundQuoteWindow(
  window: QuoteWindow,
  interval: string,
  limit = QUOTE_BAR_LIMIT,
): QuoteWindow {
  const start = Date.parse(window.from)
  const end = Date.parse(window.to)
  if (Number.isNaN(start) || Number.isNaN(end) || end < start) return window
  const step = quoteIntervalSeconds(interval) * 1000
  if (Math.floor((end - start) / step) + 1 <= limit) return window
  const alignedFrom = Math.ceil((end - (limit - 1) * step) / step) * step
  return { from: isoSecond(alignedFrom), to: window.to }
}

function isoSecond(epochMs: number): string {
  return new Date(epochMs).toISOString().replace(/\.\d{3}Z$/, 'Z')
}

function monotonicPoints(points: WavePoint[]): WavePoint[] {
  const sorted = points
    .filter((point) => point.time !== '')
    .slice()
    .sort((a, b) => a.time.localeCompare(b.time))
  const result: WavePoint[] = []
  for (const point of sorted) {
    if (result.length && result[result.length - 1].time === point.time) {
      result[result.length - 1] = point
    } else {
      result.push(point)
    }
  }
  return result
}

export function waveLines(segment: WaveSegment): WaveLines {
  const waveEnd =
    segment.waveEndPrice !== null && segment.endedAt
      ? { time: segment.endedAt, price: segment.waveEndPrice }
      : segment.p2
  const neckEnd =
    segment.neckEndPrice !== null && segment.endedAt
      ? { time: segment.endedAt, price: segment.neckEndPrice }
      : segment.n2
  const trigger =
    segment.triggerPrice !== null
      ? [
          { time: segment.armedAt || segment.p1.time, price: segment.triggerPrice },
          { time: segment.endedAt || segment.p2.time, price: segment.triggerPrice },
        ]
      : []
  return {
    zigzag: monotonicPoints([segment.p1, segment.n1, segment.p2, segment.n2]),
    wave: monotonicPoints([segment.p1, waveEnd]),
    neck: monotonicPoints([segment.p1, neckEnd]),
    trigger: monotonicPoints(trigger),
  }
}

export function segmentCoversTime(segment: WaveSegment, time: string): boolean {
  if (!segment.armedAt || !segment.endedAt) return false
  const target = Date.parse(time)
  const start = Date.parse(segment.armedAt)
  const end = Date.parse(segment.endedAt)
  if (!Number.isNaN(target) && !Number.isNaN(start) && !Number.isNaN(end)) {
    return target >= start && target <= end
  }
  return time >= segment.armedAt && time <= segment.endedAt
}

export function activeSegmentAt(segments: WaveSegment[], time: string): WaveSegment | null {
  let best: WaveSegment | null = null
  for (const segment of segments) {
    if (!segmentCoversTime(segment, time)) continue
    if (!best || segment.ordinal > best.ordinal) best = segment
  }
  return best
}

export function nearestMarker(
  markers: BacktestMarker[],
  time: string,
  toleranceMs = 60_000,
): BacktestMarker | null {
  const target = Date.parse(time)
  if (Number.isNaN(target)) return null
  let nearest: BacktestMarker | null = null
  let nearestDistance = Infinity
  for (const marker of markers) {
    const stamp = Date.parse(marker.time)
    if (Number.isNaN(stamp)) continue
    const distance = Math.abs(stamp - target)
    if (distance <= toleranceMs && distance < nearestDistance) {
      nearest = marker
      nearestDistance = distance
    }
  }
  return nearest
}

function csvCell(value: string | number | null): string {
  if (value === null) return ''
  let raw = String(value)
  if (typeof value === 'string' && /^[=+\-@\t\r]/.test(raw)) {
    raw = `'${raw}`
  }
  return /[",\r\n]/.test(raw) ? `"${raw.replace(/"/g, '""')}"` : raw
}

export type PeriodPreset = '1m' | '3m' | '6m' | 'ytd' | '1y' | 'all'

export const PERIOD_PRESETS: PeriodPreset[] = ['1m', '3m', '6m', 'all']

function shiftMonths(isoDate: string, months: number): string {
  const [year, month, day] = isoDate.split('-').map((part) => Number(part))
  if (!year || !month || !day) return isoDate
  const targetMonthStart = new Date(Date.UTC(year, month - 1 + months, 1))
  const targetYear = targetMonthStart.getUTCFullYear()
  const targetMonth = targetMonthStart.getUTCMonth()
  const lastDay = new Date(Date.UTC(targetYear, targetMonth + 1, 0)).getUTCDate()
  const shifted = new Date(Date.UTC(targetYear, targetMonth, Math.min(day, lastDay)))
  return shifted.toISOString().slice(0, 10)
}

export function periodRange(preset: PeriodPreset, today: string): { from: string; to: string } {
  switch (preset) {
    case '1m':
      return { from: shiftMonths(today, -1), to: today }
    case '3m':
      return { from: shiftMonths(today, -3), to: today }
    case '6m':
      return { from: shiftMonths(today, -6), to: today }
    case 'ytd':
      return { from: `${today.slice(0, 4)}-01-01`, to: today }
    case '1y':
      return { from: shiftMonths(today, -12), to: today }
    default:
      return { from: '2000-01-01', to: today }
  }
}

export function tradesToCsv(trades: BacktestTrade[]): string {
  const header = [
    'ordinal',
    'symbol',
    'side',
    'qty',
    'entry_time',
    'entry_price',
    'entry_reason',
    'exit_time',
    'exit_price',
    'exit_reason',
    'pnl_abs',
    'pnl_pct',
    'bars',
    'mae_pct',
    'mfe_pct',
  ]
  const rows = trades.map((trade) =>
    [
      trade.ordinal,
      trade.symbol,
      trade.side,
      trade.qty,
      trade.entryTime,
      trade.entryPrice,
      trade.entryReason,
      trade.exitTime,
      trade.exitPrice,
      trade.exitReason,
      trade.pnlAbs,
      trade.pnlPct,
      trade.bars,
      trade.maePct,
      trade.mfePct,
    ]
      .map(csvCell)
      .join(','),
  )
  return [header.join(','), ...rows].join('\n')
}

export function eventKindFilter(groups: LogGroup[]): BacktestEventKind[] {
  if (!groups.length) return []
  return EVENT_KINDS.filter((kind) => groups.includes(eventGroup(kind)))
}

export interface EventRequestQuery {
  kinds: string[]
  side?: BacktestSide
  dateFrom?: string
  dateTo?: string
  cursor?: number
  limit?: number
}

export function eventRequestQuery(runId: string, query: EventRequestQuery): Array<[string, string]> {
  const params: Array<[string, string]> = [['run_id', runId]]
  for (const kind of query.kinds) params.push(['kind', kind])
  if (query.side) params.push(['side', query.side])
  if (query.dateFrom) params.push(['date_from', query.dateFrom])
  if (query.dateTo) params.push(['date_to', query.dateTo])
  if (typeof query.cursor === 'number') params.push(['cursor', String(query.cursor)])
  if (query.limit) params.push(['limit', String(query.limit)])
  return params
}

export function resultIsCurrent(
  token: number,
  currentToken: number,
  loadedRunId: string,
  activeRunId: string | null,
): boolean {
  return token === currentToken && loadedRunId === activeRunId
}
