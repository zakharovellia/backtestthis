import { apiClient } from './client'

// Execution modes the live control service stores and accepts (normalizeMode
// in backend/internal/backend/live/control.go).
export type ExecutionMode = 'confirm' | 'autopilot' | 'notify_only'

export const EXECUTION_MODES: ExecutionMode[] = ['confirm', 'autopilot', 'notify_only']

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/**
 * Reads a stored execution_mode, or null when the value is missing, empty or
 * unknown. A card that omits the field says nothing about the stored mode, so
 * callers must not read that silence as the confirm default.
 */
export function readExecutionMode(value: unknown): ExecutionMode | null {
  return value === 'confirm' || value === 'autopilot' || value === 'notify_only' ? value : null
}

/** Reads a stored execution_mode; anything unknown falls back to confirm. */
export function parseExecutionMode(value: unknown): ExecutionMode {
  return readExecutionMode(value) ?? 'confirm'
}

export interface LiveInstrument {
  symbol: string
  timeframe: string | null
}

export interface PnlPoint {
  at: string
  pnl_pct: number
}

export interface LiveStrategy {
  id: string
  name: string
  instruments: LiveInstrument[]
  status: string
  heartbeat_at: string | null
  error: string | null
  requires_manual: boolean
  pnl_history: PnlPoint[]
  // The control endpoints answer the liveCard of the row, which carries the
  // stored mode; FetchLiveState answers strategyView, which does not.
  execution_mode?: string | null
  timeframe?: string | null
}

export interface LivePosition {
  id: string
  status: string
  symbol: string
  strategy_id: string
  strategy_name: string
  side: string
  qty: number
  entry_price: number
  current_price: number | null
  pnl: number | null
  stop_loss: number | null
  take_profit: number | null
  opened_at: string
  requires_manual: boolean
}

export interface LiveState {
  account: Record<string, unknown> | null
  strategies: LiveStrategy[]
  positions: LivePosition[]
  updated_at: string
}

export interface LiveJournalEntry {
  id: string
  kind: string
  at: string
  strategy_id: string | null
  symbol: string | null
  message: string
}

export interface LiveJournal {
  entries: LiveJournalEntry[]
  total: number
}

export async function fetchLiveState(): Promise<LiveState> {
  const { data } = await apiClient.get<LiveState>('/api/FetchLiveState')
  return data
}

export async function fetchLiveJournal(params: {
  kind?: string
  limit?: number
  offset?: number
} = {}): Promise<LiveJournal> {
  const { data } = await apiClient.get<LiveJournal>('/api/FetchLiveJournal', {
    params,
  })
  return data
}

async function strategyAction(
  path: string,
  strategyId: string,
  extra: Record<string, unknown> = {},
): Promise<LiveStrategy> {
  const { data } = await apiClient.post<LiveStrategy>(path, { strategy_id: strategyId, ...extra })
  return data
}

export function pauseLiveStrategy(strategyId: string): Promise<LiveStrategy> {
  return strategyAction('/api/PauseLiveStrategy', strategyId)
}

export function resumeLiveStrategy(strategyId: string): Promise<LiveStrategy> {
  return strategyAction('/api/ResumeLiveStrategy', strategyId)
}

export function restartLiveStrategy(strategyId: string): Promise<LiveStrategy> {
  return strategyAction('/api/RestartLiveStrategy', strategyId)
}

export interface LiveInstrumentInput {
  symbol: string
  exchange?: string
}

export async function setLiveStrategyInstruments(
  strategyId: string,
  instruments: LiveInstrumentInput[],
): Promise<LiveStrategy> {
  const { data } = await apiClient.post<LiveStrategy>('/api/SetLiveStrategyInstruments', {
    strategy_id: strategyId,
    instruments,
  })
  return data
}

// StartLiveInput of backend/internal/backend/live/control.go. Instruments are
// resolved against the catalog server side, so an exchange is only a hint.
export interface StartLiveStrategyPayload {
  versionHash: string
  instruments: LiveInstrumentInput[]
  name?: string
  executionMode?: ExecutionMode
  timeframe?: string
  accountId?: string
  confirmTtlSeconds?: number
  maxSlippagePct?: number
}

/** POST /api/StartLiveStrategy answers the liveCard of the new row. */
export async function startLiveStrategy(payload: StartLiveStrategyPayload): Promise<LiveStrategy> {
  const body: Record<string, unknown> = {
    version_hash: payload.versionHash,
    instruments: payload.instruments,
  }
  if (payload.name) body.name = payload.name
  if (payload.executionMode) body.execution_mode = payload.executionMode
  if (payload.timeframe) body.timeframe = payload.timeframe
  if (payload.accountId) body.account_id = payload.accountId
  if (payload.confirmTtlSeconds) body.confirm_ttl_seconds = payload.confirmTtlSeconds
  if (payload.maxSlippagePct !== undefined) body.max_slippage_pct = payload.maxSlippagePct
  const { data } = await apiClient.post<LiveStrategy>('/api/StartLiveStrategy', body)
  return data
}

/** POST /api/StopLiveStrategy sets status stopped and answers the card. */
export function stopLiveStrategy(strategyId: string): Promise<LiveStrategy> {
  return strategyAction('/api/StopLiveStrategy', strategyId)
}

/** POST /api/UpdateLiveStrategyMode stores the execution mode of a live row. */
export function updateLiveStrategyMode(
  strategyId: string,
  executionMode: ExecutionMode,
): Promise<LiveStrategy> {
  return strategyAction('/api/UpdateLiveStrategyMode', strategyId, {
    execution_mode: executionMode,
  })
}

// TelegramLink answer: a one-time code, the t.me deep link that carries it,
// and its lifetime in seconds.
export interface TelegramLink {
  code: string
  deep_link: string
  expires_in: number
}

/** POST /api/TelegramLink answers the one-time link code and its deep link. */
export async function requestTelegramLink(): Promise<TelegramLink> {
  const { data } = await apiClient.post<unknown>('/api/TelegramLink', {})
  const raw = isRecord(data) ? data : {}
  const code = typeof raw.code === 'string' ? raw.code : ''
  const deepLink = typeof raw.deep_link === 'string' ? raw.deep_link : ''
  const expiresIn = typeof raw.expires_in === 'number' && Number.isFinite(raw.expires_in)
    ? raw.expires_in
    : 0
  if (!code || !deepLink) throw new Error('TelegramLink returned an unexpected body')
  return { code, deep_link: deepLink, expires_in: expiresIn }
}

/**
 * POST /api/ConfirmLiveSignal approves or skips one awaiting signal. The route
 * answers 204, so there is no body to read back.
 */
export async function confirmLiveSignal(
  signalId: string,
  action: 'confirm' | 'skip',
): Promise<void> {
  await apiClient.post('/api/ConfirmLiveSignal', { signal_id: signalId, action })
}
