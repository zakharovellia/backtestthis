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
  const reader = response.body?.getReader()
  if (!reader) return 'ended'

  const parser = createSseParser()
  const decoder = new TextDecoder()
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) return 'ended'
      for (const message of parser.push(decoder.decode(value, { stream: true }))) {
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