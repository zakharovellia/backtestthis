import type { Quote } from '@/api/quotes'
import type { TradingHours } from '@/api/tradingHours'
import type { TranslationKey } from '@/i18n/translations'
import type { CandlePalette } from '@/settings/settings'

export const SESSION_TIME_ZONE = 'Europe/Moscow'
export const HISTORY_DAYS = 5 * 366
export const D1_VISIBLE_SESSIONS = 110
export const H1_CONTEXT_SESSIONS = 30
export const H1_VISIBLE_SESSIONS = 7

export type Timeframe = 'D1' | 'H1' | 'M1'

export type DaySourceState = 'idle' | 'loading' | 'ready' | 'empty' | 'error'

export interface DayPaneSources {
  symbols: DaySourceState
  daily: DaySourceState
  pane: DaySourceState
}

export type DayPaneState =
  | { status: 'ready' }
  | { status: 'loading' }
  | { status: 'error' }
  | { status: 'empty'; reason: 'noSymbols' | 'noQuotes' }

export function dayPaneState(sources: DayPaneSources): DayPaneState {
  if (sources.symbols === 'loading' || sources.symbols === 'idle') return { status: 'loading' }
  if (sources.symbols === 'error') return { status: 'error' }
  if (sources.symbols === 'empty') return { status: 'empty', reason: 'noSymbols' }
  if (sources.daily === 'error') return { status: 'error' }
  if (sources.daily === 'empty') return { status: 'empty', reason: 'noQuotes' }
  if (sources.daily !== 'ready') return { status: 'loading' }
  if (sources.pane === 'error') return { status: 'error' }
  if (sources.pane === 'empty') return { status: 'empty', reason: 'noQuotes' }
  if (sources.pane === 'ready') return { status: 'ready' }
  return { status: 'loading' }
}

export function dayPaneStatusText(state: DayPaneState): TranslationKey | null {
  if (state.status === 'ready') return null
  if (state.status === 'loading') return 'day.loading'
  if (state.status === 'error') return 'day.error'
  return state.reason === 'noSymbols' ? 'day.symbolsEmpty' : 'day.noData'
}

export type DayPaneStatus = 'idle' | 'loading' | 'ready' | 'empty' | 'error'

export interface DayPaneData {
  key: string
  date: string
  quotes: Quote[]
  status: DayPaneStatus
  interval: string
}

export const IDLE_DAY_PANE: DayPaneData = {
  key: '',
  date: '',
  quotes: [],
  status: 'idle',
  interval: '',
}

export interface DayHistoryState {
  daily: Quote[]
  sessionIndex: number
  hourly: DayPaneData
  minute: DayPaneData
}

export function emptyDayHistory(): DayHistoryState {
  return { daily: [], sessionIndex: -1, hourly: IDLE_DAY_PANE, minute: IDLE_DAY_PANE }
}

export function shouldClearDayHistory(symbol: string, loadedSymbol: string): boolean {
  return symbol === '' && loadedSymbol !== ''
}

export type MinuteInterval = '1min' | '5min' | '15min'

export const MINUTE_INTERVALS: readonly MinuteInterval[] = ['1min', '5min', '15min']

export const CHART_COLORS = {
  blue: '#0A84FF',
  green: '#30D158',
  red: '#FF453A',
  orange: '#FF9F0A',
  purple: '#BF5AF2',
  teal: '#64D2FF',
  pink: '#FF375F',
  yellow: '#FFD60A',
  gray: '#8E8E93',
} as const

export function minuteBadge(interval: MinuteInterval): string {
  if (interval === '5min') return 'M5'
  if (interval === '15min') return 'M15'
  return 'M1'
}

export function minuteLabel(interval: MinuteInterval): string {
  if (interval === '5min') return '5m'
  if (interval === '15min') return '15m'
  return '1m'
}

export function intervalSeconds(interval: MinuteInterval): number {
  if (interval === '5min') return 300
  if (interval === '15min') return 900
  return 60
}

export interface LevelLines {
  pdh: number
  pdl: number
  pdc: number
}

export type DayType = 'up' | 'down' | 'inside' | 'outside' | 'flat'

