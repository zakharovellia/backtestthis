import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { apiErrorMessage } from '@/api/client'
import {
  EXECUTION_MODES,
  startLiveStrategy,
  type ExecutionMode,
  type LiveInstrumentInput,
  type LiveStrategy,
} from '@/api/live'
import { fetchStrategies, fetchStrategyVersions, type StrategyVersionSummary } from '@/api/strategies'
import { fetchInstrumentTemplates } from '@/api/templates'
import { CloseIcon } from '@/components/Icons'
import type { InstrumentTemplate } from '@/components/templates/templateModel'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { useAccounts } from '@/settings/AccountsContext'
import { trapDialogTab } from './dialogFocus'
import { MAX_LIVE_INSTRUMENTS } from './liveInstruments'
import './live.css'

// Таймфреймы, которые принимает StartLiveStrategy (timeframeSecs в
// backend/internal/backend/live/control.go). Значение хранится как передано.
const TIMEFRAMES = ['M1', 'M5', 'M15', 'M30', 'H1', 'H4', 'D1']
const DEFAULT_TIMEFRAME = 'M5'

function symbolKey(symbol: string): string {
  return symbol.trim().toUpperCase()
}

function withoutInstrument(
  list: LiveInstrumentInput[],
  target: LiveInstrumentInput,
): LiveInstrumentInput[] {
  const key = symbolKey(target.symbol)
  return list.filter((item) => symbolKey(item.symbol) !== key)
}

export interface LiveStartModalProps {
  onClose: () => void
  onStarted: (card: LiveStrategy) => void
}

/**
 * Форма StartLiveStrategy: версия стратегии и набор инструментов обязательны,
 * остальные поля backend подставляет сам (TIME/DEFAULT_* в control.go).
 */
