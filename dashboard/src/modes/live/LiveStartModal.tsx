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
import './live.css'

// Таймфреймы, которые принимает StartLiveStrategy (timeframeSecs в
// backend/internal/backend/live/control.go). Значение хранится как передано.
const TIMEFRAMES = ['M1', 'M5', 'M15', 'M30', 'H1', 'H4', 'D1']
const DEFAULT_TIMEFRAME = 'M5'

function instrumentKey(item: LiveInstrumentInput): string {
  return `${item.symbol.trim().toUpperCase()}@${(item.exchange ?? '').toUpperCase()}`
}

function withoutInstrument(
  list: LiveInstrumentInput[],
  target: LiveInstrumentInput,
): LiveInstrumentInput[] {
  const key = instrumentKey(target)
  return list.filter((item) => instrumentKey(item) !== key)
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
  const restoreRef = useRef<HTMLElement | null>(null)
  const { accounts } = useAccounts()
  const [strategies, setStrategies] = useState<{ id: string; name: string }[]>([])
  const [strategyId, setStrategyId] = useState('')
  const [versions, setVersions] = useState<StrategyVersionSummary[]>([])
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

  useEffect(() => {
    restoreRef.current = document.activeElement as HTMLElement | null
    let alive = true
    fetchStrategies()
      .then((list) => {
        if (alive) setStrategies(list.map((item) => ({ id: item.id, name: item.name })))
      })
      .catch((err) => {
        if (alive) setError(apiErrorMessage(err))
      })
    fetchInstrumentTemplates()
      .then((list) => {
        if (alive) setTemplates(list)
      })
      .catch(() => {
        if (alive) setTemplates([])
      })
    return () => {
      alive = false
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [])

  useEffect(() => {
    if (!strategyId) {
      setVersions([])
      setVersionHash('')
      return
    }
    let alive = true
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
    return () => {
      alive = false
    }
  }, [strategyId])

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      onClose()
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [onClose])

  const selectedTemplate = useMemo(
    () => templates.find((item) => item.id === templateId) ?? null,
    [templates, templateId],
  )

  const addTemplate = () => {
    if (!selectedTemplate) return
    setInstruments((current) => {
      const seen = new Set(current.map(instrumentKey))
      const added = selectedTemplate.instruments
        .map((item) =>
          item.exchange ? { symbol: item.symbol, exchange: item.exchange } : { symbol: item.symbol },
        )
        .filter((item) => !seen.has(instrumentKey(item)))
      return [...current, ...added]
    })
  }

  const submit = async () => {
    if (saving || !versionHash || !instruments.length) return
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
      onStarted(card)
    } catch (err) {
      setError(apiErrorMessage(err))
      setSaving(false)
    }
  }

  const canSubmit = Boolean(versionHash) && instruments.length > 0

  return createPortal(
    <div
      className="backdrop in"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div className="sheet lv-inst-sheet">
        <div className="lv-inst" role="dialog" aria-modal="true" aria-labelledby={titleId}>
          <div className="lv-inst-head">
            <div>
              <h3 id={titleId}>{t('live.start.title')}</h3>
              <p className="lv-inst-sub">{t('live.start.subtitle')}</p>
            </div>
            <button
              type="button"
              className="btn sm icon"
              aria-label={t('live.start.cancel')}
              title={t('live.start.cancel')}
              onClick={onClose}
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
                disabled={!versions.length}
                onChange={(event) => setVersionHash(event.target.value)}
              >
                <option value="">{t('live.start.versionPick')}</option>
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
                  {accounts.map((account) => (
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
              <span className="lv-inst-pick-label">{t('live.start.instruments')}</span>
              <select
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
              <button type="button" className="btn" disabled={!selectedTemplate} onClick={addTemplate}>
                {t('live.inst.add')}
              </button>
            </div>

            {instruments.length ? (
              <div className="lv-inst-grid">
                {instruments.map((instrument) => (
                  <button
                    key={instrumentKey(instrument)}
                    type="button"
                    className="lv-inst-chip is-on"
                    title={t('live.start.removeInstrument')}
                    onClick={() =>
                      setInstruments((current) => withoutInstrument(current, instrument))
                    }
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
