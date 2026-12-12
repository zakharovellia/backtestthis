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

export function useThrottledValue<T>(value: T, intervalMs: number): T {
  const [throttled, setThrottled] = useState(value)
  const latest = useRef(value)
  const timer = useRef<number | undefined>(undefined)
  const lastAt = useRef(0)

  useEffect(
    () => () => {
      if (timer.current !== undefined) window.clearTimeout(timer.current)
    },
    [],
  )

  useEffect(() => {
    latest.current = value
    if (timer.current !== undefined) return
    const wait = Math.max(0, intervalMs - (Date.now() - lastAt.current))
    timer.current = window.setTimeout(() => {
      timer.current = undefined
      lastAt.current = Date.now()
      setThrottled(latest.current)
    }, wait)
  }, [value, intervalMs])

  return throttled
}

export interface LiveQuotes {
  bars: Quote[]
  mode: LiveFeedMode
  reloadKey: number
}

export function useLiveQuotes(symbol: string, enabled: boolean): LiveQuotes {
  const [bars, setBars] = useState<Quote[]>([])
  const [mode, setMode] = useState<LiveFeedMode>('off')
  const [reloadKey, setReloadKey] = useState(0)
  const symbolRef = useRef(symbol)
  const newestRef = useRef<string | null>(null)
  const modeRef = useRef<LiveFeedMode>('off')

  useEffect(() => {
    if (symbolRef.current === symbol) return
    symbolRef.current = symbol
    newestRef.current = null
    setBars([])
    setReloadKey((value) => value + 1)
  }, [symbol])

  useEffect(() => {
    if (enabled) return
    newestRef.current = null
    setBars([])
    setMode('off')
  }, [enabled])

  useEffect(() => {
    const previous = modeRef.current
    modeRef.current = mode
    if (previous === 'off' || previous === mode) return
    setReloadKey((value) => value + 1)
  }, [mode])

  useEffect(() => {
    if (!enabled || !symbol) return
    let cancelled = false
    const controller = new AbortController()

    const push = (bar: Quote) => {
      const newest = newestRef.current
      newestRef.current = bar.datetime
      if (isMinuteGap(newest, bar.datetime)) setReloadKey((value) => value + 1)
      setBars((current) => mergeLiveBars(current, [bar]))
    }

    if (mode === 'polling') {
      let timer: number | undefined
      const tick = async () => {
        try {
          const quote = await fetchLastQuote(symbol, '1min', true)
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