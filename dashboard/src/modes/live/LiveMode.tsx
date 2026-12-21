import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { apiErrorMessage } from '@/api/client'
import {
  confirmLiveSignal,
  EXECUTION_MODES,
  fetchLiveJournal,
  fetchLiveState,
  parseExecutionMode,
  pauseLiveStrategy,
  readExecutionMode,
  restartLiveStrategy,
  resumeLiveStrategy,
  stopLiveStrategy,
  updateLiveStrategyMode,
  type ExecutionMode,
  type LiveJournal,
  type LiveJournalEntry,
  type LivePosition,
  type LiveState,
  type LiveStrategy,
  type PnlPoint,
} from '@/api/live'
import { CloseIcon } from '@/components/Icons'
import {
  formatPercent,
  formatPrice,
  formatSignedNumber,
  formatUtcTime,
} from '@/modes/backtest/backtestFormat'
import { useSettings } from '@/settings/SettingsContext'
import { LiveInstrumentsModal } from './LiveInstrumentsModal'
import { LiveStartModal } from './LiveStartModal'
import { LiveTelegramModal } from './LiveTelegramModal'
import { formatMoney, formatSignedMoney, parseLiveAccount } from './liveControl'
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
  stopped: 'live.status.stopped',
  error: 'live.status.error',
}

const JOURNAL_KIND_KEYS: Record<string, TranslationKey> = {
  event: 'live.journal.events',
  order: 'live.journal.orders',
  closed: 'live.journal.closed',
}

function statusLabel(status: string, t: (key: TranslationKey) => string): string {
  const key = STATUS_KEYS[status]
  return key ? t(key) : status
}

function journalKindLabel(kind: string, t: (key: TranslationKey) => string): string {
  const key = JOURNAL_KIND_KEYS[kind]
  return key ? t(key) : kind
}

function heartbeatText(
  iso: string | null,
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string,
): string {
  if (!iso) return t('live.strategy.never')
  const parsed = new Date(iso).getTime()
  if (Number.isNaN(parsed)) return t('live.strategy.never')
  const diff = Date.now() - parsed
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
  if (position.pnl === null || !Number.isFinite(position.pnl)) return null
  const base = Math.abs(position.entry_price * position.qty)
  if (!base || !Number.isFinite(base)) return null
  const pct = (position.pnl / base) * 100
  return Number.isFinite(pct) ? pct : null
}

function extractLastSignals(entries: LiveJournalEntry[]): Map<string, string> {
  const map = new Map<string, string>()
  for (const entry of entries) {
    if (!entry.strategy_id || map.has(entry.strategy_id)) continue
    if (entry.kind === 'event' || entry.kind === 'closed') {
      map.set(entry.strategy_id, entry.message)
    }
  }
  return map
}

function Sparkline({ points }: { points: PnlPoint[] }) {
  const values = points
    .map((point) => point.pnl_pct)
    .filter((value) => Number.isFinite(value))
  if (values.length < 2) {
    return <div className="lv-spark lv-spark--empty" aria-hidden="true" />
  }
  const min = Math.min(...values)
  const max = Math.max(...values)
  const span = max - min || 1
  const coords = values
    .map((value, index) => {
      const x = (index / (values.length - 1)) * 100
      const y = 38 - ((value - min) / span) * 32
      return `${x.toFixed(2)},${y.toFixed(2)}`
    })
    .join(' ')
  const rising = values[values.length - 1] >= values[0]
  return (
    <div className="lv-spark-wrap" aria-hidden="true">
      <svg
        className={`lv-spark ${rising ? 'is-up' : 'is-down'}`}
        viewBox="0 0 100 44"
        preserveAspectRatio="none"
      >
        <line x1="0" y1="38" x2="100" y2="38" className="lv-spark-base" vectorEffect="non-scaling-stroke" />
        <polyline points={coords} fill="none" vectorEffect="non-scaling-stroke" />
      </svg>
    </div>
  )
}