export function LiveStartModal({ onClose, onStarted }: LiveStartModalProps) {
  const { t } = useI18n()
  const titleId = useId()
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const restoreRef = useRef<HTMLElement | null>(null)
  const mountedRef = useRef(true)
  const { accounts } = useAccounts()
  const [strategies, setStrategies] = useState<{ id: string; name: string }[]>([])
  const [strategyId, setStrategyId] = useState('')
  const [versions, setVersions] = useState<StrategyVersionSummary[]>([])
  const [loadingVersions, setLoadingVersions] = useState(false)
  const [versionHash, setVersionHash] = useState('')
  const [name, setName] = useState('')
  const [timeframe, setTimeframe] = useState(DEFAULT_TIMEFRAME)
  const [mode, setMode] = useState<ExecutionMode>('confirm')
  const [accountId, setAccountId] = useState('')
  const [instruments, setInstruments] = useState<LiveInstrumentInput[]>([])
  const [templates, setTemplates] = useState<InstrumentTemplate[]>([])
  const [templateId, setTemplateId] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)

  const activeAccounts = useMemo(
    () => accounts.filter((account) => account.isActive !== false),
    [accounts],
  )

  useEffect(() => {
    mountedRef.current = true
    restoreRef.current = document.activeElement as HTMLElement | null
    dialogRef.current?.focus({ preventScroll: true })
    let alive = true
    fetchStrategies()
      .then((list) => {
        if (!alive) return
        setStrategies(
          list
            .filter((item) => item.isactive !== false)
            .map((item) => ({ id: item.id, name: item.name })),
        )
      })
      .catch((err) => {
        if (alive) setError(apiErrorMessage(err))
      })
    fetchInstrumentTemplates()
      .then((list) => {
        if (alive) setTemplates(list)
      })
      .catch((err) => {
        if (alive) {
          setTemplates([])
          setError(apiErrorMessage(err))
        }
      })
    return () => {
      alive = false
      mountedRef.current = false
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [])

  useEffect(() => {
    setVersions([])
    setVersionHash('')
    setError(null)
    if (!strategyId) {
      setLoadingVersions(false)
      return
    }
    let alive = true
    setLoadingVersions(true)
    fetchStrategyVersions(strategyId)
      .then((list) => {
        if (!alive) return
        setVersions(list)
        const preferred = list.find((item) => item.isActive) ?? list[0]
        setVersionHash(preferred ? preferred.versionHash : '')
      })
      .catch((err) => {
        if (!alive) return
        setVersions([])
        setVersionHash('')
        setError(apiErrorMessage(err))
      })
      .finally(() => {
        if (alive) setLoadingVersions(false)
      })
    return () => {
      alive = false
    }
  }, [strategyId])

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        event.stopImmediatePropagation()
        if (!saving) onClose()
        return
      }
      trapDialogTab(event, dialogRef.current)
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [onClose, saving])

  const selectedTemplate = useMemo(
    () => templates.find((item) => item.id === templateId) ?? null,
    [templates, templateId],
  )

  const addTemplate = () => {
    if (!selectedTemplate) return
    const next = [...instruments]
    const indexBySymbol = new Map<string, number>()
    next.forEach((item, index) => indexBySymbol.set(symbolKey(item.symbol), index))
    let truncated = false

    for (const item of selectedTemplate.instruments) {
      const symbol = item.symbol.trim()
      const key = symbolKey(symbol)
      if (!key) continue
      const exchange = (item.exchange ?? '').trim()
      const existingIndex = indexBySymbol.get(key)
      if (existingIndex !== undefined) {
        if (!next[existingIndex].exchange && exchange) {
          next[existingIndex] = { symbol: next[existingIndex].symbol, exchange }
        }
        continue
      }
      if (next.length >= MAX_LIVE_INSTRUMENTS) {
        truncated = true
        continue
      }
      indexBySymbol.set(key, next.length)
      next.push(exchange ? { symbol, exchange } : { symbol })
    }

    setInstruments(next)
    setError(truncated ? t('live.start.needInstruments') : null)
  }

  const submit = async () => {
    if (
      saving ||
      loadingVersions ||
      !versionHash ||
      instruments.length < 1 ||
      instruments.length > MAX_LIVE_INSTRUMENTS
    ) {
      return
    }
    setSaving(true)
    setError(null)
    try {
      const card = await startLiveStrategy({
        versionHash,
        instruments,
        timeframe,
        executionMode: mode,
        name: name.trim() || undefined,
        accountId: accountId || undefined,
      })
      if (!mountedRef.current) return
      onStarted(card)
    } catch (err) {
      if (!mountedRef.current) return
      setError(apiErrorMessage(err))
      setSaving(false)
    }
  }

  const canSubmit =
    !loadingVersions &&
    Boolean(versionHash) &&
    instruments.length >= 1 &&
    instruments.length <= MAX_LIVE_INSTRUMENTS

  return createPortal(
    <div
      className="backdrop in"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget && !saving) onClose()
      }}
    >
      <div className="sheet lv-inst-sheet">
        <div
          ref={dialogRef}
          tabIndex={-1}
          className="lv-inst"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
        >
          <div className="lv-inst-head">
            <div>
              <h3 id={titleId}>{t('live.start.title')}</h3>
              <p className="lv-inst-sub">{t('live.start.subtitle')}</p>
            </div>
            <button
              type="button"
              className="btn sm icon"
              disabled={saving}
              aria-label={t('live.start.cancel')}
              title={t('live.start.cancel')}
              onClick={() => {
                if (!saving) onClose()
              }}
            >
              <CloseIcon size={14} />
            </button>
          </div>

          <div className="lv-inst-body">
            <label className="lv-start-field">
              <span className="lv-start-label">{t('live.start.strategy')}</span>
              <select
                className="input lv-inst-select"
                value={strategyId}
                onChange={(event) => setStrategyId(event.target.value)}
              >
                <option value="">{t('live.start.strategyPick')}</option>
                {strategies.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.name || item.id}
                  </option>
                ))}
              </select>
            </label>

            <label className="lv-start-field">
              <span className="lv-start-label">{t('live.start.version')}</span>
              <select
                className="input lv-inst-select"
                value={versionHash}
                disabled={loadingVersions || !versions.length}
                onChange={(event) => setVersionHash(event.target.value)}
              >
                <option value="">
                  {loadingVersions ? t('auth.loading') : t('live.start.versionPick')}
                </option>
                {versions.map((item) => (
                  <option key={item.versionHash} value={item.versionHash}>
                    {item.versionHash.slice(0, 12)} · {item.createdAt}
                  </option>
                ))}
              </select>
            </label>

            <label className="lv-start-field">
              <span className="lv-start-label">{t('live.start.name')}</span>
              <input
                className="input lv-inst-select"
                value={name}
                maxLength={80}
                placeholder={t('live.start.namePlaceholder')}
                onChange={(event) => setName(event.target.value)}
              />
            </label>

            <div className="lv-start-row">
              <label className="lv-start-field">
                <span className="lv-start-label">{t('live.start.timeframe')}</span>
                <select
                  className="input lv-inst-select"
                  value={timeframe}
                  onChange={(event) => setTimeframe(event.target.value)}
                >
                  {TIMEFRAMES.map((item) => (
                    <option key={item} value={item}>
                      {item}
                    </option>
                  ))}
                </select>
              </label>

              <label className="lv-start-field">
                <span className="lv-start-label">{t('live.start.account')}</span>
                <select
                  className="input lv-inst-select"
                  value={accountId}
                  onChange={(event) => setAccountId(event.target.value)}
                >
                  <option value="">{t('live.start.accountNone')}</option>
                  {activeAccounts.map((account) => (
                    <option key={account.id} value={account.id}>
                      {account.label || account.externalAccountId}
                      {account.currency ? ` · ${account.currency}` : ''}
                    </option>
                  ))}
                </select>
              </label>
            </div>

            <div className="lv-start-field">
              <span className="lv-start-label">{t('live.start.mode')}</span>
              <div className="lv-seg" role="group" aria-label={t('live.start.mode')}>
                {EXECUTION_MODES.map((item) => (
                  <button
                    key={item}
                    type="button"
                    className="lv-seg-btn"
                    aria-pressed={mode === item}
                    onClick={() => setMode(item)}
                  >
                    {t(`live.mode.${item}` as TranslationKey)}
                  </button>
                ))}
              </div>
            </div>

            <div className="lv-inst-pick">
              <label className="lv-inst-pick-label" htmlFor={`${titleId}-template`}>
                {t('live.start.instruments')}
              </label>
              <select
                id={`${titleId}-template`}
                className="input lv-inst-select"
                value={templateId}
                onChange={(event) => setTemplateId(event.target.value)}
              >
                <option value="">{t('live.inst.templatePick')}</option>
                {templates.map((template) => (
                  <option key={template.id} value={template.id}>
                    {template.name} · {template.instruments.length}
                  </option>
                ))}
              </select>
              <button
                type="button"
                className="btn"
                disabled={!selectedTemplate}
                onClick={addTemplate}
              >
                {t('live.inst.add')}
              </button>
            </div>

            {instruments.length ? (
              <div className="lv-inst-grid">
                {instruments.map((instrument) => (
                  <button
                    key={symbolKey(instrument.symbol)}
                    type="button"
                    className="lv-inst-chip is-on"
                    title={t('live.start.removeInstrument')}
                    aria-label={`${t('live.start.removeInstrument')}: ${instrument.symbol}`}
                    onClick={() => {
                      setInstruments((current) => withoutInstrument(current, instrument))
                      setError(null)
                    }}
                  >
                    <b>{instrument.symbol}</b>
                    {instrument.exchange ? <small>{instrument.exchange}</small> : null}
                  </button>
                ))}
              </div>
            ) : (
              <p className="lv-inst-note">{t('live.start.needInstruments')}</p>
            )}

            {error ? (
              <p className="lv-inst-note err" role="alert">
                {error}
              </p>
            ) : null}
          </div>

          <div className="lv-inst-foot">
            <span className="lv-inst-count">
              {canSubmit ? t('live.start.ready') : t('live.start.needVersion')}
            </span>
            <div className="lv-inst-actions">
              <button type="button" className="btn" disabled={saving} onClick={onClose}>
                {t('live.start.cancel')}
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={saving || !canSubmit}
                onClick={() => void submit()}
              >
                {saving ? t('live.start.submitting') : t('live.start.submit')}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
