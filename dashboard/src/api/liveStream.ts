import { getSettingsSnapshot } from '@/settings/settings'

import { effectiveApiBaseUrl } from './client'
import {
  createSseParser,
  LiveStreamError,
  parseLiveBar,
  type LiveBarEvent,
} from './sse'

export interface LiveStreamHandlers {
  onBar: (event: LiveBarEvent) => void
  onHeartbeat?: () => void
}

export type LiveStreamOutcome = 'ended' | 'unauthorized'

export async function openLiveStream(
  symbols: string[],
  handlers: LiveStreamHandlers,
  signal: AbortSignal,
): Promise<LiveStreamOutcome> {
  const base = effectiveApiBaseUrl(getSettingsSnapshot().apiUrl)
  const query = encodeURIComponent(symbols.join(','))
  const response = await fetch(`${base}/api/LiveStream?symbols=${query}`, {
    method: 'GET',
    credentials: 'include',
    headers: { Accept: 'text/event-stream' },
    signal,
  })
  if (!response.ok) {
    throw new LiveStreamError(response.status, await detailOf(response))
  }
  const contentType = response.headers.get('content-type') ?? ''
  if (contentType && !contentType.toLowerCase().includes('text/event-stream')) {
    throw new LiveStreamError(502, 'Unexpected stream content type')
  }
  const reader = response.body?.getReader()
  if (!reader) return 'ended'

  const parser = createSseParser()
  const decoder = new TextDecoder()
  const handleMessages = (messages: ReturnType<typeof parser.push>): LiveStreamOutcome | null => {
    for (const message of messages) {
      if (message.event === 'bar') {
        const event = parseLiveBar(message.data)
        if (event) handlers.onBar(event)
        continue
      }
      if (message.event === 'heartbeat') {
        handlers.onHeartbeat?.()
        continue
      }
      if (message.event === 'unauthorized') return 'unauthorized'
    }
    return null
  }
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) {
        const tail = decoder.decode()
        if (tail) {
          const outcome = handleMessages(parser.push(tail))
          if (outcome) return outcome
        }
        const flushed = handleMessages(parser.flush())
        if (flushed) return flushed
        return 'ended'
      }
      const outcome = handleMessages(parser.push(decoder.decode(value, { stream: true })))
      if (outcome) return outcome
    }
  } finally {
    reader.cancel().catch(() => undefined)
  }
}

async function detailOf(response: Response): Promise<string> {
  const fallback = `HTTP ${response.status}`
  try {
    const payload: unknown = await response.json()
    if (typeof payload === 'object' && payload !== null && 'detail' in payload) {
      const detail = payload.detail
      if (typeof detail === 'string' && detail.trim()) return detail
    }
  } catch {
    return fallback
  }
  return fallback
}