export function LiveMode() {
  const { t, locale } = useI18n()
  const { settings } = useSettings()
  const [state, setState] = useState<LiveState | null>(null)
  const [journal, setJournal] = useState<LiveJournal | null>(null)
  const [lastSignals, setLastSignals] = useState<Map<string, string>>(() => new Map())
  const [kind, setKind] = useState('')
  const [pollError, setPollError] = useState<string | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)
  const [busyIds, setBusyIds] = useState<Record<string, boolean>>({})
  const [editing, setEditing] = useState<LiveStrategy | null>(null)
  const [starting, setStarting] = useState(false)
  const [telegramOpen, setTelegramOpen] = useState(false)
  const [signalId, setSignalId] = useState('')
  const [signalBusy, setSignalBusy] = useState<'confirm' | 'skip' | null>(null)
  // FetchLiveState answers strategyView, which carries no execution_mode: the
  // stored mode is only visible on the liveCard a control route answers with.
  // A mode this page was not told is unknown ('') rather than "confirm".
  const [modes, setModes] = useState<Record<string, ExecutionMode | ''>>({})
  const modesRef = useRef<Record<string, ExecutionMode | ''>>({})
  const busyRef = useRef<Set<string>>(new Set())
  const signalBusyRef = useRef(false)
  const requestSeqRef = useRef(0)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const load = useCallback(async () => {
    const seq = ++requestSeqRef.current
    try {
      const [nextState, nextJournal, unfilteredJournal] = await Promise.all([
        fetchLiveState(),
        fetchLiveJournal(kind ? { kind, limit: 50 } : { limit: 50 }),
        kind ? fetchLiveJournal({ limit: 50 }) : Promise.resolve(null),
      ])
      if (!mountedRef.current || seq !== requestSeqRef.current) return
      setState(nextState)
      setJournal(nextJournal)
      setLastSignals(extractLastSignals((unfilteredJournal ?? nextJournal).entries))
      setPollError(null)
    } catch (err) {
      if (!mountedRef.current || seq !== requestSeqRef.current) return
      setPollError(apiErrorMessage(err))
    }
  }, [kind])

  useEffect(() => {
    let cancelled = false
    let timerId: number | null = null
    const refreshSec =
      Number.isFinite(settings.liveRefresh) && settings.liveRefresh > 0 ? settings.liveRefresh : 5
    const intervalMs = Math.max(1000, refreshSec * 1000)

    const tick = async () => {
      await load()
      if (cancelled || !mountedRef.current) return
      timerId = window.setTimeout(() => {
        void tick()
      }, intervalMs)
    }

    void tick()

    return () => {
      cancelled = true
      if (timerId !== null) window.clearTimeout(timerId)
    }
  }, [load, settings.liveRefresh])

  const harvestMode = useCallback((card: unknown) => {
    if (typeof card !== 'object' || card === null) return
    const { id, execution_mode: raw } = card as { id?: unknown; execution_mode?: unknown }
    if (typeof id !== 'string' || !id) return
    // A card that omits execution_mode says nothing about the stored mode:
    // keeping the earlier answer is the only honest option.
    const mode = readExecutionMode(raw)
    if (!mode) return
    modesRef.current = { ...modesRef.current, [id]: mode }
    setModes((current) => ({ ...current, [id]: mode }))
  }, [])

  const act = useCallback(
    async (strategyId: string, action: (id: string) => Promise<unknown>) => {
      if (busyRef.current.has(strategyId)) return
      busyRef.current.add(strategyId)
      setBusyIds((current) => ({ ...current, [strategyId]: true }))
      setActionError(null)
      try {
        // Every control route answers the liveCard, which is the only place the
        // stored execution_mode is visible.
        const card = await action(strategyId)
        if (!mountedRef.current) return
        harvestMode(card)
        await load()
      } catch (err) {
        if (mountedRef.current) setActionError(apiErrorMessage(err))
      } finally {
        busyRef.current.delete(strategyId)
        if (mountedRef.current) {
          setBusyIds((current) => {
            if (!current[strategyId]) return current
            const copy = { ...current }
            delete copy[strategyId]
            return copy
          })
        }
      }
    },
    [load, harvestMode],
  )

  const changeMode = useCallback(
    async (strategyId: string, next: ExecutionMode) => {
      if (busyRef.current.has(strategyId)) return
      busyRef.current.add(strategyId)
      setBusyIds((current) => ({ ...current, [strategyId]: true }))
      setActionError(null)
      // The select flips immediately: the mutation is what the operator asked
      // for, and a failure rolls it back together with the error banner.
      const previous = modesRef.current[strategyId]
      modesRef.current = { ...modesRef.current, [strategyId]: next }
      setModes((current) => ({ ...current, [strategyId]: next }))
      try {
        // The control endpoints answer the liveCard, which carries the mode the
        // service actually stored (it normalizes an empty one to confirm).
        const card = await updateLiveStrategyMode(strategyId, next)
        if (!mountedRef.current) return
        harvestMode(card)
        await load()
      } catch (err) {
        const rolledRef = { ...modesRef.current }
        if (previous) rolledRef[strategyId] = previous
        else delete rolledRef[strategyId]
        modesRef.current = rolledRef
        if (mountedRef.current) {
          setModes((current) => {
            const rolled = { ...current }
            if (previous) rolled[strategyId] = previous
            else delete rolled[strategyId]
            return rolled
          })
          setActionError(apiErrorMessage(err))
        }
      } finally {
        busyRef.current.delete(strategyId)
        if (mountedRef.current) {
          setBusyIds((current) => {
            if (!current[strategyId]) return current
            const copy = { ...current }
            delete copy[strategyId]
            return copy
          })
        }
      }
    },
    [harvestMode, load],
  )

  const decideSignal = useCallback(
    async (action: 'confirm' | 'skip') => {
      if (signalBusyRef.current) return
      const id = signalId.trim()
      if (!id) return
      signalBusyRef.current = true
      setSignalBusy(action)
      setActionError(null)
      try {
        await confirmLiveSignal(id, action)
        if (!mountedRef.current) return
        setSignalId('')
        await load()
      } catch (err) {
        if (mountedRef.current) setActionError(apiErrorMessage(err))
      } finally {
        signalBusyRef.current = false
        if (mountedRef.current) setSignalBusy(null)
      }
    },
    [load, signalId],
  )

  const closeEditing = useCallback(() => setEditing(null), [])
  const editingId = editing?.id ?? null
  const handleInstrumentsApplied = useCallback(() => {
    if (!editingId) return
    setEditing((current) => (current?.id === editingId ? null : current))
    void load()
  }, [editingId, load])
  const closeStarting = useCallback(() => setStarting(false), [])
  const handleStarted = useCallback(
    (card: LiveStrategy) => {
      harvestMode(card)
      setStarting(false)
      void load()
    },
    [harvestMode, load],
  )
  const closeTelegram = useCallback(() => setTelegramOpen(false), [])

  const strategies = state?.strategies ?? []
  const positions = useMemo(
    () =>
      (state?.positions ?? []).filter(
        (position) => !position.status || position.status.toLowerCase() === 'open',
      ),
    [state?.positions],
  )
  const entries = journal?.entries ?? []
  const account = useMemo(() => parseLiveAccount(state?.account), [state?.account])
  const equity = account?.equity ?? null
  const dayPnl = account?.dayPnl ?? null

  const openPnl = useMemo(
    () =>
      positions.reduce<number | null>((acc, position) => {
        if (position.pnl === null || !Number.isFinite(position.pnl)) return acc
        return (acc ?? 0) + position.pnl
      }, null),
    [positions],
  )

  const running = strategies.filter((strategy) => strategy.status === 'running').length

  const renderStrategy = (strategy: LiveStrategy) => {
    const isBusy = Boolean(busyIds[strategy.id])
    const isRunning = strategy.status === 'running'
    // A mode this page was told wins; otherwise a state card that does carry a
    // valid execution_mode is better than a dash, and an unread one stays ''.
    const mode = modes[strategy.id] ?? readExecutionMode(strategy.execution_mode) ?? ''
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
            {lastSignals.get(strategy.id) ?? t('live.noSignal')}
          </span>
        </div>
        {strategy.error && <div className="lv-strategy-error">{strategy.error}</div>}
        {strategy.requires_manual && (
          <div className="lv-strategy-manual">{t('live.strategy.manual')}</div>
        )}
        <div className="lv-strategy-mode">
          <span className="lv-strategy-meta-label">{t('live.mode.label')}</span>
          <select
            className="input lv-mode-select"
            aria-label={t('live.mode.label')}
            value={mode}
            disabled={isBusy}
            onChange={(event) => {
              const next = event.target.value
              if (!next) return
              void changeMode(strategy.id, parseExecutionMode(next))
            }}
          >
            {/* FetchLiveState carries no execution_mode: until a control card
                reports the stored one, "—" marks it as not yet read. */}
            {mode === '' ? <option value="">—</option> : null}
            {EXECUTION_MODES.map((item) => (
              <option key={item} value={item}>
                {t(`live.mode.${item}` as TranslationKey)}
              </option>
            ))}
          </select>
        </div>
        <div className="lv-strategy-actions">
          {isRunning ? (
            <button
              type="button"
              className="lv-btn lv-btn--sm"
              disabled={isBusy}
              onClick={() => void act(strategy.id, pauseLiveStrategy)}
            >
              {t('live.strategy.pause')}
            </button>
          ) : (
            <button
              type="button"
              className="lv-btn lv-btn--sm"
              disabled={isBusy}
              onClick={() => void act(strategy.id, resumeLiveStrategy)}
            >
              {t('live.strategy.resume')}
            </button>
          )}
          <button
            type="button"
            className="lv-btn lv-btn--sm lv-btn--ghost"
            disabled={isBusy}
            onClick={() => void act(strategy.id, restartLiveStrategy)}
          >
            {t('live.strategy.restart')}
          </button>
          <button
            type="button"
            className="lv-btn lv-btn--sm lv-btn--ghost lv-btn--danger"
            disabled={isBusy || strategy.status === 'stopped'}
            onClick={() => void act(strategy.id, stopLiveStrategy)}
          >
            {t('live.strategy.stop')}
          </button>
          <button
            type="button"
            className="lv-btn lv-btn--sm lv-btn--ghost"
            disabled={isBusy}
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
              : pollError
                ? t('live.error')
                : t('auth.loading')}
          </div>
        </div>
        <div className="lv-head-right">
          <div className="lv-head-actions">
            <button type="button" className="lv-btn primary" onClick={() => setStarting(true)}>
              {t('live.start.open')}
            </button>
            <button
              type="button"
              className="lv-btn lv-btn--ghost"
              onClick={() => setTelegramOpen(true)}
            >
              {t('live.tg.link')}
            </button>
          </div>
          <div className="lv-head-note">{t('live.signalsNote')}</div>
        </div>
      </header>

      {actionError && (
        <div className="lv-error lv-error--action" role="alert">
          <span>{actionError}</span>
          <button
            type="button"
            className="lv-error-dismiss"
            aria-label={t('live.tg.close')}
            onClick={() => setActionError(null)}
          >
            <CloseIcon size={12} />
          </button>
        </div>
      )}

      {pollError && (
        <div className="lv-error" role="alert">
          <span>
            {t('live.error')}: {pollError}
          </span>
        </div>
      )}

      <section className="lv-kpis">
        <div className="lv-kpi">
          <span className="lv-kpi-label">{t('live.kpi.equity')}</span>
          <span className="lv-kpi-value">
            {formatMoney(equity, locale, account?.currency ?? '')}
          </span>
        </div>
        <div
          className={`lv-kpi ${
            dayPnl !== null && dayPnl < 0 ? 'is-down' : dayPnl !== null && dayPnl > 0 ? 'is-up' : ''
          }`}
        >
          <span className="lv-kpi-label">{t('live.kpi.dayPnl')}</span>
          <span className="lv-kpi-value">
            {formatSignedMoney(dayPnl, locale, account?.currency ?? '')}
          </span>
        </div>
        <div
          className={`lv-kpi ${
            openPnl !== null && openPnl < 0
              ? 'is-down'
              : openPnl !== null && openPnl > 0
                ? 'is-up'
                : ''
          }`}
        >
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

      <section className="lv-signal-card">
        <div className="lv-signal-meta">
          <span className="lv-signal-title">{t('live.signal.title')}</span>
          <span className="lv-card-hint">{t('live.signal.hint')}</span>
        </div>
        <div className="lv-signal-row">
          <input
            className="input lv-signal-input"
            value={signalId}
            disabled={signalBusy !== null}
            placeholder={t('live.signal.id')}
            aria-label={t('live.signal.id')}
            spellCheck={false}
            onChange={(event) => setSignalId(event.target.value)}
          />
          <button
            type="button"
            className="lv-btn lv-btn--sm primary"
            disabled={!signalId.trim() || signalBusy !== null}
            onClick={() => void decideSignal('confirm')}
          >
            {t('live.signal.confirm')}
          </button>
          <button
            type="button"
            className="lv-btn lv-btn--sm lv-btn--ghost"
            disabled={!signalId.trim() || signalBusy !== null}
            onClick={() => void decideSignal('skip')}
          >
            {t('live.signal.skip')}
          </button>
        </div>
      </section>

      {state === null ? (
        !pollError ? (
          <div className="lv-empty lv-empty--loading" role="status" aria-live="polite">
            <span className="lv-spinner" aria-hidden="true" />
            <span>{t('auth.loading')}</span>
          </div>
        ) : null
      ) : strategies.length === 0 ? (
        <div className="lv-empty">
          <p className="lv-empty-text">{t('live.empty')}</p>
          {!pollError && (
            <button type="button" className="lv-btn primary" onClick={() => setStarting(true)}>
              {t('live.start.open')}
            </button>
          )}
        </div>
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
                      {journalKindLabel(entry.kind, t)}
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
          <div className="lv-table-scroll lv-table-wrap">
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
                  const pnlClass =
                    pct === null ? '' : pct < 0 ? 'is-down' : pct > 0 ? 'is-up' : ''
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
                      <td className={`tnum ${pnlClass}`}>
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
          key={editing.id}
          strategyId={editing.id}
          strategyName={editing.name}
          symbols={editing.instruments.map((item) => item.symbol)}
          onClose={closeEditing}
          onApplied={handleInstrumentsApplied}
        />
      )}

      {starting && (
        <LiveStartModal
          onClose={closeStarting}
          onStarted={handleStarted}
        />
      )}

      {telegramOpen && <LiveTelegramModal onClose={closeTelegram} />}
    </div>
  )
}
