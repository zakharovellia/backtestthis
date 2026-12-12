import { useCallback, useEffect, useMemo, useState } from 'react'
import { apiErrorMessage } from '@/api/client'
import { fetchProviderSettings } from '@/api/providers'
import {
  createJob,
  deleteJob,
  fetchJobRuns,
  fetchJobTypes,
  fetchJobs,
  runJobNow,
  updateJob,
  type Job,
  type JobMisfirePolicy,
  type JobOverlapPolicy,
  type JobRun,
  type JobRunStatus,
  type JobType,
} from '@/api/scheduler'
import { useAuth } from '@/auth/AuthContext'
import { confirmDialog } from '@/components/ConfirmHost'
import { ClockIcon, TrashIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import {
  DAYS_ORDER,
  TIMEZONES,
  buildParams,
  canManageJob,
  commitDepthDays,
  draftFromJob,
  draftParams,
  instantInZone,
  intervalLabel,
  intervalOptions,
  lastRunText,
  newDraft,
  nextRunText,
  paramsSummary,
  runDetail,
  schedulePayload,
  scheduleText,
  splitList,
  typeOf,
  weekdayLabel,
  type DayMode,
  type JobDraft,
  type Translate,
} from '@/settings/schedule'
import { isAdminUser } from '@/types/auth'
import '@/styles/settings-misc.css'

interface ProviderOption {
  code: string
  name: string
}

const RUNS_LIMIT = 10

function statusBadge(status: JobRunStatus): string {
  if (status === 'success') return 'badge long'
  if (status === 'error' || status === 'timeout') return 'badge short'
  return 'badge gray'
}

function statusText(status: JobRunStatus, t: Translate): string {
  return t(`set.sch.st.${status}` as TranslationKey)
}

function Seg<T extends string>({
  value,
  options,
  onChange,
  ariaLabel,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
  ariaLabel: string
}) {
  return (
    <div className="seg" role="group" aria-label={ariaLabel}>
      {options.map((option) => (
        <button
          type="button"
          key={option.value}
          className={option.value === value ? 'on' : undefined}
          aria-pressed={option.value === value}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  )
}

export function ScheduleSection() {
  const { t, locale } = useI18n()
  const tr = t as Translate
  const { user } = useAuth()
  const canManage = isAdminUser(user)

  const [jobs, setJobs] = useState<Job[] | null>(null)
  const [systemJobs, setSystemJobs] = useState<Job[]>([])
  const [types, setTypes] = useState<JobType[]>([])
  const [providers, setProviders] = useState<ProviderOption[]>([])
  const [loadError, setLoadError] = useState<string | null>(null)
  const [form, setForm] = useState<JobDraft | null>(null)
  const [busy, setBusy] = useState(false)
  const [runsOpen, setRunsOpen] = useState<Record<string, boolean>>({})
  const [runs, setRuns] = useState<Record<string, JobRun[]>>({})

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      const [response, jobTypes, providerSettings] = await Promise.all([
        fetchJobs(),
        fetchJobTypes(),
        fetchProviderSettings(),
      ])
      setJobs([...response.jobs])
      setSystemJobs([...response.systemJobs])
      setTypes(jobTypes)
      setProviders(
        providerSettings.providers
          .filter((spec) => spec.quoteLoad)
          .map((spec) => ({ code: spec.code, name: spec.name })),
      )
    } catch (error) {
      setJobs(null)
      setSystemJobs([])
      setLoadError(apiErrorMessage(error))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const providerName = useCallback(
    (code: string) => providers.find((item) => item.code === code)?.name ?? code,
    [providers],
  )

  const typeTitle = useCallback(
    (code: string) => typeOf(types, code)?.title ?? code,
    [types],
  )

  const patchForm = (patch: Partial<JobDraft>) =>
    setForm((previous) => (previous ? { ...previous, ...patch } : previous))

  const patchParam = (key: string, value: string | string[]) =>
    setForm((previous) =>
      previous ? { ...previous, params: { ...previous.params, [key]: value } } : previous,
    )

  const pickType = (code: string) =>
    setForm((previous) => {
      if (!previous || previous.editing) return previous
      const next = typeOf(types, code)
      return {
        ...previous,
        jobType: code,
        params: draftParams(next, {}),
        intervalSeconds: Math.max(3600, next?.minIntervalSeconds ?? 0),
      }
    })

  const toggleProvider = (code: string) =>
    setForm((previous) => {
      if (!previous) return previous
      const selected = Array.isArray(previous.params.providers)
        ? previous.params.providers
        : []
      const next = selected.includes(code)
        ? selected.filter((item) => item !== code)
        : [...selected, code]
      return { ...previous, params: { ...previous.params, providers: next } }
    })

  const toggleDay = (day: number) =>
    setForm((previous) => {
      if (!previous) return previous
      const selected = previous.customDays.includes(day)
        ? previous.customDays.filter((item) => item !== day)
        : [...previous.customDays, day]
      return { ...previous, customDays: selected }
    })

  const startEdit = (job: Job) => {
    // Системные задания правятся только в реестре кода: форма для них не открывается,
    // иначе сохранение молча переписало бы расписание упрощённой моделью (t_d309986e).
    if (!canManageJob(job)) return
    setForm(draftFromJob(job, types))
  }

  const replaceJob = (saved: Job) => {
    const merge = (list: Job[]) =>
      list.map((item) =>
        item.id === saved.id
          ? { ...saved, lastRun: saved.lastRun ?? item.lastRun }
          : item,
      )
    setJobs((previous) => (previous ? merge(previous) : previous))
    setSystemJobs((previous) => merge(previous))
  }

  const loadRuns = useCallback(async (jobId: string) => {
    try {
      const history = await fetchJobRuns(jobId, RUNS_LIMIT)
      setRuns((previous) => ({ ...previous, [jobId]: history }))
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.loadFail'), sub: apiErrorMessage(error) })
    }
  }, [tr])

  const toggleRuns = (jobId: string) => {
    setRunsOpen((previous) => {
      const next = { ...previous, [jobId]: !previous[jobId] }
      if (next[jobId]) void loadRuns(jobId)
      return next
    })
  }

  const refreshJob = async (jobId: string) => {
    await load()
    if (runsOpen[jobId]) await loadRuns(jobId)
  }

  const handleToggle = async (job: Job) => {
    if (busy || !canManage) return
    setBusy(true)
    try {
      const saved = await updateJob({
        id: job.id,
        updated_at: job.updatedAt ?? new Date().toISOString(),
        allow_system: job.isSystem || undefined,
        enabled: !job.enabled,
      })
      replaceJob(saved)
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.updateFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(false)
    }
  }

  const handleRunNow = async (job: Job) => {
    if (busy || !canManage) return
    setBusy(true)
    try {
      await runJobNow(job.id)
      toast({ type: 'info', title: tr('set.sch.queue'), sub: job.name })
      await refreshJob(job.id)
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.updateFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(false)
    }
  }

  const handleDelete = async (job: Job) => {
    if (busy || !canManage) return
    const confirmed = await confirmDialog({
      title: tr('set.sch.confirm.title'),
      message: job.isSystem
        ? tr('set.sch.confirm.systemMsg', { name: job.name })
        : tr('set.sch.confirm.msg', { name: job.name }),
      ok: tr('set.sch.confirm.ok'),
      cancel: tr('set.sch.confirm.cancel'),
      danger: true,
      icon: 'trash',
    })
    if (!confirmed) return
    setBusy(true)
    try {
      await deleteJob(job.id)
      setJobs((previous) => (previous ? previous.filter((item) => item.id !== job.id) : previous))
      setSystemJobs((previous) => previous.filter((item) => item.id !== job.id))
      setRunsOpen((previous) => {
        const next = { ...previous }
        delete next[job.id]
        return next
      })
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.deleteFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(false)
    }
  }

  const submitForm = async () => {
    if (!form || busy || !canManage) return
    const type = typeOf(types, form.jobType)
    const schedule = schedulePayload(form)
    if (form.kind === 'once' && !schedule.run_at) {
      toast({ type: 'error', title: tr('set.sch.f.at'), sub: tr('set.sch.f.atHint') })
      return
    }
    const body = {
      name: form.name.trim() || type?.title || form.jobType,
      description: form.description.trim(),
      job_type: form.jobType,
      params: buildParams(type, form.params),
      enabled: form.enabled,
      overlap_policy: form.overlap,
      misfire_policy: form.misfire,
      ...schedule,
    }
    setBusy(true)
    try {
      if (form.editing) {
        const job = form.editing
        const saved = await updateJob({
          id: job.id,
          updated_at: job.updatedAt ?? new Date().toISOString(),
          allow_system: job.isSystem || undefined,
          ...body,
        })
        replaceJob(saved)
        toast({ type: 'success', title: tr('set.sch.updated'), sub: saved.name })
      } else {
        const saved = await createJob(body)
        setJobs((previous) => (previous ? [...previous, saved] : previous))
        toast({ type: 'success', title: tr('set.sch.created'), sub: saved.name })
      }
      setForm(null)
    } catch (error) {
      const title = form.editing ? tr('set.sch.updateFail') : tr('set.sch.createFail')
      toast({ type: 'error', title, sub: apiErrorMessage(error) })
    } finally {
      setBusy(false)
    }
  }

  const selectedType = form ? typeOf(types, form.jobType) : undefined

  const dayOptions = useMemo(
    () =>
      DAYS_ORDER.map((day) => ({
        value: day,
        label: weekdayLabel(day, locale),
      })),
    [locale],
  )

  if (loadError) {
    return (
      <div className="schedule-section">
        <p className="set-desc">{tr('set.sch.hint')}</p>
        <p className="g-note">{loadError}</p>
        <div className="ex-actions">
          <button type="button" className="btn" onClick={() => void load()}>
            {tr('error.retry')}
          </button>
        </div>
      </div>
    )
  }

  if (!jobs) {
    return (
      <div className="schedule-section">
        <p className="set-desc">{tr('set.sch.hint')}</p>
        <p className="g-note" aria-live="polite">
          <span className="spinner" /> {tr('set.ex.loading')}
        </p>
      </div>
    )
  }

  const paramLabel = (key: string) =>
    key === 'symbols'
      ? tr('set.sch.f.symbols')
      : key === 'strategy_ids'
        ? tr('set.sch.f.strategies')
        : key

  const renderParamField = (field: JobType['paramsSchemaFields'][number]) => {
    if (!form) return null
    const value = form.params[field.key]
    if (field.key === 'depth_mode') {
      const mode = form.params.depth_mode === 'max' ? 'max' : 'days'
      const commitDays = (raw: string) => {
        if (!form) return
        const currentDays = Number(form.params.depth_days)
        const committed = commitDepthDays(
          raw,
          Number.isFinite(currentDays) && currentDays > 0 ? Math.trunc(currentDays) : 3,
        )
        if (committed === null) {
          if (raw.trim() === '') patchParam('depth_days', '3')
          return
        }
        patchParam('depth_days', String(committed))
      }
      return (
        <div className="field" key={field.key}>
          <span className="field-label">{tr('set.sch.depth')}</span>
          <div className="job-depth">
            <Seg
              value={mode}
              ariaLabel={tr('set.sch.depth')}
              options={[
                { value: 'days', label: tr('set.sch.depth.days') },
                { value: 'max', label: tr('set.sch.depth.max') },
              ]}
              onChange={(next) => patchParam('depth_mode', next)}
            />
            {mode === 'days' ? (
              <div className="input-wrap">
                <input
                  className="input"
                  type="number"
                  min={1}
                  max={36500}
                  value={String(form.params.depth_days ?? '')}
                  aria-label={tr('set.sch.depth')}
                  onChange={(event) => patchParam('depth_days', event.target.value)}
                  onBlur={(event) => commitDays(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter') event.currentTarget.blur()
                  }}
                />
                <span className="suffix">{tr('set.sch.depth.daysUnit')}</span>
              </div>
            ) : null}
          </div>
          <small className="g-note">
            {mode === 'max' ? tr('set.sch.depth.maxHint') : tr('set.sch.depth.hint')}
          </small>
        </div>
      )
    }
    if (field.key === 'depth_days') return null
    if (field.kind === 'string_array' && field.key === 'providers') {
      const selected = Array.isArray(value) ? value : []
      return (
        <div className="field" key={field.key}>
          <span className="field-label">{tr('set.sch.f.providers')}</span>
          <div className="chips">
            {providers.map((provider) => {
              const active = selected.includes(provider.code)
              return (
                <button
                  type="button"
                  key={provider.code}
                  className={`chip${active ? ' on' : ''}`}
                  aria-pressed={active}
                  onClick={() => toggleProvider(provider.code)}
                >
                  {provider.name}
                </button>
              )
            })}
          </div>
          <small className="g-note">{tr('set.sch.f.paramProvidersHint')}</small>
        </div>
      )
    }
    if (field.kind === 'string_array') {
      const text = Array.isArray(value) ? value.join(', ') : String(value ?? '')
      return (
        <div className="field" key={field.key}>
          <label htmlFor={`jf-p-${field.key}`}>{paramLabel(field.key)}</label>
          <input
            id={`jf-p-${field.key}`}
            className="input"
            type="text"
            value={text}
            placeholder={tr('set.sch.f.paramList')}
            onChange={(event) => patchParam(field.key, splitList(event.target.value))}
          />
        </div>
      )
    }
    if (field.kind === 'bool') {
      const checked = value === 'true'
      return (
        <label className="check-chip" key={field.key}>
          <input
            type="checkbox"
            checked={checked}
            onChange={(event) => patchParam(field.key, event.target.checked ? 'true' : 'false')}
          />
          <span className="box" />
          {field.key}
        </label>
      )
    }
    return (
      <div className="field" key={field.key}>
        <label htmlFor={`jf-p-${field.key}`}>{field.key}</label>
        <input
          id={`jf-p-${field.key}`}
          className="input"
          type={field.kind === 'int' ? 'number' : 'text'}
          value={String(value ?? '')}
          onChange={(event) => patchParam(field.key, event.target.value)}
        />
      </div>
    )
  }

  return (
    <div className="schedule-section">
      <p className="set-desc">{tr('set.sch.hint')}</p>
      {canManage ? null : <p className="g-note">{tr('set.sch.adminOnly')}</p>}

      <div className="g-title">
        <span>{tr('set.sch.title')}</span>
        {canManage ? (
          <button
            type="button"
            className="btn sm tinted"
            disabled={busy || types.length === 0}
            onClick={() => setForm(newDraft(types))}
          >
            {tr('set.sch.add')}
          </button>
        ) : null}
      </div>

      {form ? (
        <div className="group job-form-group">
          <form
            className="job-form"
            onSubmit={(event) => {
              event.preventDefault()
              void submitForm()
            }}
          >
            <div className="job-form-title">
              {form.editing ? tr('set.sch.form.edit') : tr('set.sch.form.new')}
            </div>

            <div className="fields-2">
              <div className="field">
                <label htmlFor="jf-type">{tr('set.sch.f.type')}</label>
                <select
                  id="jf-type"
                  className="select"
                  value={form.jobType}
                  disabled={Boolean(form.editing) || types.length === 0}
                  onChange={(event) => pickType(event.target.value)}
                >
                  {types.map((entry) => (
                    <option key={entry.type} value={entry.type}>
                      {entry.title}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor="jf-name">{tr('set.sch.f.name')}</label>
                <input
                  id="jf-name"
                  className="input"
                  type="text"
                  autoFocus
                  value={form.name}
                  placeholder={selectedType?.title ?? tr('set.sch.f.namePh')}
                  onChange={(event) => patchForm({ name: event.target.value })}
                />
              </div>
            </div>

            {selectedType ? <p className="g-note">{selectedType.description}</p> : null}

            <div className="field">
              <label htmlFor="jf-desc">{tr('set.sch.f.desc')}</label>
              <input
                id="jf-desc"
                className="input"
                type="text"
                value={form.description}
                onChange={(event) => patchForm({ description: event.target.value })}
              />
            </div>

            {selectedType && selectedType.paramsSchemaFields.length > 0 ? (
              <div className="field">
                <span className="field-label">{tr('set.sch.f.params')}</span>
                <div className="job-params">
                  {selectedType.paramsSchemaFields.map(renderParamField)}
                </div>
              </div>
            ) : null}

            <div className="field">
              <span className="field-label">{tr('set.sch.f.schedule')}</span>
              <Seg
                value={form.kind}
                ariaLabel={tr('set.sch.f.schedule')}
                options={[
                  { value: 'cron', label: tr('set.sch.f.cron') },
                  { value: 'interval', label: tr('set.sch.f.interval') },
                  { value: 'once', label: tr('set.sch.f.once') },
                ]}
                onChange={(kind) => patchForm({ kind })}
              />
            </div>

            {form.kind === 'cron' ? (
              <>
                <div className="fields-3">
                  <div className="field">
                    <label htmlFor="jf-time">{tr('set.sch.f.time')}</label>
                    <input
                      id="jf-time"
                      className="input"
                      type="time"
                      value={form.time}
                      onChange={(event) => patchForm({ time: event.target.value })}
                    />
                  </div>
                  <div className="field">
                    <label htmlFor="jf-days">{tr('set.sch.f.mode')}</label>
                    <select
                      id="jf-days"
                      className="select"
                      value={form.dayMode}
                      onChange={(event) =>
                        patchForm({ dayMode: event.target.value as DayMode })
                      }
                    >
                      <option value="daily">{tr('set.sch.f.mode.daily')}</option>
                      <option value="weekdays">{tr('set.sch.f.mode.weekdays')}</option>
                      <option value="custom">{tr('set.sch.f.mode.custom')}</option>
                    </select>
                  </div>
                  <div className="field">
                    <label htmlFor="jf-tz">{tr('set.sch.f.timezone')}</label>
                    <select
                      id="jf-tz"
                      className="select"
                      value={form.timezone}
                      onChange={(event) => patchForm({ timezone: event.target.value })}
                    >
                      {TIMEZONES.map((zone) => (
                        <option key={zone} value={zone}>
                          {zone}
                        </option>
                      ))}
                    </select>
                  </div>
                </div>
                {form.dayMode === 'custom' ? (
                  <div className="chips">
                    {dayOptions.map((day) => {
                      const active = form.customDays.includes(day.value)
                      return (
                        <button
                          type="button"
                          key={day.value}
                          className={`chip${active ? ' on' : ''}`}
                          aria-pressed={active}
                          onClick={() => toggleDay(day.value)}
                        >
                          {day.label}
                        </button>
                      )
                    })}
                  </div>
                ) : null}
              </>
            ) : form.kind === 'interval' ? (
              <div className="field">
                <label htmlFor="jf-every">{tr('set.sch.f.every')}</label>
                <select
                  id="jf-every"
                  className="select"
                  value={form.intervalSeconds}
                  onChange={(event) =>
                    patchForm({ intervalSeconds: Number(event.target.value) })
                  }
                >
                  {intervalOptions(
                    selectedType?.minIntervalSeconds ?? 0,
                    form.intervalSeconds,
                  ).map((seconds) => (
                    <option key={seconds} value={seconds}>
                      {intervalLabel(seconds, tr)}
                    </option>
                  ))}
                </select>
              </div>
            ) : (
              <div className="fields-2">
                <div className="field">
                  <label htmlFor="jf-at">{tr('set.sch.f.at')}</label>
                  <input
                    id="jf-at"
                    className="input"
                    type="datetime-local"
                    value={form.runAtLocal}
                    onChange={(event) => patchForm({ runAtLocal: event.target.value })}
                  />
                  <small className="g-note">{tr('set.sch.f.atHint')}</small>
                </div>
                <div className="field">
                  <label htmlFor="jf-at-tz">{tr('set.sch.f.timezone')}</label>
                  <select
                    id="jf-at-tz"
                    className="select"
                    value={form.timezone}
                    onChange={(event) => patchForm({ timezone: event.target.value })}
                  >
                    {TIMEZONES.map((zone) => (
                      <option key={zone} value={zone}>
                        {zone}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            )}

            <details className="job-advanced">
              <summary>{tr('set.sch.adv')}</summary>
              <div className="fields-3">
                <div className="field">
                  <span className="field-label">{tr('set.sch.f.overlap')}</span>
                  <select
                    className="select"
                    value={form.overlap}
                    onChange={(event) =>
                      patchForm({ overlap: event.target.value as JobOverlapPolicy })
                    }
                  >
                    <option value="forbid">{tr('set.sch.overlap.forbid')}</option>
                    <option value="allow">{tr('set.sch.overlap.allow')}</option>
                  </select>
                </div>
                <div className="field">
                  <span className="field-label">{tr('set.sch.f.misfire')}</span>
                  <select
                    className="select"
                    value={form.misfire}
                    onChange={(event) =>
                      patchForm({ misfire: event.target.value as JobMisfirePolicy })
                    }
                  >
                    <option value="skip">{tr('set.sch.misfire.skip')}</option>
                    <option value="run_once">{tr('set.sch.misfire.runOnce')}</option>
                  </select>
                </div>
                <div className="field">
                  <span className="field-label">{tr('set.sch.f.enabled')}</span>
                  <Seg
                    value={form.enabled ? 'on' : 'off'}
                    ariaLabel={tr('set.sch.f.enabled')}
                    options={[
                      { value: 'on', label: tr('set.sch.ok') },
                      { value: 'off', label: tr('set.sch.paused') },
                    ]}
                    onChange={(value) => patchForm({ enabled: value === 'on' })}
                  />
                </div>
              </div>
            </details>

            <div className="actions">
              <button type="button" className="btn" onClick={() => setForm(null)}>
                {tr('set.sch.f.cancel')}
              </button>
              <button type="submit" className="btn primary" disabled={busy}>
                {form.editing ? tr('set.sch.f.save') : tr('set.sch.f.create')}
              </button>
            </div>
          </form>
        </div>
      ) : null}

      <div className="group jobs-group">
        {jobs.length === 0 && systemJobs.length === 0 ? (
          <div className="row">
            <div className="t faint">{tr('set.sch.empty')}</div>
          </div>
        ) : null}
        {[...jobs, ...systemJobs].map((job) => {
          const history = runs[job.id] ?? []
          const type = typeOf(types, job.jobType)
          const description = job.description || type?.description || ''
          return (
            <div className={`job${job.enabled ? '' : ' off'}`} key={job.id}>
              <div className="job-top">
                <div className="job-ico">
                  <ClockIcon size={16} />
                </div>
                <div className="t">
                  <b>
                    {job.name}
                    {job.isSystem ? (
                      <span className="badge gray">{tr('set.sch.system')}</span>
                    ) : null}
                  </b>
                  <small title={description}>
                    {typeTitle(job.jobType)}
                    {description ? ` · ${description}` : ''}
                  </small>
                </div>
                {canManage ? (
                  <>
                    <button
                      type="button"
                      className="btn sm"
                      title={tr('set.sch.run')}
                      disabled={busy}
                      onClick={() => void handleRunNow(job)}
                    >
                      {tr('set.sch.run')}
                    </button>
                    {canManageJob(job) ? (
                      <button
                        type="button"
                        className="btn sm plain"
                        title={tr('set.sch.edit')}
                        disabled={busy}
                        onClick={() => startEdit(job)}
                      >
                        {tr('set.sch.edit')}
                      </button>
                    ) : null}
                  </>
                ) : null}
                <button
                  type="button"
                  className={`btn sm plain${runsOpen[job.id] ? ' tinted' : ''}`}
                  aria-pressed={Boolean(runsOpen[job.id])}
                  onClick={() => toggleRuns(job.id)}
                >
                  {tr('set.sch.runs')}
                </button>
                {canManage && canManageJob(job) ? (
                  <button
                    type="button"
                    className="btn sm plain icon"
                    title={tr('set.sch.del')}
                    aria-label={tr('set.sch.del')}
                    disabled={busy}
                    onClick={() => void handleDelete(job)}
                  >
                    <TrashIcon size={14} />
                  </button>
                ) : null}
                {canManage ? (
                  <label className="switch sm">
                    <input
                      type="checkbox"
                      checked={job.enabled}
                      aria-label={job.name}
                      disabled={busy}
                      onChange={() => void handleToggle(job)}
                    />
                    <span />
                  </label>
                ) : null}
              </div>

              <div className="job-meta">
                <span>
                  {scheduleText(job, tr, locale)} · {paramsSummary(job, type, providerName, tr)}
                </span>
                <span data-next>
                  <ClockIcon size={13} />
                  {nextRunText(job, tr, locale)}
                </span>
                <span title={job.lastRun ? runDetail(job.lastRun) : undefined}>
                  {tr('set.sch.last', {
                    when: lastRunText(job.lastRun, tr, locale, job.timezone),
                  })}
                </span>
              </div>

              {runsOpen[job.id] ? (
                <div className="job-runs">
                  {history.length === 0 ? (
                    <div className="faint">{tr('set.sch.runs.empty')}</div>
                  ) : (
                    <div className="tbl-wrap">
                      <table className="tbl">
                        <thead>
                          <tr>
                            <th>{tr('set.sch.col.time')}</th>
                            <th>{tr('set.sch.col.trigger')}</th>
                            <th>{tr('set.sch.col.status')}</th>
                            <th>{tr('set.sch.col.detail')}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {history.map((run) => (
                            <tr key={run.id}>
                              <td className="faint">
                                {instantInZone(run.createdAt ?? run.startedAt, locale, job.timezone)}
                              </td>
                              <td className="faint">
                                {tr(
                                  run.trigger === 'manual'
                                    ? 'set.sch.trigger.manual'
                                    : 'set.sch.trigger.schedule',
                                )}
                              </td>
                              <td>
                                <span className={statusBadge(run.status)}>
                                  {statusText(run.status, tr)}
                                </span>
                              </td>
                              <td title={runDetail(run)}>{runDetail(run)}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              ) : null}
            </div>
          )
        })}
      </div>
    </div>
  )
}