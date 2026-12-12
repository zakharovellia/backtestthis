import { apiClient } from './client'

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

async function strategyAction(path: string, strategyId: string): Promise<LiveStrategy> {
  const { data } = await apiClient.post<LiveStrategy>(path, { strategy_id: strategyId })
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
