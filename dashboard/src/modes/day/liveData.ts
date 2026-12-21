import type { Quote } from '@/api/quotes'

export const LIVE_POLL_INTERVAL_MS = 1000
export const LIVE_STREAM_RETRY_MS = 15000
export const MINUTE_SECONDS = 60

export type LiveFeedMode = 'off' | 'stream' | 'polling'

export function mergeLiveBars(history: Quote[], live: Quote[]): Quote[] {
  if (!live.length) return history
  const bySecond = new Map<number, Quote>()
  for (const bar of history) {
    const seconds = Math.floor(Date.parse(bar.datetime) / 1000)
    if (!Number.isFinite(seconds)) continue
    bySecond.set(seconds, bar)
  }
  for (const bar of live) {
    const seconds = Math.floor(Date.parse(bar.datetime) / 1000)
    if (!Number.isFinite(seconds)) continue
    bySecond.set(seconds, bar)
  }
  return [...bySecond.entries()]
    .sort(([left], [right]) => left - right)
    .map(([, bar]) => bar)
}

export function aggregateMinutes(bars: Quote[], bucketSeconds: number): Quote[] {
  if (bucketSeconds <= MINUTE_SECONDS || bars.length === 0) return bars
  const buckets = new Map<number, Quote>()
  for (const bar of bars) {
    const seconds = Math.floor(Date.parse(bar.datetime) / 1000)
    if (!Number.isFinite(seconds)) continue
    const start = seconds - (seconds % bucketSeconds)
    const bucket = buckets.get(start)
    if (!bucket) {
      buckets.set(start, {
        datetime: stampOf(start),
        open: bar.open,
        high: bar.high,
        low: bar.low,
        close: bar.close,
        volume: bar.volume,
      })
      continue
    }
    bucket.high = Math.max(bucket.high, bar.high)
    bucket.low = Math.min(bucket.low, bar.low)
    bucket.close = bar.close
    bucket.volume += bar.volume
  }
  return [...buckets.entries()]
    .sort(([left], [right]) => left - right)
    .map(([, bar]) => bar)
}

export function isMinuteGap(newest: string | null, next: string): boolean {
  if (!newest) return false
  const older = Date.parse(newest)
  const newer = Date.parse(next)
  if (!Number.isFinite(older) || !Number.isFinite(newer)) return false
  return newer - older > MINUTE_SECONDS * 1000
}

function stampOf(seconds: number): string {
  return new Date(seconds * 1000).toISOString().replace(/\.000Z$/, 'Z')
}