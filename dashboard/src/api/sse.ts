import type { Quote } from './quotes'

export interface SseMessage {
  event: string
  data: string
}

export interface LiveBarEvent {
  symbol: string
  interval: string
  bar: Quote
  updated_at: string
  closed: boolean
}

export class LiveStreamError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'LiveStreamError'
    this.status = status
  }
}

export type LiveStreamFailure = 'unauthorized' | 'unavailable'

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function finiteNumber(source: Record<string, unknown>, key: string): number | null {
  const value = source[key]
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

export function classifyLiveFailure(error: unknown): LiveStreamFailure {
  const status = isRecord(error) ? error.status : undefined
  return status === 401 || status === 403 ? 'unauthorized' : 'unavailable'
}

const MAX_SSE_BUFFER_CHARS = 1024 * 1024

export function createSseParser(): {
  push: (chunk: string) => SseMessage[]
  flush: () => SseMessage[]
} {
  let buffer = ''
  return {
    push(chunk: string): SseMessage[] {
      buffer += chunk
      const messages: SseMessage[] = []
      let boundary = findBoundary(buffer)
      while (boundary) {
        const frame = buffer.slice(0, boundary.index)
        buffer = buffer.slice(boundary.index + boundary.length)
        const message = parseFrame(frame)
        if (message) messages.push(message)
        boundary = findBoundary(buffer)
      }
      if (buffer.length > MAX_SSE_BUFFER_CHARS) {
        buffer = ''
        throw new LiveStreamError(502, 'SSE frame exceeded buffer limit')
      }
      return messages
    },
    flush(): SseMessage[] {
      if (!buffer.trim()) {
        buffer = ''
        return []
      }
      const message = parseFrame(buffer)
      buffer = ''
      return message ? [message] : []
    },
  }
}

function findBoundary(buffer: string): { index: number; length: number } | null {
  const lineFeed = buffer.indexOf('\n\n')
  const carriageReturn = buffer.indexOf('\r\n\r\n')
  if (carriageReturn >= 0 && (lineFeed < 0 || carriageReturn < lineFeed)) {
    return { index: carriageReturn, length: 4 }
  }
  if (lineFeed >= 0) return { index: lineFeed, length: 2 }
  return null
}

function parseFrame(frame: string): SseMessage | null {
  let event = 'message'
  const data: string[] = []
  for (const rawLine of frame.split('\n')) {
    const line = rawLine.endsWith('\r') ? rawLine.slice(0, -1) : rawLine
    if (!line || line.startsWith(':')) continue
    const separator = line.indexOf(':')
    const field = separator < 0 ? line : line.slice(0, separator)
    const value = separator < 0 ? '' : line.slice(separator + 1).replace(/^ /, '')
    if (field === 'event') event = value
    else if (field === 'data') data.push(value)
  }
  if (!data.length) return null
  return { event, data: data.join('\n') }
}

function parseJson(data: string): unknown {
  try {
    return JSON.parse(data)
  } catch {
    return null
  }
}

export function parseLiveBar(data: string): LiveBarEvent | null {
  const payload = parseJson(data)
  if (!isRecord(payload) || !isRecord(payload.bar)) return null
  const candle = payload.bar
  const datetime = candle.datetime
  const open = finiteNumber(candle, 'open')
  const high = finiteNumber(candle, 'high')
  const low = finiteNumber(candle, 'low')
  const close = finiteNumber(candle, 'close')
  const volume = finiteNumber(candle, 'volume')
  const { symbol, interval, updated_at: updatedAt, closed } = payload
  if (typeof symbol !== 'string' || typeof interval !== 'string') return null
  if (typeof updatedAt !== 'string' || typeof closed !== 'boolean') return null
  if (typeof datetime !== 'string') return null
  if (open === null || high === null || low === null || close === null || volume === null) {
    return null
  }
  return {
    symbol,
    interval,
    updated_at: updatedAt,
    closed,
    bar: { datetime, open, high, low, close, volume },
  }
}