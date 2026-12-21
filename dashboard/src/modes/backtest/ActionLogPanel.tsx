import { useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatUtcTime } from './backtestFormat'
import {
  LOG_GROUPS,
  eventGroup,
  filterEvents,
  type BacktestEvent,
  type EventFilterState,
  type LogGroup,
} from './backtestResult'

const ROW_HEIGHT = 48
const ROW_HEIGHT_MOBILE = 58

interface ActionLogPanelProps {
  events: BacktestEvent[]
  total: number
  filter: EventFilterState
  onFilterChange: (patch: Partial<EventFilterState>) => void
  loadingMore: boolean
  hasMore: boolean
  onLoadMore: () => void
  onSelectEvent: (event: BacktestEvent) => void
  selectedOrdinal: number | null
}

function eventNumbers(event: BacktestEvent): string[] {
  const numbers: string[] = []
  if (event.price !== null) numbers.push(`@${event.price}`)
  if (event.stopLoss !== null) numbers.push(`SL ${event.stopLoss}`)
  if (event.takeProfit !== null) numbers.push(`TP ${event.takeProfit}`)
  if (event.qty !== null) numbers.push(`×${event.qty}`)
  return numbers
}

export function ActionLogPanel({
  events,
  total,
  filter,
  onFilterChange,
  loadingMore,
  hasMore,
  onLoadMore,
  onSelectEvent,
  selectedOrdinal,
}: ActionLogPanelProps) {
  const { t, locale } = useI18n()
  const scrollRef = useRef<HTMLDivElement | null>(null)
  const [scrollTop, setScrollTop] = useState(0)
  const [viewport, setViewport] = useState(360)
  const [compactRow, setCompactRow] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(max-width: 600px)').matches
      : false,
  )

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mq = window.matchMedia('(max-width: 600px)')
    const onChange = () => setCompactRow(mq.matches)
    onChange()
    if (typeof mq.addEventListener === 'function') {
      mq.addEventListener('change', onChange)
      return () => mq.removeEventListener('change', onChange)
    }
    mq.addListener(onChange)
    return () => mq.removeListener(onChange)
  }, [])

  const rowHeight = compactRow ? ROW_HEIGHT_MOBILE : ROW_HEIGHT

  const visible = useMemo(() => filterEvents(events, filter), [events, filter])
  const hasRows = visible.length > 0

  useEffect(() => {
    setScrollTop(0)
    if (scrollRef.current) scrollRef.current.scrollTop = 0
  }, [events, filter])

  useEffect(() => {
    if (!hasRows) return
    const node = scrollRef.current
    if (!node) return
    const resize = () => setViewport(node.clientHeight || 360)
    const observer = new ResizeObserver(resize)
    observer.observe(node)
    resize()
    return () => observer.disconnect()
  }, [hasRows])

  const counts = useMemo(() => {
    const result: Record<LogGroup, number> = {
      entry: 0,
      exit: 0,
      stop: 0,
      be: 0,
      timeout: 0,
      note: 0,
    }
    for (const event of events) result[eventGroup(event.kind)] += 1
    return result
  }, [events])

  const maxScrollTop = Math.max(0, visible.length * rowHeight - viewport)
  const clampedScrollTop = Math.min(scrollTop, maxScrollTop)
  const start = Math.max(0, Math.floor(clampedScrollTop / rowHeight) - 4)
  const end = Math.min(visible.length, Math.ceil((clampedScrollTop + viewport) / rowHeight) + 4)
  const slice = visible.slice(start, end)

  const toggleGroup = (group: LogGroup) => {
    const groups = filter.groups.includes(group)
      ? filter.groups.filter((item) => item !== group)
      : [...filter.groups, group]
    onFilterChange({ groups })
  }

  return (
    <div className="glass bt-card bt-card-wide bt-log">
      <div className="bt-card-head">
        <span className="bt-card-title">{t('bt.log.title')}</span>
        <span className="bt-card-sub">
          {t('bt.log.count', { shown: visible.length, total })}
        </span>
      </div>

      <div className="bt-log-filters">
        <div className="bt-log-groups">
          {LOG_GROUPS.map((group) => (
            <button
              key={group}
              type="button"
              className={`bt-log-group bt-log-group-${group}${
                filter.groups.includes(group) ? ' is-on' : ''
              }`}
              aria-pressed={filter.groups.includes(group)}
              onClick={() => toggleGroup(group)}
            >
              {t(`bt.log.group.${group}` as TranslationKey)}
              <span>{counts[group]}</span>
            </button>
          ))}
        </div>
        <div className="bt-log-tools">
          <input
            className="input"
            value={filter.query}
            placeholder={t('bt.log.search')}
            aria-label={t('bt.log.search')}
            onChange={(event) => onFilterChange({ query: event.target.value })}
          />
          <div className="segmented" role="group" aria-label={t('bt.table.side')}>
            {(['all', 'long', 'short'] as const).map((side) => (
              <button
                key={side}
                type="button"
                className={filter.side === side ? 'is-active' : undefined}
                aria-pressed={filter.side === side}
                onClick={() => onFilterChange({ side })}
              >
                {side === 'all'
                  ? t('bt.filter.all')
                  : side === 'long'
                    ? t('bt.filter.long')
                    : t('bt.filter.short')}
              </button>
            ))}
          </div>
        </div>
      </div>

      {visible.length ? (
        <div
          className="bt-log-scroll"
          ref={scrollRef}
          onScroll={(event) => setScrollTop(event.currentTarget.scrollTop)}
        >
          <div className="bt-log-inner" style={{ height: `${visible.length * rowHeight}px` }}>
            {slice.map((event, index) => {
              const position = start + index
              return (
                <button
                  key={event.ordinal || `${event.time}-${position}`}
                  type="button"
                  className={`bt-log-row${event.ordinal === selectedOrdinal ? ' is-cur' : ''}`}
                  style={{ top: `${position * rowHeight}px`, height: `${rowHeight}px` }}
                  onClick={() => onSelectEvent(event)}
                >
                  <span className="bt-log-time tnum">{formatUtcTime(event.time, locale)}</span>
                  <span className={`bt-log-kind bt-log-kind-${eventGroup(event.kind)}`}>
                    {t(`bt.event.${event.kind}` as TranslationKey)}
                  </span>
                  <span className="bt-log-side">
                    {event.side === 'long' ? 'L' : 'S'}
                  </span>
                  <span className="bt-log-msg">{event.message || '—'}</span>
                  <span className="bt-log-nums tnum">{eventNumbers(event).join(' · ')}</span>
                </button>
              )
            })}
          </div>
        </div>
      ) : (
        <p className="bt-note bt-log-empty">{t('bt.log.empty')}</p>
      )}

      {hasMore ? (
        <button
          type="button"
          className="btn block bt-log-more"
          disabled={loadingMore}
          onClick={onLoadMore}
        >
          {loadingMore ? t('bt.log.loading') : t('bt.log.loadMore')}
        </button>
      ) : null}
    </div>
  )
}
