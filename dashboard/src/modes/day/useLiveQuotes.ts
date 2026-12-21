import { useEffect, useRef, useState } from 'react'

import { openLiveStream } from '@/api/liveStream'
import { fetchLastQuote, type Quote } from '@/api/quotes'
import { classifyLiveFailure } from '@/api/sse'

import {
  isMinuteGap,
  LIVE_POLL_INTERVAL_MS,
  LIVE_STREAM_RETRY_MS,
  mergeLiveBars,
  type LiveFeedMode,
} from './liveData'

export const INDICATOR_THROTTLE_MS = 1000

export function useThrottledValue<T>(
  value: T,
  intervalMs: number,
  resetKey?: string,
): T {
  const [throttled, setThrottled] = useState<{ key: string | undefined; value: T }>(() => ({
    key: resetKey,
    value,
  }))
  const latest = useRef(value)
  const keyRef = useRef(resetKey)
  const timer = useRef<number | undefined>(undefined)
  const lastAt = useRef(0)

  useEffect(
    () => () => {
      if (timer.current !== undefined) {
        window.clearTimeout(timer.current)
        timer.current = undefined
      }
    },
    [],
  )

  useEffect(() => {
    latest.current = value
    if (keyRef.current !== resetKey) {
      keyRef.current = resetKey
      if (timer.current !== undefined) {
        window.clearTimeout(timer.current)
        timer.current = undefined
      }
      lastAt.current = Date.now()
      setThrottled({ key: resetKey, value })
      return
    }
    if (timer.current !== undefined) return
    const wait = Math.max(0, intervalMs - (Date.now() - lastAt.current))
    timer.current = window.setTimeout(() => {
      timer.current = undefined
      lastAt.current = Date.now()
      setThrottled({ key: keyRef.current, value: latest.current })
    }, wait)
  }, [value, intervalMs, resetKey])

  return throttled.key === resetKey ? throttled.value : value
}

export interface LiveQuotes {
  bars: Quote[]
  mode: LiveFeedMode
  reloadKey: number
}

export function useLiveQuotes(
  symbol: string,
  enabled: boolean,
  exchange?: string,
  resetKey?: string,
): LiveQuotes {
  const [bars, setBars] = useState<Quote[]>([])
  const [mode, setMode] = useState<LiveFeedMode>(() => (enabled && symbol ? 'stream' : 'off'))
  const [reloadKey, setReloadKey] = useState(0)
  const symbolRef = useRef(symbol)
  const resetKeyRef = useRef(resetKey)
  const exchangeRef = useRef(exchange)
  exchangeRef.current = exchange
  const newestRef = useRef<string | null>(null)
  const modeRef = useRef<LiveFeedMode>(mode)

  useEffect(() => {
    const contextChanged = symbolRef.current !== symbol || resetKeyRef.current !== resetKey
    symbolRef.current = symbol
    resetKeyRef.current = resetKey
    if (!enabled || !symbol) {
      newestRef.current = null
      setBars([])
      setMode('off')
      return
    }
    if (contextChanged) {
      newestRef.current = null
      setBars([])
      setMode('stream')
      return
    }
    setMode((current) => (current === 'off' ? 'stream' : current))
  }, [symbol, enabled, resetKey])

  useEffect(() => {
    const previous = modeRef.current
    modeRef.current = mode
    if (previous === 'polling' && mode === 'stream') {
      newestRef.current = null
      setBars([])
      setReloadKey((value) => value + 1)
    }
  }, [mode])

  useEffect(() => {
    if (!enabled || !symbol || mode === 'off') return
    let cancelled = false
    const controller = new AbortController()

    const push = (bar: Quote) => {
      const newest = newestRef.current
      const nextMs = Date.parse(bar.datetime)
      const newestMs = newest ? Date.parse(newest) : Number.NEGATIVE_INFINITY
      if (Number.isFinite(nextMs) && nextMs >= newestMs) {
        newestRef.current = bar.datetime
      }
      if (isMinuteGap(newest, bar.datetime)) {
        setBars([])
        setReloadKey((value) => value + 1)
        return
      }
      setBars((current) => mergeLiveBars(current, [bar]))
    }

    if (mode === 'polling') {
      let timer: number | undefined
      const tick = async () => {
        try {
          const quote = await fetchLastQuote(symbol, '1min', true, exchangeRef.current)
          if (!cancelled && quote) push(quote)
        } catch (error) {
          if (classifyLiveFailure(error) === 'unauthorized') {
            setMode('off')
            return
          }
        }
        if (!cancelled) timer = window.setTimeout(tick, LIVE_POLL_INTERVAL_MS)
      }
      const retry = window.setTimeout(() => {
        if (!cancelled) setMode('stream')
      }, LIVE_STREAM_RETRY_MS)
      void tick()
      return () => {
        cancelled = true
        window.clearTimeout(timer)
        window.clearTimeout(retry)
      }
    }

    openLiveStream(
      [symbol],
      {
        onBar: (event) => {
          if (!cancelled) push(event.bar)
        },
      },
      controller.signal,
    )
      .then((outcome) => {
        if (cancelled) return
        if (outcome === 'unauthorized') {
          setMode('off')
          return
        }
        setMode('polling')
      })
      .catch((error: unknown) => {
        if (cancelled || controller.signal.aborted) return
        if (classifyLiveFailure(error) === 'unauthorized') setMode('off')
        else setMode('polling')
      })

    return () => {
      cancelled = true
      controller.abort()
    }
  }, [symbol, enabled, mode])

  return { bars, mode, reloadKey }
}