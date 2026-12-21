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
  return Array.isArray(data?.quotes) ? data.quotes : []
}

export async function fetchLastQuote(
  symbol: string,
  interval = '1min',
  includeForming = true,
  exchange?: string,
): Promise<Quote | null> {
  const params: Record<string, string> = {
    symbol,
    interval,
    include_forming: includeForming ? 'true' : 'false',
  }
  if (exchange) params.exchange = exchange
  const { data } = await apiClient.get<LastQuoteResponse>('/api/GetLastQuote', { params })
  return data?.quote ?? null
}
