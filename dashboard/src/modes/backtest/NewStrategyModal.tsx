import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  cancelStrategyGeneration,
  createStrategy,
  fetchStrategyGeneration,
  generateStrategy,
  type ParamSchemaItem,
  type StrategyGeneration,
} from '@/api/strategies'
import { apiErrorMessage } from '@/api/client'
import { CloseIcon, SparkIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { humanizeParamName } from './backtestFormat'
import './strategy-studio.css'

type Phase = 'form' | 'run' | 'done' | 'error'

interface NewStrategyModalProps {
  open: boolean
  onClose: () => void
  onCreated: (strategyId: string) => void
  onStarted?: () => void
}

const CANCEL_STATUSES = ['cancelled', 'canceled']
const ERROR_STATUSES = ['error', 'failed', 'refused']

function schemaRows(schema: ParamSchemaItem[]): Array<{ name: string; value: string }> {
  return schema.map((item) => ({
    name: item.label ?? humanizeParamName(item.name),
    value: item.defaultValue === null || item.defaultValue === undefined ? '—' : String(item.defaultValue),
  }))
}

export function NewStrategyModal({ open, onClose, onCreated, onStarted }: NewStrategyModalProps) {
  const { t } = useI18n()
  const [prompt, setPrompt] = useState('')
  const [name, setName] = useState('')
  const [share, setShare] = useState(false)
  const [phase, setPhase] = useState<Phase>('form')
  const [taskId, setTaskId] = useState<string | null>(null)
  const [generation, setGeneration] = useState<StrategyGeneration | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [saving, setSaving] = useState(false)
  const pollRef = useRef(0)
  const onStartedRef = useRef(onStarted)
  const dialogRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    onStartedRef.current = onStarted
  }, [onStarted])

  useEffect(() => {
    pollRef.current += 1
    setPhase('form')
    setTaskId(null)
    setGeneration(null)
    setFormError(null)
    setSubmitting(false)
    setSaving(false)
  }, [open])

  useEffect(() => {
    if (!open) return
    const previousFocus =
      document.activeElement instanceof HTMLElement ? document.activeElement : null
    dialogRef.current?.focus()
    return () => {
      previousFocus?.focus?.()
    }
  }, [open])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation()
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [open, onClose])

  useEffect(() => {
    if (!open || phase !== 'run' || !taskId) return
    const token = pollRef.current
    let timer = 0
    const tick = async () => {
      try {
        const next = await fetchStrategyGeneration(taskId)
        if (pollRef.current !== token) return
        if (!next) {
          setFormError(t('ns.errorGeneric' as TranslationKey))
          setPhase('error')
          return
        }
        setGeneration(next)
        if (next.status === 'done') {
          if (!next.draft) {
            setFormError(next.error?.detail ?? t('ns.errorGeneric' as TranslationKey))
            setPhase('error')
          } else {
            setPhase('done')
          }
          onStartedRef.current?.()
          return
        }
        if (ERROR_STATUSES.includes(next.status)) {
          setPhase('error')
          onStartedRef.current?.()
          return
        }
        if (CANCEL_STATUSES.includes(next.status)) {
          setPhase('form')
          onStartedRef.current?.()
          return
        }
        timer = window.setTimeout(() => void tick(), 1500)
      } catch (caught) {
        if (pollRef.current !== token) return
        setFormError(apiErrorMessage(caught))
        setPhase('error')
      }
    }
    void tick()
    return () => {
      window.clearTimeout(timer)
      pollRef.current += 1
    }
  }, [open, phase, taskId, t])

  if (!open) return null

  const trimmed = prompt.trim()
  const readyToSend = trimmed.length >= 10 && trimmed.length <= 8000

  const start = async () => {
    if (!readyToSend || phase !== 'form' || submitting) return
    setSubmitting(true)
    setFormError(null)
    pollRef.current += 1
    const token = pollRef.current
    try {
      const result = await generateStrategy({
        prompt: trimmed,
        strategyId: undefined,
        symbol: undefined,
        timeframe: undefined,
      })
      if (pollRef.current !== token) return
      if (!result) {
        setFormError(t('ns.errorGeneric' as TranslationKey))
        setPhase('error')
        return
      }
      setTaskId(result.taskId)
      setPhase('run')
      onStartedRef.current?.()
    } catch (caught) {
      if (pollRef.current !== token) return
      setFormError(apiErrorMessage(caught))
      setPhase('error')
    } finally {
      if (pollRef.current === token) setSubmitting(false)
    }
  }

  const cancel = async () => {
    if (taskId) {
      try {
        await cancelStrategyGeneration(taskId)
      } catch {
        /* the modal returns to the form regardless */
      }
    }
    pollRef.current += 1
    setTaskId(null)
    setGeneration(null)
    setPhase('form')
    onStartedRef.current?.()
  }

  const save = async () => {
    const draft = generation?.draft
    if (!draft) return
    if (draft.strategyId) {
      setPrompt('')
      setName('')
      setShare(false)
      onCreated(draft.strategyId)
      onClose()
      return
    }
    setSaving(true)
    setFormError(null)
    try {
      const created = await createStrategy({
        name: name.trim() || draft.name || t('ns.title' as TranslationKey),
        description: draft.description || trimmed,
        isPublic: share,
        initialVersion: {
          source: draft.source ?? '',
          timeframes: draft.timeframes,
          strategyParamsSchema: draft.strategySchema,
          indicators: draft.indicators.map((indicator) => ({
            alias: indicator.alias,
            indicator: indicator.indicator,
            params: indicator.params,
            ordinal: indicator.ordinal,
          })),
          warmupBars: draft.warmupBars,
        },
      })
      if (!created) {
        setFormError(t('ns.errorGeneric' as TranslationKey))
        return
      }
      setPrompt('')
      setName('')
      setShare(false)
      onCreated(created.id)
      onClose()
    } catch (caught) {
      setFormError(apiErrorMessage(caught))
    } finally {
      setSaving(false)
    }
  }

  const draft = generation?.draft ?? null

  return createPortal(
    <div className="bt-modal-backdrop ns-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div
        className="bt-modal ns-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="ns-title"
        ref={dialogRef}
        tabIndex={-1}
      >
        <header className="bt-modal-head ns-head">
          <span className="ns-ico" aria-hidden="true">
            <SparkIcon size={18} />
          </span>
          <div className="bt-modal-title">
            <b id="ns-title">{t('ns.title' as TranslationKey)}</b>
            <small>{t('ns.subtitle' as TranslationKey)}</small>
          </div>
          <button type="button" className="btn plain icon" onClick={onClose} aria-label={t('ns.close' as TranslationKey)} title={t('ns.close' as TranslationKey)}>
            <CloseIcon size={15} />
          </button>
        </header>

        {phase === 'form' ? (
          <>
            <div className="bt-modal-body ns-body">
              <div className="ns-field">
                <label htmlFor="ns-idea">{t('ns.label' as TranslationKey)}</label>
                <textarea
                  id="ns-idea"
                  className="textarea ns-textarea"
                  value={prompt}
                  spellCheck
                  placeholder={t('ns.placeholder' as TranslationKey)}
                  onChange={(event) => setPrompt(event.target.value)}
                />
              </div>

              <div className="ns-meta">
                <div className="ns-field">
                  <label htmlFor="ns-name">{t('ns.name' as TranslationKey)}</label>
                  <input
                    id="ns-name"
                    className="input"
                    value={name}
                    maxLength={60}
                    placeholder={t('ns.namePlaceholder' as TranslationKey)}
                    onChange={(event) => setName(event.target.value)}
                  />
                </div>
                <label className="ns-share">
                  <span className="switch sm">
                    <input type="checkbox" checked={share} onChange={(event) => setShare(event.target.checked)} />
                    <span />
                  </span>
                  <span>
                    <b>{t('ns.share' as TranslationKey)}</b>
                    <small>{t('ns.shareHint' as TranslationKey)}</small>
                  </span>
                </label>
              </div>
            </div>

            <footer className="ns-foot">
              <span className="ns-note">
                {!readyToSend ? t('ns.footShort' as TranslationKey) : t('ns.footReady' as TranslationKey)}
              </span>
              <span className="bt-grow" />
              <button type="button" className="btn" onClick={onClose}>
                {t('ns.cancel' as TranslationKey)}
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={!readyToSend || submitting}
                onClick={() => void start()}
              >
                {t('ns.submit' as TranslationKey)}
              </button>
            </footer>
          </>
        ) : null}

        {phase === 'run' ? (
          <div className="bt-modal-body ns-run">
            <div className="ns-run-head">
              <span className="bt-spinner" aria-hidden="true" />
              <b>{t('ns.running' as TranslationKey)}</b>
            </div>
            <p className="ns-run-note">
              {generation
                ? t('ns.attempt' as TranslationKey, {
                    attempt: generation.attempt,
                    max: generation.maxAttempts,
                  })
                : t('ns.starting' as TranslationKey)}
            </p>
            <div className="ns-foot">
              <span className="bt-grow" />
              <button type="button" className="btn" onClick={() => void cancel()}>
                {t('ns.cancel' as TranslationKey)}
              </button>
            </div>
          </div>
        ) : null}

        {phase === 'error' ? (
          <div className="bt-modal-body ns-run">
            <p className="ns-error" role="alert">
              {generation?.error?.detail ?? formError ?? t('ns.errorGeneric' as TranslationKey)}
            </p>
            <div className="ns-foot">
              <span className="bt-grow" />
              <button type="button" className="btn" onClick={() => setPhase('form')}>
                {t('ns.retry' as TranslationKey)}
              </button>
              <button type="button" className="btn primary" onClick={onClose}>
                {t('ns.close' as TranslationKey)}
              </button>
            </div>
          </div>
        ) : null}

        {phase === 'done' && draft ? (
          <>
            <div className="bt-modal-body ns-done">
              <b>{draft.name || t('ns.title' as TranslationKey)}</b>
              <small>{draft.description || t('ns.doneSub' as TranslationKey)}</small>
              <div className="sd-kv">
                <dt>{t('ns.draftTimeframes' as TranslationKey)}</dt>
                <dd>{draft.timeframes.length ? draft.timeframes.join(', ') : t('sd.none' as TranslationKey)}</dd>
              </div>
              <section className="sd-sec">
                <h4>{t('ns.draftParams' as TranslationKey)}</h4>
                {draft.strategySchema.length ? (
                  <dl className="sd-kv">
                    {schemaRows(draft.strategySchema).map((row) => (
                      <div className="sd-kv-row" key={row.name}>
                        <dt>{row.name}</dt>
                        <dd>{row.value}</dd>
                      </div>
                    ))}
                  </dl>
                ) : (
                  <p className="bt-note">{t('bt.noParams' as TranslationKey)}</p>
                )}
              </section>
              <section className="sd-sec">
                <h4>{t('ns.draftIndicators' as TranslationKey)}</h4>
                {draft.indicators.length ? (
                  <ul className="sd-versions">
                    {draft.indicators.map((indicator) => (
                      <li key={indicator.alias}>
                        <code>{indicator.alias}</code>
                        <small>{indicator.indicator}</small>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="bt-note">{t('bt.launch.indicatorsEmpty' as TranslationKey)}</p>
                )}
              </section>
              <section className="sd-sec">
                <h4>{t('ns.draftSource' as TranslationKey)}</h4>
                {draft.source ? <pre className="sd-source">{draft.source}</pre> : null}
              </section>
            </div>
            <footer className="ns-foot">
              {formError ? <span className="ns-note">{formError}</span> : null}
              <span className="bt-grow" />
              <button type="button" className="btn" onClick={onClose}>
                {t('ns.cancel' as TranslationKey)}
              </button>
              <button type="button" className="btn primary" disabled={saving} onClick={() => void save()}>
                {saving
                  ? t('ns.saving' as TranslationKey)
                  : t((draft.strategyId ? 'ns.done' : 'ns.save') as TranslationKey)}
              </button>
            </footer>
          </>
        ) : null}
      </div>
    </div>,
    document.body,
  )
}
