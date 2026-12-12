import { useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { apiErrorMessage } from '@/api/client'
import { setLiveStrategyInstruments } from '@/api/live'
import { fetchInstrumentTemplates } from '@/api/templates'
import { CloseIcon } from '@/components/Icons'
import type { InstrumentTemplate, TemplateInstrument } from '@/components/templates/templateModel'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import {
  addTemplate,
  selectionFromSymbols,
  selectionPayload,
  toggleInstrument,
  type LiveSelection,
} from './liveInstruments'
import './live.css'

export interface LiveInstrumentsModalProps {
  strategyId: string
  strategyName: string
  symbols: string[]
  onClose: () => void
  onApplied: () => void
}

function symbolKey(symbol: string): string {
  return symbol.trim().toUpperCase()
}

// Сетка выбора: инструменты выбранного шаблона плюс текущий набор стратегии.
function gridInstruments(
  selection: LiveSelection,
  template: InstrumentTemplate | null,
): TemplateInstrument[] {
  const seen = new Set<string>()
  const list: TemplateInstrument[] = []
  for (const instrument of [...(template?.instruments ?? []), ...selection.values()]) {
    const key = symbolKey(instrument.symbol)
    if (!key || seen.has(key)) continue
    seen.add(key)
    list.push(instrument)
  }
  return list.sort((left, right) => left.symbol.localeCompare(right.symbol))
}

export function LiveInstrumentsModal({
  strategyId,
  strategyName,
  symbols,
  onClose,
  onApplied,
}: LiveInstrumentsModalProps) {
  const { t } = useI18n()
  const tr = (key: TranslationKey, vars?: Record<string, string | number>) => t(key, vars)
  const titleId = useId()
  const restoreRef = useRef<HTMLElement | null>(null)
  const [templates, setTemplates] = useState<InstrumentTemplate[]>([])
  const [templateId, setTemplateId] = useState('')
  const [selection, setSelection] = useState<LiveSelection>(() => selectionFromSymbols(symbols))
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    restoreRef.current = document.activeElement as HTMLElement | null
    let alive = true
    fetchInstrumentTemplates()
      .then((list) => {
        if (alive) setTemplates(list)
      })
      .catch((err) => {
        if (alive) setError(apiErrorMessage(err))
      })
    return () => {
      alive = false
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [])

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

  const selectedTemplate = templates.find((item) => item.id === templateId) ?? null
  const grid = gridInstruments(selection, selectedTemplate)
  const count = selection.size

  const apply = async () => {
    if (saving || !count) return
    setSaving(true)
    setError(null)
    try {
      await setLiveStrategyInstruments(strategyId, selectionPayload(selection))
      onApplied()
    } catch (err) {
      setError(apiErrorMessage(err))
      setSaving(false)
    }
  }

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
              <h3 id={titleId}>{tr('live.inst.title')}</h3>
              <p className="lv-inst-sub">
                {strategyName} · {tr('live.inst.subtitle')}
              </p>
            </div>
            <button
              type="button"
              className="btn sm icon"
              aria-label={tr('live.inst.cancel')}
              title={tr('live.inst.cancel')}
              onClick={onClose}
            >
              <CloseIcon size={14} />
            </button>
          </div>

          <div className="lv-inst-body">
            <div className="lv-inst-pick">
              <label className="lv-inst-pick-label" htmlFor={`${titleId}-template`}>
                {tr('live.inst.template')}
              </label>
              <select
                id={`${titleId}-template`}
                className="input lv-inst-select"
                value={templateId}
                onChange={(event) => setTemplateId(event.target.value)}
              >
                <option value="">{tr('live.inst.templatePick')}</option>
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
                onClick={() => {
                  if (selectedTemplate) {
                    setSelection((current) => addTemplate(current, selectedTemplate.instruments))
                  }
                }}
              >
                {tr('live.inst.add')}
              </button>
            </div>

            {grid.length ? (
              <div className="lv-inst-grid">
                {grid.map((instrument) => {
                  const on = selection.has(symbolKey(instrument.symbol))
                  return (
                    <button
                      key={instrument.symbol}
                      type="button"
                      className={`lv-inst-chip${on ? ' is-on' : ''}`}
                      aria-pressed={on}
                      onClick={() => setSelection((current) => toggleInstrument(current, instrument))}
                    >
                      <b>{instrument.symbol}</b>
                      {instrument.exchange ? <small>{instrument.exchange}</small> : null}
                    </button>
                  )
                })}
              </div>
            ) : (
              <p className="lv-inst-note">{tr('live.inst.empty')}</p>
            )}

            {error ? (
              <p className="lv-inst-note err" role="alert">
                {error}
              </p>
            ) : null}
          </div>

          <div className="lv-inst-foot">
            <span className="lv-inst-count">{tr('live.inst.selected', { count })}</span>
            <div className="lv-inst-actions">
              <button type="button" className="btn" disabled={saving} onClick={onClose}>
                {tr('live.inst.cancel')}
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={saving || !count}
                onClick={() => void apply()}
              >
                {saving ? tr('live.inst.saving') : tr('live.inst.apply')}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
