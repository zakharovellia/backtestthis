import { apiClient } from './client'
import { parseSymbols, type SymbolInfo } from './symbolCatalog'

export type { SymbolInfo } from './symbolCatalog'

export interface FetchSymbolsOptions {
  includeInactive?: boolean
}

export async function fetchSymbols(
  options: FetchSymbolsOptions = {},
): Promise<SymbolInfo[]> {
  const { data } = await apiClient.get<unknown>('/api/GetSymbols', {
    params: options.includeInactive ? { include_inactive: true } : undefined,
  })
  return parseSymbols(data)
}
