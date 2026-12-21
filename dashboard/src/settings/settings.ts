import type { AuthRole } from '@/types/auth'

export type ChartStyle = 'candles' | 'bars' | 'line'

export type CandlePalette = 'green-red' | 'teal-orange' | 'mono'

export type TimezoneMode = 'msk' | 'utc' | 'local'

export type LiveRefresh = 0.5 | 1 | 3

export type Density = 'normal' | 'compact'

export type ExchangeId = 'finam' | 'hyperliquid'

export type SettingsSectionId =
  | 'providers'
  | 'exchange'
  | 'account'
  | 'schedule'
  | 'users'
  | 'general'

export interface ExchangeConnState {
  ok: boolean
  at: number | null
}

export type IndicatorTimeframe = 'auto' | '1D' | '1h' | 'third'

export interface GraphIndicatorSetting {
  instanceId: string
  code: string
  params: Record<string, unknown>
  visible: boolean
  timeframe: IndicatorTimeframe
}

export interface DashboardSettings {
  chartStyle: ChartStyle
  candlePalette: CandlePalette
  volume: boolean
  grid: boolean
  crosshair: boolean
  timezone: TimezoneMode
  defaultSymbol: string
  showInactiveSymbols: boolean
  apiUrl: string
  confirmClose: boolean
  liveRefresh: LiveRefresh
  sounds: boolean
  density: Density
  conn: { finam: ExchangeConnState; hyperliquid: ExchangeConnState }
  riskToBacktest: boolean
  motion: boolean
  graphIndicators: GraphIndicatorSetting[]
}

export const SETTINGS_STORAGE_KEY = 'bt.settings'

const CHART_STYLES: readonly ChartStyle[] = ['candles', 'bars', 'line']
const CANDLE_PALETTES: readonly CandlePalette[] = ['green-red', 'teal-orange', 'mono']
const TIMEZONES: readonly TimezoneMode[] = ['msk', 'utc', 'local']
const LIVE_REFRESH_VALUES: readonly LiveRefresh[] = [0.5, 1, 3]
const DENSITIES: readonly Density[] = ['normal', 'compact']
const INDICATOR_TIMEFRAMES: readonly IndicatorTimeframe[] = ['auto', '1D', '1h', 'third']
const MINUTE_TIMEFRAME_IDS = ['1min', '5min', '15min']

export function normalizeIndicatorTimeframe(value: unknown): IndicatorTimeframe {
  if (typeof value === 'string') {
    if ((INDICATOR_TIMEFRAMES as readonly string[]).includes(value)) {
      return value as IndicatorTimeframe
    }
    if (MINUTE_TIMEFRAME_IDS.includes(value)) return 'third'
  }
  return 'auto'
}
function pickEnum<T extends string | number>(
  value: unknown,
  allowed: readonly T[],
  fallback: T,
): T {
  return (allowed as readonly unknown[]).includes(value) ? (value as T) : fallback
}

function pickBoolean(value: unknown, fallback: boolean): boolean {
  return typeof value === 'boolean' ? value : fallback
}