export interface SessionSummary {
  open: number
  high: number
  low: number
  close: number
  volume: number
  previousClose: number | null
  change: number
  changePct: number
  gap: number
  gapPct: number
  range: number
  rangePct: number | null
  rangeAtr: number | null
  volumeRatio: number | null
  dayType: DayType
}

export interface ChartPalette {
  up: string
  down: string
}

const isoDateFormatters = new Map<string, Intl.DateTimeFormat>()

export function isoDateInTimeZone(date: Date, timeZone = SESSION_TIME_ZONE): string {
  const zone = timeZone || SESSION_TIME_ZONE
  let formatter = isoDateFormatters.get(zone)
  if (!formatter) {
    try {
      formatter = new Intl.DateTimeFormat('en-CA', {
        timeZone: zone,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
      })
      isoDateFormatters.set(zone, formatter)
    } catch {
      if (zone !== SESSION_TIME_ZONE) return isoDateInTimeZone(date, SESSION_TIME_ZONE)
      throw new RangeError(`Invalid time zone: ${zone}`)
    }
  }
  return formatter.format(date)
}

export function sessionDateOf(datetime: string, timeZone = SESSION_TIME_ZONE): string {
  const date = new Date(datetime)
  if (Number.isNaN(date.getTime())) return ''
  return isoDateInTimeZone(date, timeZone)
}

export function sessionDates(daily: Quote[], timeZone = SESSION_TIME_ZONE): string[] {
  return daily.map((quote) => sessionDateOf(quote.datetime, timeZone))
}

export function clampIndex(index: number, length: number): number {
  if (length <= 0) return -1
  return Math.min(length - 1, Math.max(0, index))
}

export function shiftIsoDate(isoDate: string, days: number): string {
  const date = new Date(`${isoDate}T12:00:00Z`)
  date.setUTCDate(date.getUTCDate() + days)
  return date.toISOString().slice(0, 10)
}

export function isoDayStart(isoDate: string): string {
  return `${isoDate}T00:00:00Z`
}

export function isoDayEnd(isoDate: string): string {
  return `${isoDate}T23:59:59Z`
}

export function isoMonthOf(isoDate: string): string {
  return isoDate.slice(0, 7)
}

export function shiftIsoMonth(monthKey: string, delta: number): string {
  const [year, month] = monthKey.split('-').map(Number)
  return new Date(Date.UTC(year, month - 1 + delta, 1)).toISOString().slice(0, 7)
}

export function isoMonthEnd(monthKey: string): string {
  const [year, month] = monthKey.split('-').map(Number)
  const lastDay = new Date(Date.UTC(year, month, 0)).getUTCDate()
  return `${monthKey}-${String(lastDay).padStart(2, '0')}`
}

export interface CalendarCell {
  iso: string | null
  day: number | null
}

export function monthGrid(monthKey: string): CalendarCell[] {
  const [year, month] = monthKey.split('-').map(Number)
  const firstDay = new Date(Date.UTC(year, month - 1, 1))
  const leading = (firstDay.getUTCDay() + 6) % 7
  const daysInMonth = new Date(Date.UTC(year, month, 0)).getUTCDate()
  const cells: CalendarCell[] = []
  for (let index = 0; index < leading; index += 1) cells.push({ iso: null, day: null })
  for (let day = 1; day <= daysInMonth; day += 1) {
    cells.push({ iso: `${monthKey}-${String(day).padStart(2, '0')}`, day })
  }
  while (cells.length < 42) cells.push({ iso: null, day: null })
  return cells
}

export function candleColors(palette: CandlePalette): ChartPalette {
  if (palette === 'teal-orange') return { up: '#64D2FF', down: '#FF9F0A' }
  if (palette === 'mono') return { up: 'rgba(255, 255, 255, 0.85)', down: 'rgba(235, 235, 245, 0.38)' }
  return { up: '#30D158', down: '#FF453A' }
}

export function findDailyBar(daily: Quote[], isoDate: string): { bar: Quote; index: number } | null {
  const index = daily.findIndex((quote) => sessionDateOf(quote.datetime) === isoDate)
  if (index < 0) return null
  return { bar: daily[index], index }
}

