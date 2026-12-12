import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { apiErrorMessage } from '@/api/client'
import {
  fetchLiveJournal,
  fetchLiveState,
  pauseLiveStrategy,
  restartLiveStrategy,
  resumeLiveStrategy,
  type LiveJournal,
  type LivePosition,
  type LiveState,
  type LiveStrategy,
  type PnlPoint,
} from '@/api/live'
import {
  formatPercent,
  formatPrice,
  formatSignedNumber,
  formatUtcTime,
} from '@/modes/backtest/backtestFormat'
import { useSettings } from '@/settings/SettingsContext'
import { LiveInstrumentsModal } from './LiveInstrumentsModal'
import './live.css'

const KIND_FILTERS: { value: string; key: TranslationKey }[] = [
  { value: '', key: 'live.journal.all' },
  { value: 'event', key: 'live.journal.events' },
  { value: 'order', key: 'live.journal.orders' },
  { value: 'closed', key: 'live.journal.closed' },
]

const INSTRUMENT_PREVIEW = 6

const STATUS_KEYS: Record<string, TranslationKey> = {
  running: 'live.status.running',
  paused: 'live.status.paused',
  error: 'live.status.error',
}

function statusLabel(status: string, t: (key: TranslationKey) => string): string {
  const key = STATUS_KEYS[status]
  return key ? t(key) : status
}

function heartbeatText(
  iso: string | null,
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string,
): string {
  if (!iso) return t('live.strategy.never')
  const diff = Date.now() - new Date(iso).getTime()
  if (!Number.isFinite(diff) || diff < 0) return t('live.strategy.ago.now')
  const minutes = Math.floor(diff / 60000)
  if (minutes < 1) return t('live.strategy.ago.now')
  if (minutes < 60) return t('live.strategy.ago.min', { value: minutes })
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return t('live.strategy.ago.hour', { value: hours })
  return t('live.strategy.ago.day', { value: Math.floor(hours / 24) })
}

function instrumentSummary(
  strategy: LiveStrategy,
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string,
): string {
  if (!strategy.instruments.length) return '—'
  const shown = strategy.instruments
    .slice(0, INSTRUMENT_PREVIEW)
    .map((item) => item.symbol)
    .join(', ')
  const hidden = strategy.instruments.length - INSTRUMENT_PREVIEW
  return hidden > 0 ? `${shown} · ${t('live.instruments.more', { count: hidden })}` : shown
}

function positionPnlPct(position: LivePosition): number | null {
  if (position.pnl === null) return null
  const base = position.entry_price * position.qty
  if (!base) return null
  return (position.pnl / base) * 100
}

