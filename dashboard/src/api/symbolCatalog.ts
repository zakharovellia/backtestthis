export interface SymbolInfo {
  exchange: string
  symbol: string
  type?: string | null
  country?: string | null
  strategy_id?: string | null
  is_active: boolean
  turnover_7d?: number | null
}

export interface InstrumentCapabilities {
  history: boolean
  backtest: boolean
  live: boolean
  execution: boolean
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function optionalString(value: unknown): string | null {
  return typeof value === 'string' ? value : null
}

function parseTurnover(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : null
}

function parseSymbol(raw: unknown): SymbolInfo | null {
  if (!isRecord(raw)) return null
  const exchange = typeof raw.exchange === 'string' ? raw.exchange.trim() : ''
  const symbol = typeof raw.symbol === 'string' ? raw.symbol.trim() : ''
  if (!exchange || !symbol) return null
  if (typeof raw.is_active !== 'boolean') return null
  return {
    exchange,
    symbol,
    type: optionalString(raw.type),
    country: optionalString(raw.country),
    strategy_id: optionalString(raw.strategy_id),
    turnover_7d: parseTurnover(raw.turnover_7d),
    is_active: raw.is_active,
  }
}

export function parseSymbols(payload: unknown): SymbolInfo[] {
  const list = isRecord(payload) && Array.isArray(payload.symbols) ? payload.symbols : []
  const seen = new Set<string>()
  const catalog: SymbolInfo[] = []
  for (const raw of list) {
    const info = parseSymbol(raw)
    if (!info) continue
    const key = `${info.exchange}:${info.symbol}`
    if (seen.has(key)) continue
    seen.add(key)
    catalog.push(info)
  }
  return catalog
}

export function filterVisibleSymbols<T extends { symbol: string; is_active: boolean }>(
  items: T[],
  showInactive: boolean,
  current: string,
): T[] {
  if (showInactive) return items
  const active = items.filter((item) => item.is_active)
  if (active.some((item) => item.symbol === current)) return active
  const currentItem = items.find((item) => item.symbol === current)
  return currentItem ? [currentItem, ...active] : active
}

export interface SymbolOption {
  symbol: string
  is_active: boolean
}

export function uniqueSymbolOptions(symbols: SymbolInfo[]): SymbolOption[] {
  const order: string[] = []
  const active = new Map<string, boolean>()
  for (const info of symbols) {
    if (!active.has(info.symbol)) order.push(info.symbol)
    active.set(info.symbol, (active.get(info.symbol) ?? false) || info.is_active)
  }
  return order.map((symbol) => ({ symbol, is_active: active.get(symbol) ?? false }))
}

export function selectPreferredSymbol(options: SymbolOption[], current: string): string {
  if (options.some((option) => option.symbol === current)) return current
  const firstActive = options.find((option) => option.is_active)
  return firstActive?.symbol ?? options[0]?.symbol ?? current
}

export function findSymbolInfo(symbols: SymbolInfo[], symbol: string): SymbolInfo | null {
  let inactive: SymbolInfo | null = null
  for (const info of symbols) {
    if (info.symbol !== symbol) continue
    if (info.is_active) return info
    inactive = inactive ?? info
  }
  return inactive
}

export function symbolActiveMap(symbols: SymbolInfo[]): ReadonlyMap<string, boolean> {
  const map = new Map<string, boolean>()
  for (const info of symbols) {
    map.set(info.symbol, (map.get(info.symbol) ?? false) || info.is_active)
  }
  return map
}

export function symbolIsActive(activity: ReadonlyMap<string, boolean>, symbol: string): boolean {
  return activity.get(symbol) ?? true
}

export function symbolOptionLabel(
  symbol: string,
  isActive: boolean,
  inactiveTag: string,
): string {
  return isActive ? symbol : `${symbol} · ${inactiveTag}`
}

export function instrumentCapabilities(isActive: boolean): InstrumentCapabilities {
  return { history: true, backtest: true, live: isActive, execution: isActive }
}

export const SYMBOL_PAGE_SIZE = 50

export interface SymbolPage {
  items: SymbolInfo[]
  page: number
  pages: number
  total: number
  from: number
  to: number
}

function symbolSortRank(symbol: string): number {
  const first = symbol.charCodeAt(0)
  if ((first >= 65 && first <= 90) || (first >= 97 && first <= 122)) return 0
  if (first >= 48 && first <= 57) return 1
  return 2
}

export function sortSymbols(symbols: SymbolInfo[]): SymbolInfo[] {
  return [...symbols].sort((left, right) => {
    const leftTurnover = left.turnover_7d ?? 0
    const rightTurnover = right.turnover_7d ?? 0
    const leftHas = leftTurnover > 0
    const rightHas = rightTurnover > 0
    if (leftHas !== rightHas) return leftHas ? -1 : 1
    if (leftHas && leftTurnover !== rightTurnover) return rightTurnover - leftTurnover
    const byRank = symbolSortRank(left.symbol) - symbolSortRank(right.symbol)
    if (byRank !== 0) return byRank
    const bySymbol = left.symbol.localeCompare(right.symbol)
    return bySymbol !== 0 ? bySymbol : left.exchange.localeCompare(right.exchange)
  })
}

const turnoverFormatCache = new Map<string, Intl.NumberFormat>()

export function formatTurnover(value: number, locale: string): string {
  let formatter = turnoverFormatCache.get(locale)
  if (!formatter) {
    formatter = new Intl.NumberFormat(locale, {
      notation: 'compact',
      maximumFractionDigits: 1,
    })
    turnoverFormatCache.set(locale, formatter)
  }
  return formatter.format(value)
}

export function filterSymbols(symbols: SymbolInfo[], query: string): SymbolInfo[] {
  const needle = query.trim().toLowerCase()
  if (!needle) return symbols
  return symbols.filter(
    (item) =>
      item.symbol.toLowerCase().includes(needle) ||
      item.exchange.toLowerCase().includes(needle),
  )
}

export function symbolPage(
  items: SymbolInfo[],
  page: number,
  pageSize = SYMBOL_PAGE_SIZE,
): SymbolPage {
  const total = items.length
  const pages = Math.max(1, Math.ceil(total / pageSize))
  const current = Math.min(Math.max(1, Number.isFinite(page) ? Math.trunc(page) : 1), pages)
  const start = (current - 1) * pageSize
  const slice = items.slice(start, start + pageSize)
  return {
    items: slice,
    page: current,
    pages,
    total,
    from: total ? start + 1 : 0,
    to: start + slice.length,
  }
}

export function symbolSubtitle(info: SymbolInfo | null | undefined): string {
  if (!info) return ''
  return [info.exchange, info.type].filter(Boolean).join(' · ')
}

const AVATAR_TOKENS = ['blue', 'green', 'orange', 'purple', 'pink', 'teal', 'indigo', 'mint', 'yellow'] as const

export function avatarToken(symbol: string): string {
  let hash = 5381
  for (let index = 0; index < symbol.length; index += 1) {
    hash = ((hash << 5) + hash + symbol.charCodeAt(index)) >>> 0
  }
  return AVATAR_TOKENS[hash % AVATAR_TOKENS.length]
}

export function avatarText(symbol: string): string {
  const letters = symbol.replace(/[^A-Za-z0-9]/g, '')
  return (letters || symbol).slice(0, 4).toUpperCase()
}