export function findPreviousDailyBar(daily: Quote[], isoDate: string): Quote | null {
  for (let index = daily.length - 1; index >= 0; index -= 1) {
    if (sessionDateOf(daily[index].datetime) < isoDate) return daily[index]
  }
  return null
}

export function atr(quotes: Quote[], period = 14): number | null {
  if (quotes.length < 2) return null
  const trueRanges: number[] = []
  for (let index = 1; index < quotes.length; index += 1) {
    const previous = quotes[index - 1]
    const current = quotes[index]
    trueRanges.push(
      Math.max(
        current.high - current.low,
        Math.abs(current.high - previous.close),
        Math.abs(current.low - previous.close),
      ),
    )
  }
  const window = trueRanges.slice(-period)
  if (!window.length) return null
  return window.reduce((sum, value) => sum + value, 0) / window.length
}

function classifyDay(day: Quote, previous: Quote | null): DayType {
  if (!previous) return 'flat'
  if (day.high > previous.high && day.low < previous.low) return 'outside'
  if (day.high <= previous.high && day.low >= previous.low) return 'inside'
  if (day.close > previous.close) return 'up'
  if (day.close < previous.close) return 'down'
  return 'flat'
}

export function computeSessionSummary(
  daily: Quote[],
  isoDate: string,
  averagePeriod = 20,
): SessionSummary | null {
  const found = findDailyBar(daily, isoDate)
  if (!found) return null
  return computeSessionSummaryAt(daily, found.index, averagePeriod)
}

export function computeSessionSummaryAt(
  daily: Quote[],
  index: number,
  averagePeriod = 20,
): SessionSummary | null {
  const bar = daily[index]
  if (!bar) return null
  const previous = index > 0 ? daily[index - 1] : null
  const change = previous ? bar.close - previous.close : 0
  const changePct = previous && previous.close !== 0 ? (change / previous.close) * 100 : 0
  const gap = previous ? bar.open - previous.close : 0
  const gapPct = previous && previous.close !== 0 ? (gap / previous.close) * 100 : 0
  const previousAtr = atr(daily.slice(0, index), 14)
  const rangeAtr =
    previousAtr && previousAtr > 0 ? (bar.high - bar.low) / previousAtr : null
  const volumeHistory = daily
    .slice(Math.max(0, index - averagePeriod), index)
    .map((quote) => quote.volume)
  const averageVolume = volumeHistory.length
    ? volumeHistory.reduce((sum, value) => sum + value, 0) / volumeHistory.length
    : null
  const volumeRatio =
    averageVolume && averageVolume > 0 ? bar.volume / averageVolume : null
  const range = bar.high - bar.low
  const previousClose = previous ? previous.close : null
  return {
    open: bar.open,
    high: bar.high,
    low: bar.low,
    close: bar.close,
    volume: bar.volume,
    previousClose,
    change,
    changePct,
    gap,
    gapPct,
    range,
    rangePct: previousClose ? (range / previousClose) * 100 : null,
    rangeAtr,
    volumeRatio,
    dayType: classifyDay(bar, previous),
  }
}

export function buildLevelLines(daily: Quote[], isoDate: string): LevelLines | null {
  const previous = findPreviousDailyBar(daily, isoDate)
  if (!previous) return null
  return { pdh: previous.high, pdl: previous.low, pdc: previous.close }
}

export function buildLevelLinesAt(daily: Quote[], index: number): LevelLines | null {
  const previous = index > 0 ? daily[index - 1] : null
  if (!previous) return null
  return { pdh: previous.high, pdl: previous.low, pdc: previous.close }
}

export function sessionReturnAt(daily: Quote[], index: number): number | null {
  const bar = daily[index]
  if (!bar) return null
  const base = index > 0 ? daily[index - 1].close : bar.open
  if (!base) return null
  return bar.close / base - 1
}

export function typicalAbsReturn(daily: Quote[]): number {
  let sum = 0
  let count = 0
  for (let index = 1; index < daily.length; index += 1) {
    const value = sessionReturnAt(daily, index)
    if (value === null || !Number.isFinite(value)) continue
    sum += Math.abs(value)
    count += 1
  }
  return count ? sum / count : 0.01
}