function pickString(value: unknown, fallback: string): string {
  return typeof value === 'string' ? value : fallback
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function finiteNumber(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

export const DEFAULT_SETTINGS: DashboardSettings = {
  chartStyle: 'candles',
  candlePalette: 'green-red',
  volume: true,
  grid: true,
  crosshair: true,
  timezone: 'msk',
  defaultSymbol: '',
  showInactiveSymbols: false,
  apiUrl: '',
  confirmClose: true,
  liveRefresh: 1,
  sounds: false,
  density: 'normal',
  conn: {
    finam: { ok: false, at: null },
    hyperliquid: { ok: false, at: null },
  },
  riskToBacktest: true,
  motion: true,
  graphIndicators: [],
}

function cloneSettings(settings: DashboardSettings): DashboardSettings {
  return {
    ...settings,
    graphIndicators: settings.graphIndicators.map((entry) => ({
      ...entry,
      params: { ...entry.params },
    })),
    conn: {
      finam: { ...settings.conn.finam },
      hyperliquid: { ...settings.conn.hyperliquid },
    },
  }
}

function normalizeGraphIndicators(raw: unknown): GraphIndicatorSetting[] {
  if (!Array.isArray(raw)) return []
  const used = new Set<string>()
  return raw.reduce<GraphIndicatorSetting[]>((acc, item) => {
    if (!isRecord(item) || typeof item.code !== 'string' || item.code.trim() === '') return acc
    const candidate =
      typeof item.instanceId === 'string' && item.instanceId.trim() !== ''
        ? item.instanceId.trim()
        : item.code.trim()
    let instanceId = candidate
    let suffix = 2
    while (used.has(instanceId)) {
      instanceId = `${candidate}-${suffix}`
      suffix += 1
    }
    used.add(instanceId)
    const params: Record<string, unknown> = {}
    if (isRecord(item.params)) {
      for (const [key, entry] of Object.entries(item.params)) {
        if (typeof entry === 'string' || typeof entry === 'boolean') params[key] = entry
        else if (typeof entry === 'number' && Number.isFinite(entry)) params[key] = entry
      }
    }
    acc.push({
      instanceId,
      code: item.code.trim(),
      params,
      visible: pickBoolean(item.visible, true),
      timeframe: normalizeIndicatorTimeframe(item.timeframe),
    })
    return acc
  }, [])
}

function normalizeConnState(raw: unknown): ExchangeConnState {
  if (!isRecord(raw)) return { ok: false, at: null }
  return {
    ok: pickBoolean(raw.ok, false),
    at: finiteNumber(raw.at),
  }
}

export function normalizeApiUrl(value: string): string {
  return value.trim().replace(/\/+$/, '')
}

export function isValidApiUrl(value: string): boolean {
  const trimmed = value.trim()
  if (trimmed === '') return true
  if (trimmed.startsWith('/')) {
    return !trimmed.startsWith('//') && !/\s/.test(trimmed)
  }
  try {
    const parsed = new URL(trimmed)
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && parsed.hostname !== ''
  } catch {
    return false
  }
}

export function normalizeSettings(raw: unknown): DashboardSettings {
  const source = isRecord(raw) ? raw : {}
  return {
    chartStyle: pickEnum(source.chartStyle, CHART_STYLES, DEFAULT_SETTINGS.chartStyle),
    candlePalette: pickEnum(
      source.candlePalette,
      CANDLE_PALETTES,
      DEFAULT_SETTINGS.candlePalette,
    ),
    volume: pickBoolean(source.volume, DEFAULT_SETTINGS.volume),
    grid: pickBoolean(source.grid, DEFAULT_SETTINGS.grid),
    crosshair: pickBoolean(source.crosshair, DEFAULT_SETTINGS.crosshair),
    timezone: pickEnum(source.timezone, TIMEZONES, DEFAULT_SETTINGS.timezone),
    defaultSymbol: pickString(source.defaultSymbol, DEFAULT_SETTINGS.defaultSymbol).trim(),
    showInactiveSymbols: pickBoolean(
      source.showInactiveSymbols,
      DEFAULT_SETTINGS.showInactiveSymbols,
    ),
    apiUrl: normalizeApiUrl(pickString(source.apiUrl, DEFAULT_SETTINGS.apiUrl)),
    confirmClose: pickBoolean(source.confirmClose, DEFAULT_SETTINGS.confirmClose),
    liveRefresh: pickEnum(
      source.liveRefresh,
      LIVE_REFRESH_VALUES,
      DEFAULT_SETTINGS.liveRefresh,
    ),
    sounds: pickBoolean(source.sounds, DEFAULT_SETTINGS.sounds),
    density: pickEnum(source.density, DENSITIES, DEFAULT_SETTINGS.density),
    conn: {
      finam: normalizeConnState(isRecord(source.conn) ? source.conn.finam : undefined),
      hyperliquid: normalizeConnState(
        isRecord(source.conn) ? source.conn.hyperliquid : undefined,
      ),
    },
    riskToBacktest: pickBoolean(source.riskToBacktest, DEFAULT_SETTINGS.riskToBacktest),
    motion: pickBoolean(source.motion, DEFAULT_SETTINGS.motion),
    graphIndicators: normalizeGraphIndicators(source.graphIndicators),
  }
}

function storage(): Storage | null {
  return typeof localStorage === 'undefined' ? null : localStorage
}

export function loadSettings(): DashboardSettings {
  const store = storage()
  if (!store) return cloneSettings(DEFAULT_SETTINGS)
  try {
    const raw = store.getItem(SETTINGS_STORAGE_KEY)
    return raw ? normalizeSettings(JSON.parse(raw)) : cloneSettings(DEFAULT_SETTINGS)
  } catch {
    return cloneSettings(DEFAULT_SETTINGS)
  }
}

let snapshot = loadSettings()

export function getSettingsSnapshot(): DashboardSettings {
  return snapshot
}

export function setSettingsSnapshot(settings: DashboardSettings): void {
  snapshot = normalizeSettings(settings)
  const store = storage()
  if (!store) return
  try {
    store.setItem(SETTINGS_STORAGE_KEY, JSON.stringify(snapshot))
  } catch {
    /* localStorage can be unavailable in private mode */
  }
}

export function resetSettingsSnapshot(): DashboardSettings {
  snapshot = cloneSettings(DEFAULT_SETTINGS)
  const store = storage()
  if (store) {
    try {
      store.removeItem(SETTINGS_STORAGE_KEY)
    } catch {
      /* localStorage can be unavailable in private mode */
    }
  }
  return snapshot
}

/** Money value of one trade's risk: equity × pct / 100. */
export function riskMoney(equity: number, pct: number): number {
  if (!Number.isFinite(equity) || !Number.isFinite(pct)) return 0
  return (equity * pct) / 100
}

const moneyFormats = new Map<string, Intl.NumberFormat>()

function numberFormat(locale: string, fractionDigits: number): Intl.NumberFormat {
  const key = `${locale}:${fractionDigits}`
  const cached = moneyFormats.get(key)
  if (cached) return cached
  let formatter: Intl.NumberFormat
  try {
    formatter = new Intl.NumberFormat(locale || 'ru-RU', {
      minimumFractionDigits: fractionDigits,
      maximumFractionDigits: fractionDigits,
    })
  } catch {
    formatter = new Intl.NumberFormat('ru-RU', {
      minimumFractionDigits: fractionDigits,
      maximumFractionDigits: fractionDigits,
    })
  }
  moneyFormats.set(key, formatter)
  return formatter
}

/** Percentage with a comma decimal separator and an optional leading sign. */
export function formatPct(value: number, dp = 1, signed = false): string {
  if (!Number.isFinite(value)) return '—'
  const formatted = numberFormat('ru-RU', dp).format(Math.abs(value))
  const sign = value < 0 ? '−' : value > 0 && signed ? '+' : ''
  return `${sign}${formatted}%`
}

const ALL_SETTINGS_SECTIONS: SettingsSectionId[] = [
  'providers',
  'schedule',
  'users',
  'exchange',
  'account',
  'general',
]

const ADMIN_ONLY_SETTINGS_SECTIONS: readonly SettingsSectionId[] = [
  'providers',
  'schedule',
  'users',
]

export function visibleSettingsSections(role: AuthRole): SettingsSectionId[] {
  if (role === 'admin') return [...ALL_SETTINGS_SECTIONS]
  return ALL_SETTINGS_SECTIONS.filter(
    (id) => !ADMIN_ONLY_SETTINGS_SECTIONS.includes(id),
  )
}
