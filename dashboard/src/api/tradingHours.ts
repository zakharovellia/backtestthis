import { apiClient } from './client'

export interface TradingHours {
  trading_start_utc: string | null
  trading_end_utc: string | null
  exchange: string
  exchange_timezone: string
  symbol: string
  sessions_count: number
  is_trading_day: boolean
  is_holiday: boolean
  holiday_name?: string | null
}

export async function fetchTradingHours(
  symbol: string,
  date?: string,
  exchange?: string,
): Promise<TradingHours> {
  const params: Record<string, string> = { symbol }
  if (date) params.date = date
  if (exchange) params.exchange = exchange
  const { data } = await apiClient.get<TradingHours>('/api/GetTradingHours', { params })
  return data
}
