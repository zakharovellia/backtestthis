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
): Promise<TradingHours> {
  const { data } = await apiClient.get<TradingHours>('/api/GetTradingHours', {
    params: date ? { symbol, date } : { symbol },
  })
  return data
}
