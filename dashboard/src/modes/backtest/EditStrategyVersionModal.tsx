import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  cancelStrategyGeneration,
  createStrategyVersion,
  fetchStrategyGeneration,
  fetchStrategyVersion,
  generateStrategy,
  type ParamSchemaItem,
  type Strategy,
  type StrategyGeneration,
  type StrategyVersion,
} from '@/api/strategies'
import { apiErrorMessage } from '@/api/client'
import { CloseIcon, SparkIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatVersionHash, humanizeParamName } from './backtestFormat'
import './strategy-studio.css'

type Mode = 'ai' | 'manual'
type Phase = 'form' | 'run' | 'done' | 'error'

interface EditStrategyVersionModalProps {
  strategy: Strategy | null
  baseVersion: StrategyVersion | null
  onClose: () => void
  onSaved: (strategyId: string, versionHash: string) => void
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

export function EditStrategyVersionModal({
  strategy,
  baseVersion,
  onClose,
  onSaved,
  onStarted,
}: EditStrategyVersionModalProps) {
  const { t } = useI18n()
  const [mode, setMode] = useState<Mode>('ai')
  const [phase, setPhase] = useState<Phase>('form')
  const [prompt, setPrompt] = useState('')
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [source, setSource] = useState('')
  const [warmupBars, setWarmupBars] = useState('0')
  const [activate, setActivate] = useState(true)
  const [loadingSource, setLoadingSource] = useState(false)
  const [taskId, setTaskId] = useState<string | null>(null)
  const [generation, setGeneration] = useState<StrategyGeneration | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [saving, setSaving] = useState(false)
  const pollRef = useRef(0)
  const onStartedRef = useRef(onStarted)
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const open = Boolean(strategy)

  useEffect(() => {
    onStartedRef.current = onStarted
  }, [onStarted])

  useEffect(() => {
    pollRef.current += 1
    setMode('ai')
    setPhase('form')
    setPrompt('')
    setTaskId(null)
    setGeneration(null)
    setFormError(null)
    setSubmitting(false)
    setSaving(false)
    setActivate(true)
    if (!strategy) return
    setName(strategy.name)
    setDescription(strategy.description)
    if (baseVersion?.source) {
      setSource(baseVersion.source)
      setWarmupBars(String(baseVersion.warmupBars ?? 0))
      setLoadingSource(false)
      return
    }
    const hash = baseVersion?.versionHash ?? strategy.active_version_hash
    if (!hash) {
      setSource('')
      setWarmupBars('0')
      setLoadingSource(false)
      return
    }
    let cancelled = false
    setLoadingSource(true)
    fetchStrategyVersion(hash)
      .then((detail) => {
        if (cancelled || !detail) return
        setSource(detail.source ?? '')
        setWarmupBars(String(detail.warmupBars ?? 0))
      })
      .catch(() => {
        if (!cancelled) setSource('')
      })
      .finally(() => {
        if (!cancelled) setLoadingSource(false)
      })
    return () => {
      cancelled = true
    }
  }, [strategy?.id, baseVersion?.versionHash])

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

  if (!strategy) return null

  const baseHash = baseVersion?.versionHash ?? strategy.active_version_hash
  const trimmedPrompt = prompt.trim()
  const readyAi = trimmedPrompt.length >= 10 && trimmedPrompt.length <= 8000
  const readyManual = source.trim().length > 0 && name.trim().length > 0 && !loadingSource

  const startAi = async () => {
    if (!readyAi || phase !== 'form' || submitting) return
    setSubmitting(true)
    setFormError(null)
    pollRef.current += 1
    const token = pollRef.current
    try {
      const result = await generateStrategy({
        prompt: trimmedPrompt,
        strategyId: strategy.id,
        baseVersionHash: baseHash ?? undefined,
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

  const cancelAi = async () => {
    if (taskId) {
      try {
        await cancelStrategyGeneration(taskId)
      } catch {
        /* modal returns to form regardless */
      }
    }
    pollRef.current += 1
    setTaskId(null)
    setGeneration(null)
    setPhase('form')
    onStartedRef.current?.()
  }

  const saveManual = async () => {
    if (!readyManual || saving) return
    setSaving(true)
    setFormError(null)
    const parsedWarmup = Math.max(0, Math.trunc(Number(warmupBars) || 0))
    try {
      const created = await createStrategyVersion({
        strategyId: strategy.id,
        source,
        warmupBars: parsedWarmup,
        activate,
        name: name.trim(),
        description,
      })
      if (!created) {
        setFormError(t('sv.saveError' as TranslationKey))
        return
      }
      onSaved(strategy.id, created.versionHash)
      onClose()
    } catch (caught) {
      setFormError(apiErrorMessage(caught))
    } finally {
      setSaving(false)
    }
  }

  const finishAi = () => {
    const draft = generation?.draft
    onSaved(strategy.id, draft?.versionHash ?? '')
    onClose()
  }

  const draft = generation?.draft ?? null

  return createPortal(
    <div
      className="bt-modal-backdrop ns-backdrop"
      onMouseDown={(event) => event.target === event.currentTarget && onClose()}
    >
      <div
        className="bt-modal ns-modal sv-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="sv-title"
        ref={dialogRef}
        tabIndex={-1}
      >
        <header className="bt-modal-head ns-head">
          <span className="ns-ico" aria-hidden="true">
            <SparkIcon size={18} />
          </span>
          <div className="bt-modal-title">
            <b id="sv-title">
              {t('sv.title' as TranslationKey, { name: strategy.name })}
            </b>
            <small>
              {baseHash
                ? t('sv.subtitle' as TranslationKey, { version: formatVersionHash(baseHash) })
                : t('sv.subtitleNoBase' as TranslationKey)}
            </small>
          </div>
          <button
            type="button"
            className="btn plain icon"
            onClick={onClose}
            aria-label={t('ns.close' as TranslationKey)}
            title={t('ns.close' as TranslationKey)}
          >
            <CloseIcon size={15} />
          </button>
        </header>

        {phase === 'form' ? (
          <>
            <div className="bt-modal-body ns-body">
              <div className="ns-mode-tabs" role="tablist" aria-label={t('sv.modeLabel' as TranslationKey)}>
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === 'ai'}
                  className={`ns-mode-tab${mode === 'ai' ? ' is-active' : ''}`}
                  onClick={() => {
                    setMode('ai')
                    setFormError(null)
                  }}
                >
                  {t('sv.tab.ai' as TranslationKey)}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === 'manual'}
                  className={`ns-mode-tab${mode === 'manual' ? ' is-active' : ''}`}
                  onClick={() => {
                    setMode('manual')
                    setFormError(null)
                  }}
                >
                  {t('sv.tab.manual' as TranslationKey)}
                </button>
              </div>

              {mode === 'ai' ? (
                <>
                  <div className="ns-field">
                    <label htmlFor="sv-prompt">{t('sv.aiLabel' as TranslationKey)}</label>
                    <textarea
                      id="sv-prompt"
                      className="textarea ns-textarea"
                      value={prompt}
                      spellCheck
                      placeholder={t('sv.aiPlaceholder' as TranslationKey)}
                      onChange={(event) => setPrompt(event.target.value)}
                    />
                  </div>
                  <p className="ns-note">{t('sv.aiHint' as TranslationKey)}</p>
                </>
              ) : (
                <>
                  <div className="ns-meta">
                    <div className="ns-field">
                      <label htmlFor="sv-name">{t('ns.name' as TranslationKey)}</label>
                      <input
                        id="sv-name"
                        className="input"
                        value={name}
                        maxLength={120}
                        onChange={(event) => setName(event.target.value)}
                      />
                    </div>
                    <div className="ns-field">
                      <label htmlFor="sv-warmup">{t('sv.warmup' as TranslationKey)}</label>
                      <input
                        id="sv-warmup"
                        type="number"
                        min={0}
                        step={1}
                        className="input"
                        value={warmupBars}
                        onChange={(event) => setWarmupBars(event.target.value)}
                      />
                    </div>
                  </div>

                  <div className="ns-field">
                    <label htmlFor="sv-desc">{t('sd.idea' as TranslationKey)}</label>
                    <input
                      id="sv-desc"
                      className="input"
                      value={description}
                      onChange={(event) => setDescription(event.target.value)}
                    />
                  </div>

                  <div className="ns-field">
                    <label htmlFor="sv-code">{t('ns.draftSource' as TranslationKey)}</label>
                    <textarea
                      id="sv-code"
                      className="textarea ns-code-editor"
                      value={source}
                      spellCheck={false}
                      disabled={loadingSource}
                      placeholder={loadingSource ? t('sd.loading' as TranslationKey) : 'local M = {}\n...'}
                      onChange={(event) => setSource(event.target.value)}
                    />
                  </div>

                  <label className="ns-share">
                    <span className="switch sm">
                      <input
                        type="checkbox"
                        checked={activate}
                        onChange={(event) => setActivate(event.target.checked)}
                      />
                      <span />
                    </span>
                    <span>
                      <b>{t('sv.activateNow' as TranslationKey)}</b>
                      <small>{t('sv.activateHint' as TranslationKey)}</small>
                    </span>
                  </label>
                </>
              )}

              {formError ? (
                <p className="ns-error" role="alert">
                  {formError}
                </p>
              ) : null}
            </div>

            <footer className="ns-foot">
              <span className="ns-note">
                {mode === 'ai'
                  ? !readyAi
                    ? t('ns.footShort' as TranslationKey)
                    : t('ns.footReady' as TranslationKey)
                  : t('sv.manualFoot' as TranslationKey)}
              </span>
              <span className="bt-grow" />
              <button type="button" className="btn" onClick={onClose}>
                {t('ns.cancel' as TranslationKey)}
              </button>
              {mode === 'ai' ? (
                <button
                  type="button"
                  className="btn primary"
                  disabled={!readyAi || submitting}
                  onClick={() => void startAi()}
                >
                  {t('sv.aiSubmit' as TranslationKey)}
                </button>
              ) : (
                <button
                  type="button"
                  className="btn primary"
                  disabled={!readyManual || saving}
                  onClick={() => void saveManual()}
                >
                  {saving ? t('ns.saving' as TranslationKey) : t('sv.manualSave' as TranslationKey)}
                </button>
              )}
            </footer>
          </>
        ) : null}

        {phase === 'run' ? (
          <div className="bt-modal-body ns-run">
            <div className="ns-run-head">
              <span className="bt-spinner" aria-hidden="true" />
              <b>{t('sv.running' as TranslationKey)}</b>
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
              <button type="button" className="btn" onClick={() => void cancelAi()}>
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
              <b>{strategy.name}</b>
              <small>
                {draft.versionHash
                  ? t('sv.doneVersion' as TranslationKey, {
                      version: formatVersionHash(draft.versionHash),
                    })
                  : t('sv.doneSub' as TranslationKey)}
              </small>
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
              <span className="bt-grow" />
              <button type="button" className="btn primary" onClick={finishAi}>
                {t('ns.done' as TranslationKey)}
              </button>
            </footer>
          </>
        ) : null}
      </div>
    </div>,
    document.body,
  )
}
