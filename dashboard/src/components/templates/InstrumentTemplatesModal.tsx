import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  createInstrumentTemplate,
  deleteInstrumentTemplate,
  fetchInstrumentTemplates,
  updateInstrumentTemplate,
} from '@/api/templates'
import { apiErrorMessage } from '@/api/client'
import { fetchSymbols, type SymbolInfo } from '@/api/symbols'
import { CloseIcon, SearchIcon, TrashIcon } from '@/components/Icons'
import { SymbolPicker } from '@/components/SymbolPicker'
import { confirmDialog, hasOpenOverlay } from '@/components/ConfirmHost'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import {
  addInstrument,
  removeInstrument,
  templateNameError,
  TEMPLATE_INSTRUMENTS_MAX,
  type InstrumentTemplate,
  type TemplateInstrument,
  type TemplateNameError,
} from '@/components/templates/templateModel'
import '@/styles/settings-misc.css'

export interface InstrumentTemplatesModalProps {
  open: boolean
  onClose: () => void
  onChanged?: () => void
}

const NEW_TEMPLATE = '__new__'

export function InstrumentTemplatesModal({
  open,
  onClose,
  onChanged,
}: InstrumentTemplatesModalProps) {
  const { t } = useI18n()
  const tr = (key: string, vars?: Record<string, string | number>) =>
    t(key as TranslationKey, vars)
  const titleId = useId()

  const [templates, setTemplates] = useState<InstrumentTemplate[]>([])
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [selectedId, setSelectedId] = useState<string>(NEW_TEMPLATE)
  const [name, setName] = useState('')
  const [instruments, setInstruments] = useState<TemplateInstrument[]>([])
  const [nameError, setNameError] = useState<TemplateNameError | null>(null)
  const [saving, setSaving] = useState(false)
  const [pickerOpen, setPickerOpen] = useState(false)
  const [symbols, setSymbols] = useState<SymbolInfo[]>([])

  const nameRef = useRef<HTMLInputElement>(null)
  const restoreRef = useRef<HTMLElement | null>(null)
  const confirmingRef = useRef(false)

  const isNew = selectedId === NEW_TEMPLATE
  const selected = templates.find((item) => item.id === selectedId) ?? null
  const readOnly = Boolean(selected?.isSystem)

  const applyTemplate = useCallback((template: InstrumentTemplate | null) => {
    setSelectedId(template ? template.id : NEW_TEMPLATE)
    setName(template ? template.name : '')
    setInstruments(template ? template.instruments : [])
    setNameError(null)
    setPickerOpen(false)
  }, [])

  const reload = useCallback(async () => {
    setLoading(true)
    setLoadError(null)
    try {
      const list = await fetchInstrumentTemplates()
      setTemplates(list)
      return list
    } catch (error) {
      setLoadError(apiErrorMessage(error))
      return []
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    if (!open) {
      applyTemplate(null)
      setLoadError(null)
      return
    }
    let cancelled = false
    restoreRef.current = document.activeElement as HTMLElement | null
    setLoading(true)
    setLoadError(null)
    void fetchInstrumentTemplates()
      .then((list) => {
        if (cancelled) return
        setTemplates(list)
        applyTemplate(list[0] ?? null)
      })
      .catch((error) => {
        if (cancelled) return
        setLoadError(apiErrorMessage(error))
        applyTemplate(null)
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    fetchSymbols({ includeInactive: true })
      .then((list) => {
        if (!cancelled) setSymbols(list)
      })
      .catch(() => {
        if (!cancelled) setSymbols([])
      })
    return () => {
      cancelled = true
    }
  }, [open, applyTemplate])

  useEffect(() => {
    if (pickerOpen && instruments.length >= TEMPLATE_INSTRUMENTS_MAX) {
      setPickerOpen(false)
    }
  }, [pickerOpen, instruments.length])

  useEffect(() => {
    if (!open) return
    const timer = window.setTimeout(() => nameRef.current?.focus({ preventScroll: true }), 60)
    return () => {
      window.clearTimeout(timer)
      const restore = restoreRef.current
      if (restore && document.contains(restore)) restore.focus({ preventScroll: true })
    }
  }, [open])

  useEffect(() => {
    if (!open) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (hasOpenOverlay() || document.querySelector('.confirm-backdrop, [role="alertdialog"]')) {
        return
      }
      if (pickerOpen) {
        event.preventDefault()
        event.stopPropagation()
        setPickerOpen(false)
        return
      }
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      onClose()
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [open, onClose, pickerOpen])

  const takenNames = templates
    .filter((item) => item.id !== selectedId)
    .map((item) => item.name)

  const save = async () => {
    if (saving || readOnly) return
    const error = templateNameError(name, takenNames)
    setNameError(error)
    if (error) return
    setSaving(true)
    try {
      if (isNew) {
        const created = await createInstrumentTemplate(name.trim(), instruments)
        const list = await reload()
        applyTemplate(list.find((item) => item.id === created.id) ?? created)
        toast({ title: tr('tpl.savedToast'), type: 'success' })
      } else if (selected) {
        const updated = await updateInstrumentTemplate(selected.id, {
          name: name.trim(),
          instruments,
        })
        const list = await reload()
        applyTemplate(list.find((item) => item.id === updated.id) ?? updated)
        toast({ title: tr('tpl.savedToast'), type: 'success' })
      }
      onChanged?.()
    } catch (error) {
      toast({ title: apiErrorMessage(error), type: 'error' })
    } finally {
      setSaving(false)
    }
  }

  const remove = async () => {
    if (!selected || saving || readOnly) return
    if (confirmingRef.current) return
    confirmingRef.current = true
    setSaving(true)
    try {
      const ok = await confirmDialog({
        title: tr('tpl.delete.title'),
        message: tr('tpl.delete.msg', { name: selected.name }),
        ok: tr('tpl.delete.ok'),
        cancel: tr('tpl.delete.cancel'),
        danger: true,
        icon: 'trash',
      })
      if (!ok) return
      await deleteInstrumentTemplate(selected.id)
      const list = await reload()
      applyTemplate(list[0] ?? null)
      toast({ title: tr('tpl.deletedToast'), type: 'info' })
      onChanged?.()
    } catch (error) {
      toast({ title: apiErrorMessage(error), type: 'error' })
    } finally {
      confirmingRef.current = false
      setSaving(false)
    }
  }

  if (!open) return null

  const nameErrorText =
    nameError === 'empty'
      ? tr('tpl.err.empty')
      : nameError === 'long'
        ? tr('tpl.err.long', { max: 60 })
        : nameError === 'duplicate'
          ? tr('tpl.err.duplicate')
          : null

  return createPortal(
    <div
      className="backdrop in"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div className="sheet tpl-sheet">
        <div className="tpl" role="dialog" aria-modal="true" aria-labelledby={titleId}>
          <div className="tpl-head">
            <div>
              <h3 id={titleId}>{tr('tpl.title')}</h3>
              <p className="faint">{tr('tpl.subtitle')}</p>
            </div>
            <button
              type="button"
              className="btn sm icon"
              aria-label={tr('tpl.close')}
              title={tr('tpl.close')}
              onClick={onClose}
            >
              <CloseIcon size={14} />
            </button>
          </div>

          <div className="tpl-body">
            <aside className="tpl-side">
              <button
                type="button"
                className={`tpl-item${isNew ? ' is-cur' : ''}`}
                disabled={saving}
                onClick={() => applyTemplate(null)}
              >
                <b>{tr('tpl.new')}</b>
                <small>{tr('tpl.newHint')}</small>
              </button>
              {templates.map((template) => (
                <button
                  key={template.id}
                  type="button"
                  className={`tpl-item${template.id === selectedId ? ' is-cur' : ''}`}
                  disabled={saving}
                  onClick={() => applyTemplate(template)}
                >
                  <b>
                    {template.name}
                    {template.isSystem ? <span className="tpl-badge">{tr('tpl.system')}</span> : null}
                  </b>
                  <small>{tr('tpl.count', { count: template.instruments.length })}</small>
                </button>
              ))}
              {loading ? <p className="tpl-note">{tr('tpl.loading')}</p> : null}
              {!loading && !templates.length ? (
                <p className="tpl-note">{tr('tpl.empty')}</p>
              ) : null}
              {loadError ? <p className="tpl-note err">{loadError}</p> : null}
            </aside>

            <section className="tpl-main">
              <label className="bt-field">
                <span className="bt-field-label">{tr('tpl.name')}</span>
                <input
                  ref={nameRef}
                  className="input"
                  value={name}
                  maxLength={80}
                  spellCheck={false}
                  disabled={readOnly}
                  placeholder={tr('tpl.namePlaceholder')}
                  aria-label={tr('tpl.name')}
                  onChange={(event) => {
                    setName(event.target.value)
                    setNameError(null)
                  }}
                />
              </label>
              {nameErrorText ? (
                <p className="tpl-note err" role="alert">
                  {nameErrorText}
                </p>
              ) : null}

              <div className="tpl-field">
                <div className="bt-rail-label">
                  <span className="bt-field-label">
                    {tr('tpl.instruments')}
                    <span className="bt-faint">
                      {instruments.length
                        ? ` · ${tr('tpl.count', { count: instruments.length })}`
                        : ''}
                    </span>
                  </span>
                  {!readOnly ? (
                    <button
                      type="button"
                      className="bt-link"
                      disabled={!pickerOpen && instruments.length >= TEMPLATE_INSTRUMENTS_MAX}
                      onClick={() => setPickerOpen((open) => !open)}
                    >
                      {tr('tpl.addInstrument')}
                    </button>
                  ) : null}
                </div>

                {instruments.length ? (
                  <div className="tpl-chips">
                    {instruments.map((instrument) => (
                      <span className="tpl-chip" key={`${instrument.exchange}:${instrument.symbol}`}>
                        <b>{instrument.symbol}</b>
                        <small>{instrument.exchange}</small>
                        {!readOnly ? (
                          <button
                            type="button"
                            className="tpl-chip-x"
                            aria-label={tr('tpl.removeInstrument', { symbol: instrument.symbol })}
                            title={tr('tpl.removeInstrument', { symbol: instrument.symbol })}
                            onClick={() =>
                              setInstruments((list) => removeInstrument(list, instrument))
                            }
                          >
                            ×
                          </button>
                        ) : null}
                      </span>
                    ))}
                  </div>
                ) : (
                  <p className="tpl-note">{tr('tpl.instrumentsEmpty')}</p>
                )}

                {pickerOpen ? (
                  <div className="tpl-picker">
                    <SymbolPicker
                      className="bt-picker"
                      items={symbols}
                      current=""
                      withAvatar
                      onPick={(info) => {
                        setInstruments((list) =>
                          addInstrument(list, { symbol: info.symbol, exchange: info.exchange }),
                        )
                      }}
                    />
                  </div>
                ) : null}
              </div>

              <div className="tpl-foot">
                {readOnly ? (
                  <span className="tpl-hint">{tr('tpl.systemHint')}</span>
                ) : (
                  <>
                    <button
                      type="button"
                      className="btn primary"
                      disabled={saving || (!isNew && !selected)}
                      onClick={() => void save()}
                    >
                      {saving ? tr('tpl.saving') : isNew ? tr('tpl.create') : tr('tpl.save')}
                    </button>
                    {!isNew && selected ? (
                      <button
                        type="button"
                        className="btn danger-filled"
                        disabled={saving}
                        onClick={() => void remove()}
                      >
                        <TrashIcon size={13} />
                        {tr('tpl.delete')}
                      </button>
                    ) : null}
                  </>
                )}
                {!readOnly ? (
                  <span className="tpl-hint">
                    <SearchIcon size={12} />
                    {tr('tpl.hint')}
                  </span>
                ) : null}
              </div>
            </section>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
