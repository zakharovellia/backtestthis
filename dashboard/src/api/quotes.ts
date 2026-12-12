import { apiClient } from './client'

export interface Quote {
  datetime: string
  open: number
  high: number
  low: number
  close: number
  volume: number
}

interface FetchQuotesResponse {
  symbol: string
  interval: string
  quotes: Quote[]
}

interface LastQuoteResponse {
  symbol: string
  interval: string
  quote: Quote | null
  forming: boolean
}

export async function fetchQuotes(
  symbol: string,
  from: string,
  to: string,
  interval: string,
  exchange?: string,
): Promise<Quote[]> {
  const params: Record<string, string> = {
    symbol,
    date_from: from,
    date_to: to,
    interval,
  }
  if (exchange) params.exchange = exchange
  const { data } = await apiClient.get<FetchQuotesResponse>('/api/FetchQuotes', { params })
  return data.quotes ?? []
}

export async function fetchLastQuote(
  symbol: string,
  interval = '1min',
  includeForming = true,
): Promise<Quote | null> {
  const { data } = await apiClient.get<LastQuoteResponse>('/api/GetLastQuote', {
    params: { symbol, interval, include_forming: includeForming ? 'true' : 'false' },
  })
  return data.quote ?? null
}