function Sparkline({ points }: { points: PnlPoint[] }) {
  if (points.length < 2) {
    return <div className="lv-spark lv-spark--empty" aria-hidden="true" />
  }
  const values = points.map((point) => point.pnl_pct)
  const min = Math.min(...values)
  const max = Math.max(...values)
  const span = max - min || 1
  const coords = values
    .map((value, index) => {
      const x = (index / (values.length - 1)) * 100
      const y = 28 - ((value - min) / span) * 24
      return `${x.toFixed(2)},${y.toFixed(2)}`
    })
    .join(' ')
  const rising = values[values.length - 1] >= values[0]
  return (
    <svg
      className={`lv-spark ${rising ? 'is-up' : 'is-down'}`}
      viewBox="0 0 100 32"
      preserveAspectRatio="none"
      aria-hidden="true"
    >
      <polyline points={coords} fill="none" vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

export function LiveMode() {
  const { t, locale } = useI18n()
  const { settings } = useSettings()
  const [state, setState] = useState<LiveState | null>(null)
  const [journal, setJournal] = useState<LiveJournal | null>(null)
  const [kind, setKind] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [editing, setEditing] = useState<LiveStrategy | null>(null)
  const alive = useRef(true)

  const load = useCallback(async () => {
    try {
      const [nextState, nextJournal] = await Promise.all([
        fetchLiveState(),
        fetchLiveJournal(kind ? { kind, limit: 50 } : { limit: 50 }),
      ])
      if (!alive.current) return
      setState(nextState)
      setJournal(nextJournal)
      setError(null)
    } catch (err) {
      if (!alive.current) return
      setError(apiErrorMessage(err))
    }
  }, [kind])

  useEffect(() => {
    alive.current = true
    void load()
    const timer = window.setInterval(() => {
      void load()
    }, settings.liveRefresh * 1000)
    return () => {
      alive.current = false
      window.clearInterval(timer)
    }
  }, [load, settings.liveRefresh])

  const act = useCallback(
    async (strategyId: string, action: (id: string) => Promise<unknown>) => {
      setBusy(strategyId)
      setError(null)
      try {
        await action(strategyId)
        await load()
      } catch (err) {
        setError(apiErrorMessage(err))
      } finally {
        if (alive.current) setBusy(null)
      }
    },
    [load],
  )

  const strategies = state?.strategies ?? []
  const positions = state?.positions ?? []
  const entries = journal?.entries ?? []

  const openPnl = useMemo(
    () =>
      positions.reduce<number | null>((acc, position) => {
        if (position.pnl === null) return acc
        return (acc ?? 0) + position.pnl
      }, null),
    [positions],
  )

  const running = strategies.filter((strategy) => strategy.status === 'running').length

  const lastByStrategy = useMemo(() => {
    const map = new Map<string, string>()
    for (const entry of entries) {
      if (!entry.strategy_id || map.has(entry.strategy_id)) continue
      if (entry.kind === 'event' || entry.kind === 'closed') {
        map.set(entry.strategy_id, entry.message)
      }
    }
    return map
  }, [entries])

  const renderStrategy = (strategy: LiveStrategy) => {
    const isBusy = busy === strategy.id
    const isRunning = strategy.status === 'running'
    return (
      <div className="lv-strategy" key={strategy.id}>
        <div className="lv-strategy-row">
          <div className="lv-strategy-name">{strategy.name}</div>
          <span className={`lv-status lv-status--${strategy.status}`}>
            {statusLabel(strategy.status, t)}
          </span>
        </div>
        <div className="lv-strategy-meta">
          <span className="lv-strategy-instruments">
            {t('live.instruments')}: {instrumentSummary(strategy, t)}
          </span>
          <span>
            {t('live.strategy.heartbeat')}: {heartbeatText(strategy.heartbeat_at, t)}
          </span>
        </div>
        <Sparkline points={strategy.pnl_history} />
        <div className="lv-strategy-signal">
          <span className="lv-strategy-signal-label">{t('live.strategy.lastSignal')}</span>
          <span className="lv-strategy-signal-text">
            {lastByStrategy.get(strategy.id) ?? t('live.noSignal')}
          </span>
        </div>
        {strategy.error && <div className="lv-strategy-error">{strategy.error}</div>}
        {strategy.requires_manual && (
          <div className="lv-strategy-manual">{t('live.strategy.manual')}</div>
        )}
        <div className="lv-strategy-actions">
          {isRunning ? (
            <button
              type="button"
              className="lv-btn"
              disabled={isBusy}
              onClick={() => act(strategy.id, pauseLiveStrategy)}
            >
              {t('live.strategy.pause')}
            </button>
          ) : (
            <button
              type="button"
              className="lv-btn"
              disabled={isBusy}
              onClick={() => act(strategy.id, resumeLiveStrategy)}
            >
              {t('live.strategy.resume')}
            </button>
          )}
          <button
            type="button"
            className="lv-btn lv-btn--ghost"
            disabled={isBusy}
            onClick={() => act(strategy.id, restartLiveStrategy)}
          >
            {t('live.strategy.restart')}
          </button>
          <button
            type="button"
            className="lv-btn lv-btn--ghost"
            onClick={() => setEditing(strategy)}
          >
            {t('live.instruments.manage')}
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="lv-page">
      <header className="lv-head">
        <div>
          <h2 className="lv-title">{t('live.title')}</h2>
          <div className="lv-sub">
            {state
              ? t('live.updated', { time: formatUtcTime(state.updated_at, locale) })
              : t('auth.loading')}
          </div>
        </div>
        <div className="lv-head-note">{t('live.signalsNote')}</div>
      </header>

      {error && (
        <div className="lv-error" role="alert">
          {t('live.error')}: {error}
        </div>
      )}

      <section className="lv-kpis">
        <div className="lv-kpi">
          <span className="lv-kpi-label">{t('live.kpi.equity')}</span>
          <span className="lv-kpi-value">—</span>
        </div>
        <div className="lv-kpi">
          <span className="lv-kpi-label">{t('live.kpi.dayPnl')}</span>
          <span className="lv-kpi-value">—</span>
        </div>
        <div className={`lv-kpi ${openPnl !== null && openPnl < 0 ? 'is-down' : ''}`}>
          <span className="lv-kpi-label">{t('live.kpi.openPnl')}</span>
          <span className="lv-kpi-value">
            {openPnl === null ? '—' : formatSignedNumber(openPnl, locale, 2)}
          </span>
        </div>
        <div className="lv-kpi">
          <span className="lv-kpi-label">{t('live.kpi.positions')}</span>
          <span className="lv-kpi-value">{positions.length}</span>
        </div>
        <div className="lv-kpi">
          <span className="lv-kpi-label">{t('live.kpi.strategies')}</span>
          <span className="lv-kpi-value">
            {running}/{strategies.length}
          </span>
        </div>
      </section>

      {state && strategies.length === 0 ? (
        <div className="lv-empty">{t('live.empty')}</div>
      ) : (
        <section className="lv-grid">
          <div className="glass lv-card">
            <div className="lv-card-head">
              <span>{t('live.strategies')}</span>
            </div>
            <div className="lv-strategies">{strategies.map(renderStrategy)}</div>
          </div>
          <div className="glass lv-card lv-journal">
            <div className="lv-card-head">
              <span>{t('live.journal.title')}</span>
              <div className="lv-seg" role="group">
                {KIND_FILTERS.map((filter) => (
                  <button
                    key={filter.value}
                    type="button"
                    className="lv-seg-btn"
                    aria-pressed={kind === filter.value}
                    onClick={() => setKind(filter.value)}
                  >
                    {t(filter.key)}
                  </button>
                ))}
              </div>
            </div>
            <div className="lv-journal-list">
              {entries.length === 0 ? (
                <div className="lv-empty-small">{t('live.journal.empty')}</div>
              ) : (
                entries.map((entry) => (
                  <div className="lv-journal-row" key={entry.id}>
                    <span className="lv-journal-time">{formatUtcTime(entry.at, locale)}</span>
                    <span className={`lv-kind lv-kind--${entry.kind}`}>
                      {entry.kind === 'event'
                        ? t('live.journal.events')
                        : entry.kind === 'order'
                          ? t('live.journal.orders')
                          : t('live.journal.closed')}
                    </span>
                    <span className="lv-journal-msg">{entry.message}</span>
                  </div>
                ))
              )}
            </div>
          </div>
        </section>
      )}

      <section className="glass lv-card">
        <div className="lv-card-head">
          <span>{t('live.positions.title')}</span>
          <span className="lv-card-count">{positions.length}</span>
        </div>
        {positions.length === 0 ? (
          <div className="lv-empty-small">{t('live.positions.empty')}</div>
        ) : (
          <div className="lv-table-scroll">
            <table className="lv-table">
              <thead>
                <tr>
                  <th>{t('live.table.instrument')}</th>
                  <th>{t('live.table.strategy')}</th>
                  <th>{t('live.table.side')}</th>
                  <th className="tnum">{t('live.table.qty')}</th>
                  <th className="tnum">{t('live.table.entry')}</th>
                  <th className="tnum">{t('live.table.current')}</th>
                  <th className="tnum">{t('live.table.pnl')}</th>
                  <th className="tnum">{t('live.table.levels')}</th>
                  <th className="tnum">{t('live.table.time')}</th>
                </tr>
              </thead>
              <tbody>
                {positions.map((position) => {
                  const pct = positionPnlPct(position)
                  return (
                    <tr key={position.id}>
                      <td className="lv-symbol">{position.symbol}</td>
                      <td>{position.strategy_name}</td>
                      <td>
                        <span className={`lv-side lv-side--${position.side.toLowerCase()}`}>
                          {position.side}
                        </span>
                      </td>
                      <td className="tnum">{formatPrice(position.qty, locale)}</td>
                      <td className="tnum">{formatPrice(position.entry_price, locale)}</td>
                      <td className="tnum">
                        {position.current_price === null
                          ? '—'
                          : formatPrice(position.current_price, locale)}
                      </td>
                      <td className={`tnum ${pct !== null && pct < 0 ? 'is-down' : 'is-up'}`}>
                        {formatPercent(pct, locale)}
                      </td>
                      <td className="tnum">
                        {position.stop_loss === null ? '—' : formatPrice(position.stop_loss, locale)}
                        {' / '}
                        {position.take_profit === null
                          ? '—'
                          : formatPrice(position.take_profit, locale)}
                      </td>
                      <td className="tnum">{formatUtcTime(position.opened_at, locale)}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {editing && (
        <LiveInstrumentsModal
          strategyId={editing.id}
          strategyName={editing.name}
          symbols={editing.instruments.map((item) => item.symbol)}
          onClose={() => setEditing(null)}
          onApplied={() => {
            setEditing(null)
            void load()
          }}
        />
      )}
    </div>
  )
}