export function returnIntensity(value: number, typical: number): number {
  const scale = typical > 0 ? typical * 2.2 : 0.02
  return Math.min(0.4, Math.max(0.06, Math.abs(value) / scale))
}

export function pricePrecision(quotes: Quote[], maxPrecision = 6): number {
  const values: number[] = []
  for (const quote of quotes) values.push(quote.open, quote.high, quote.low, quote.close)
  if (!values.length) return 2
  for (let precision = 0; precision <= maxPrecision; precision += 1) {
    const factor = 10 ** precision
    const exact = values.every((value) => {
      const scaled = value * factor
      return Math.abs(Math.round(scaled) - scaled) < 1e-6
    })
    if (exact) return precision
  }
  return maxPrecision
}

export function pricePrecisionFor(...sources: Quote[][]): number {
  for (const source of sources) {
    if (source.length) return pricePrecision(source)
  }
  return 2
}

export function roundToPrecision(value: number, precision: number): number {
  const factor = 10 ** precision
  return Math.round(value * factor) / factor
}

export function floorIndex(times: number[], time: number): number {
  let low = 0
  let high = times.length - 1
  let answer = -1
  while (low <= high) {
    const middle = (low + high) >> 1
    if (times[middle] <= time) {
      answer = middle
      low = middle + 1
    } else {
      high = middle - 1
    }
  }
  return answer
}

export function timeToLogical(times: number[], time: number): number | null {
  const count = times.length
  if (!count || !Number.isFinite(time)) return null
  if (time === times[0]) return 0
  if (time < times[0]) {
    const step = count > 1 ? times[1] - times[0] : 60
    if (!Number.isFinite(step) || step <= 0) return null
    return (time - times[0]) / step
  }
  if (time === times[count - 1]) return count - 1
  if (time > times[count - 1]) {
    const step = count > 1 ? times[count - 1] - times[count - 2] : 60
    if (!Number.isFinite(step) || step <= 0) return null
    return count - 1 + (time - times[count - 1]) / step
  }
  const index = floorIndex(times, time)
  if (index < 0 || index + 1 >= count) return null
  const span = times[index + 1] - times[index]
  if (!Number.isFinite(span) || span <= 0) return null
  return index + (time - times[index]) / span
}

export function logicalToTime(times: number[], logical: number): number | null {
  const count = times.length
  if (!count || !Number.isFinite(logical)) return null
  if (logical === 0) return times[0]
  if (logical < 0) {
    const step = count > 1 ? times[1] - times[0] : 60
    if (!Number.isFinite(step) || step <= 0) return null
    return times[0] + logical * step
  }
  if (logical === count - 1) return times[count - 1]
  if (logical > count - 1) {
    const step = count > 1 ? times[count - 1] - times[count - 2] : 60
    if (!Number.isFinite(step) || step <= 0) return null
    return times[count - 1] + (logical - (count - 1)) * step
  }
  const index = Math.floor(logical)
  const span = times[index + 1] - times[index]
  if (!Number.isFinite(span) || span <= 0) return null
  return times[index] + (logical - index) * span
}

export function sessionBounds(
  quotes: Quote[],
  isoDate: string,
): { from: string; to: string } | null {
  let from: string | null = null
  let to: string | null = null
  for (const quote of quotes) {
    if (sessionDateOf(quote.datetime) !== isoDate) continue
    if (from === null) from = quote.datetime
    to = quote.datetime
  }
  return from && to ? { from, to } : null
}

export function firstBarOnOrAfter(quotes: Quote[], isoDate: string): string | null {
  for (const quote of quotes) {
    if (sessionDateOf(quote.datetime) >= isoDate) return quote.datetime
  }
  return null
}

export function countSessions(quotes: Quote[]): number {
  const dates = new Set<string>()
  for (const quote of quotes) dates.add(sessionDateOf(quote.datetime))
  return dates.size
}

export function activeTradingDate(hours: TradingHours | null, now: Date): string | null {
  if (!hours?.is_trading_day || !hours.trading_start_utc || !hours.trading_end_utc) return null
  const start = new Date(hours.trading_start_utc).getTime()
  const end = new Date(hours.trading_end_utc).getTime()
  const at = now.getTime()
  if (!Number.isFinite(start) || !Number.isFinite(end) || at < start || at >= end) return null
  try {
    return isoDateInTimeZone(now, hours.exchange_timezone || SESSION_TIME_ZONE)
  } catch {
    return isoDateInTimeZone(now, SESSION_TIME_ZONE)
  }
}

