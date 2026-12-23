import { apiClient } from './client'
import {
  eventRequestQuery,
  isRecord,
  parseBacktestResult,
  parseBacktestRun,
  parseBacktestRuns,
  parseBacktestStatus,
  parseEventsPage,
  type BacktestResult,
  type BacktestRun,
  type BacktestRunSummary,
  type BacktestSide,
  type BacktestStatus,
  type EventsPage,
} from '@/modes/backtest/backtestResult'

export type {
  BacktestEvent,
  BacktestEventKind,
  BacktestKpis,
  BacktestMarker,
  BacktestMarkerKind,
  BacktestMonthlyReturn,
  BacktestParamsSnapshot,
  BacktestPnlBucket,
  BacktestResult,
  BacktestRun,
  BacktestRunSummary,
  BacktestSide,
  BacktestSignal,
  BacktestStatus,
  EquityPoint,
  EventFilterState,
  EventsPage,
  PositionSide,
  SignalAction,
  SignalFilterState,
  SignalSide,
  SignalSortKey,
  WaveLines,
  WavePoint,
  WaveSegment,
} from '@/modes/backtest/backtestResult'

export interface StartBacktestInstrument {
  symbol: string
  exchange?: string
}

export interface StartBacktestPayload {
  versionHash: string
  instruments: StartBacktestInstrument[]
  timeframe?: string
  dateFrom: string
  dateTo: string
  initialCapital: number
  positionSizePct: number
  riskPct?: number
  commissionPct: number
  slippagePct: number
  warmupBars?: number
  contextBars?: Record<string, number>
  strategyParams?: Record<string, unknown>
  indicatorParams?: Record<string, Record<string, unknown>>
}

export interface StartBacktestResponse {
  batchId: string
  runId: string
  runIds: string[]
  versionHash: string
  status: BacktestStatus
}

export interface FetchBacktestRunsParams {
  strategyId?: string
  versionHash?: string
  batchId?: string
  limit?: number
  offset?: number
}

export interface FetchBacktestEventsParams {
  runId: string
  kinds?: string[]
  side?: BacktestSide
  dateFrom?: string
  dateTo?: string
  cursor?: number
  limit?: number
}

export interface CancelBacktestParams {
  runId?: string
  batchId?: string
}

function stringList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

export async function startBacktest(payload: StartBacktestPayload): Promise<StartBacktestResponse> {
  const body: Record<string, unknown> = {
    version_hash: payload.versionHash,
    instruments: payload.instruments,
    date_from: payload.dateFrom,
    date_to: payload.dateTo,
    initial_capital: payload.initialCapital,
    position_size_pct: payload.positionSizePct,
    commission_pct: payload.commissionPct,
    slippage_pct: payload.slippagePct,
  }
  if (payload.timeframe) body.timeframe = payload.timeframe
  if (payload.riskPct !== undefined && payload.riskPct > 0) body.risk_pct = payload.riskPct
  if (payload.warmupBars !== undefined) body.warmup_bars = payload.warmupBars
  if (payload.contextBars && Object.keys(payload.contextBars).length) {
    body.context_bars = payload.contextBars
  }
  if (payload.strategyParams) body.strategy_params = payload.strategyParams
  if (payload.indicatorParams) body.indicator_params = payload.indicatorParams
  const { data } = await apiClient.post<unknown>('/api/StartBacktest', body)
  const record = isRecord(data) ? data : {}
  const runIds = stringList(record.run_ids)
  const runId = typeof record.run_id === 'string' ? record.run_id : runIds[0] ?? ''
  const resolvedRunIds = runIds.length ? runIds : runId ? [runId] : []
  if (!runId || !resolvedRunIds.length) {
    throw new Error('Invalid StartBacktest response')
  }
  return {
    batchId: typeof record.batch_id === 'string' ? record.batch_id : '',
    runId,
    runIds: resolvedRunIds,
    versionHash: typeof record.version_hash === 'string' ? record.version_hash : payload.versionHash,
    status: typeof record.status === 'string' ? parseBacktestStatus(record.status) : 'pending',
  }
}

export async function fetchBacktestRuns(
  params: FetchBacktestRunsParams = {},
): Promise<BacktestRunSummary[]> {
  const query: Record<string, string | number> = {}
  if (params.strategyId) query.strategy_id = params.strategyId
  if (params.versionHash) query.version_hash = params.versionHash
  if (params.batchId) query.batch_id = params.batchId
  if (params.limit) query.limit = params.limit
  if (params.offset) query.offset = params.offset
  const { data } = await apiClient.get<unknown>('/api/FetchBacktestRuns', { params: query })
  return parseBacktestRuns(data)
}

export async function fetchBacktestRun(runId: string): Promise<BacktestRun> {
  const { data } = await apiClient.get<unknown>('/api/FetchBacktestRun', {
    params: { run_id: runId },
  })
  return parseBacktestRun(data)
}

export async function fetchBacktestResult(runId: string): Promise<BacktestResult> {
  const { data } = await apiClient.get<unknown>('/api/FetchBacktestResult', {
    params: { run_id: runId },
  })
  return parseBacktestResult(data)
}

export async function fetchBacktestEvents(
  params: FetchBacktestEventsParams,
): Promise<EventsPage> {
  const search = new URLSearchParams()
  for (const [key, value] of eventRequestQuery(params.runId, {
    kinds: params.kinds ?? [],
    side: params.side,
    dateFrom: params.dateFrom,
    dateTo: params.dateTo,
    cursor: params.cursor,
    limit: params.limit,
  })) {
    search.append(key, value)
  }
  const { data } = await apiClient.get<unknown>('/api/FetchBacktestEvents', { params: search })
  return parseEventsPage(data)
}

export async function cancelBacktest(params: CancelBacktestParams): Promise<void> {
  const body: Record<string, string> = {}
  if (params.runId) body.run_id = params.runId
  if (params.batchId) body.batch_id = params.batchId
  await apiClient.post('/api/CancelBacktest', body)
}

export async function deleteBacktestRun(runId: string): Promise<void> {
  await apiClient.post('/api/DeleteBacktestRun', { run_id: runId })
}
