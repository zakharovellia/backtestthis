import { useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { apiErrorMessage } from '@/api/client'
import { setLiveStrategyInstruments } from '@/api/live'
import { fetchInstrumentTemplates } from '@/api/templates'
import { CloseIcon } from '@/components/Icons'
import type { InstrumentTemplate, TemplateInstrument } from '@/components/templates/templateModel'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { trapDialogTab } from './dialogFocus'
import {
  addTemplate,
  MAX_LIVE_INSTRUMENTS,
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

// Сетка выбора: инструменты выбранного шаблона, текущий набор и исходный набор
// стратегии (чтобы снятые чипы оставались видимыми и их можно было вернуть).
function gridInstruments(
  selection: LiveSelection,
  template: InstrumentTemplate | null,
  initial: TemplateInstrument[],
): TemplateInstrument[] {
  const seen = new Set<string>()
  const list: TemplateInstrument[] = []
  for (const instrument of [
    ...(template?.instruments ?? []),
    ...selection.values(),
    ...initial,
  ]) {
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
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const restoreRef = useRef<HTMLElement | null>(null)
  const mountedRef = useRef(true)
  const [templates, setTemplates] = useState<InstrumentTemplate[]>([])
  const [templateId, setTemplateId] = useState('')
  const [initialInstruments] = useState<TemplateInstrument[]>(() => [
    ...selectionFromSymbols(symbols).values(),
  ])
  const [selection, setSelection] = useState<LiveSelection>(() => selectionFromSymbols(symbols))
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    mountedRef.current = true
    restoreRef.current = document.activeElement as HTMLElement | null
    dialogRef.current?.focus({ preventScroll: true })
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
      mountedRef.current = false
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [])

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

  const selectedTemplate = templates.find((item) => item.id === templateId) ?? null
  const grid = gridInstruments(selection, selectedTemplate, initialInstruments)
  const count = selection.size
  const atLimit = count >= MAX_LIVE_INSTRUMENTS

  const handleAddTemplate = () => {
    if (!selectedTemplate) return
    const uniqueNewCount = new Set(
      selectedTemplate.instruments
        .map((item) => symbolKey(item.symbol))
        .filter((key) => Boolean(key) && !selection.has(key)),
    ).size
    const next = addTemplate(selection, selectedTemplate.instruments, MAX_LIVE_INSTRUMENTS)
    setSelection(next)
    if (selection.size + uniqueNewCount > MAX_LIVE_INSTRUMENTS) {
      setError(tr('live.start.needInstruments'))
    } else {
      setError(null)
    }
  }

  const apply = async () => {
    if (saving || !count || count > MAX_LIVE_INSTRUMENTS) return
    setSaving(true)
    setError(null)
    try {
      await setLiveStrategyInstruments(strategyId, selectionPayload(selection))
      if (!mountedRef.current) return
      onApplied()
    } catch (err) {
      if (!mountedRef.current) return
      setError(apiErrorMessage(err))
      setSaving(false)
    }
  }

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
              <h3 id={titleId}>{tr('live.inst.title')}</h3>
              <p className="lv-inst-sub">
                {strategyName} · {tr('live.inst.subtitle')}
              </p>
            </div>
            <button
              type="button"
              className="btn sm icon"
              disabled={saving}
              aria-label={tr('live.inst.cancel')}
              title={tr('live.inst.cancel')}
              onClick={() => {
                if (!saving) onClose()
              }}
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
                onClick={handleAddTemplate}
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
                      disabled={!on && atLimit}
                      onClick={() => {
                        setSelection((current) =>
                          toggleInstrument(current, instrument, MAX_LIVE_INSTRUMENTS),
                        )
                        if (on) setError(null)
                      }}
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
            <span className="lv-inst-count">
              {tr('live.inst.selected', { count })} / {MAX_LIVE_INSTRUMENTS}
            </span>
            <div className="lv-inst-actions">
              <button type="button" className="btn" disabled={saving} onClick={onClose}>
                {tr('live.inst.cancel')}
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={saving || !count || count > MAX_LIVE_INSTRUMENTS}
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