export function sessionsWithCurrent(dates: string[], current: string | null): string[] {
  if (!current || dates.includes(current)) return dates
  const last = dates[dates.length - 1]
  if (last && current < last) return dates
  return [...dates, current]
}

export function liveDailyDatetime(history: Quote[], sessionDate: string): string {
  const last = history[history.length - 1]
  if (last) {
    const lastSession = sessionDateOf(last.datetime)
    const lastTime = Date.parse(last.datetime)
    const lastDay = Date.parse(`${lastSession}T00:00:00Z`)
    const targetDay = Date.parse(`${sessionDate}T00:00:00Z`)
    if (Number.isFinite(lastTime) && Number.isFinite(lastDay) && Number.isFinite(targetDay)) {
      return new Date(lastTime + (targetDay - lastDay)).toISOString().replace(/\.000Z$/, 'Z')
    }
  }
  return `${sessionDate}T00:00:00Z`
}

export function mergeDailyLiveBar(history: Quote[], liveBar: Quote, sessionDate: string): Quote[] {
  const index = history.findIndex((quote) => sessionDateOf(quote.datetime) === sessionDate)
  const datetime = index >= 0 ? history[index].datetime : liveDailyDatetime(history, sessionDate)
  const next = { ...liveBar, datetime }
  if (index >= 0) {
    return history.map((quote, position) => (position === index ? next : quote))
  }
  return [...history, next].sort((left, right) => {
    const leftMs = Date.parse(left.datetime)
    const rightMs = Date.parse(right.datetime)
    if (Number.isFinite(leftMs) && Number.isFinite(rightMs)) return leftMs - rightMs
    return left.datetime.localeCompare(right.datetime)
  })
}

export type PluralForm = 'one' | 'few' | 'many' | 'other'

export function pluralForm(locale: string, count: number): PluralForm {
  const category = new Intl.PluralRules(locale).select(count)
  return category === 'one' || category === 'few' || category === 'many' ? category : 'other'
}

function capitalize(value: string): string {
  return value ? value.charAt(0).toLocaleUpperCase() + value.slice(1) : value
}

function utcNoon(isoDate: string): Date {
  return new Date(`${isoDate}T12:00:00Z`)
}

export function formatSessionTitle(isoDate: string, locale: string): string {
  const date = utcNoon(isoDate)
  if (Number.isNaN(date.getTime())) return isoDate
  if (locale.startsWith('ru')) {
    const weekday = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' }).format(date)
    const dayMonth = new Intl.DateTimeFormat(locale, {
      day: 'numeric',
      month: 'long',
      timeZone: 'UTC',
    }).format(date)
    return `${capitalize(weekday)}, ${dayMonth} ${date.getUTCFullYear()}`
  }
  return new Intl.DateTimeFormat(locale, {
    weekday: 'short',
    day: 'numeric',
    month: 'long',
    year: 'numeric',
    timeZone: 'UTC',
  }).format(date)
}

export function formatShortDate(isoDate: string, locale: string, withYear = false): string {
  const date = utcNoon(isoDate)
  if (Number.isNaN(date.getTime())) return isoDate
  const dayMonth = new Intl.DateTimeFormat(locale, {
    day: 'numeric',
    month: 'short',
    timeZone: 'UTC',
  }).format(date)
  return withYear ? `${dayMonth} ${date.getUTCFullYear()}` : dayMonth
}

export function formatWeekday(isoDate: string, locale: string): string {
  const date = utcNoon(isoDate)
  if (Number.isNaN(date.getTime())) return ''
  return new Intl.DateTimeFormat(locale, { weekday: 'long', timeZone: 'UTC' }).format(date)
}

export function weekdayLabels(locale: string): string[] {
  const formatter = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' })
  return Array.from({ length: 7 }, (_, index) =>
    capitalize(formatter.format(new Date(Date.UTC(2026, 0, 5 + index, 12)))),
  )
}
