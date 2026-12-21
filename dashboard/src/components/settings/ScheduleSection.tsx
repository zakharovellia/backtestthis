import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { apiErrorMessage } from '@/api/client'
import { fetchProviderSettings } from '@/api/providers'
import {
  createJob,
  deleteJob,
  fetchJobTypes,
  fetchJobs,
  runJobNow,
  setJobEnabled,
  updateJob,
  type Job,
  type JobMisfirePolicy,
  type JobOverlapPolicy,
  type JobType,
} from '@/api/scheduler'
import { useAuth } from '@/auth/AuthContext'
import { confirmDialog } from '@/components/ConfirmHost'
import { ClockIcon, ShieldIcon, TrashIcon } from '@/components/Icons'
import { JobMonitor } from '@/components/settings/JobMonitor'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import { isQuoteJob, quoteProviderOf, runStatusBadge, runStatusKey } from '@/settings/jobRuns'
import {
  DAYS_ORDER,
  TIMEZONES,
  buildParams,
  canManageJob,
  clampDepthDays,
  draftFromJob,
  draftParams,
  intervalLabel,
  intervalOptions,
  lastRunText,
  newDraft,
  nextRunText,
  paramsSummary,
  runDetail,
  schedulePayload,
  scheduleText,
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

/**
 * Background quote-load jobs are the ones an admin watches for data
 * freshness: they run in the maintenance container for minutes at a time and
 * report live progress. Everything else stays in the ordinary job list.
 */
function quoteJobsOf(jobs: readonly Job[]): Job[] {
  return jobs.filter(isQuoteJob)
}

function otherJobsOf(jobs: readonly Job[]): Job[] {
  return jobs.filter((job) => !isQuoteJob(job))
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

function ForbiddenNotice() {
  const { t } = useI18n()
  return (
    <div className="schedule-section">
      <div className="job-forbidden" role="alert">
        <span className="job-ico">
          <ShieldIcon size={16} />
        </span>
        <div>
          <b>{t('set.sch.forbiddenTitle')}</b>
          <small>{t('set.sch.forbidden')}</small>
        </div>
      </div>
    </div>
  )
}

export function ScheduleSection() {
  const { t, locale } = useI18n()
  const tr = t as Translate
  const { user } = useAuth()
  // Background jobs mutate server state and the API answers 403 to a
  // non-admin, so the section never even loads for one: the navigation entry
  // is hidden too, and reaching this view any other way shows the notice.
  const admin = isAdminUser(user)

  const [jobs, setJobs] = useState<Job[] | null>(null)
  const [systemJobs, setSystemJobs] = useState<Job[]>([])
  const [types, setTypes] = useState<JobType[]>([])
  const [providers, setProviders] = useState<ProviderOption[]>([])
  const [loadError, setLoadError] = useState<string | null>(null)
  const [form, setForm] = useState<JobDraft | null>(null)
  const [busy, setBusy] = useState(false)
  const confirmingRef = useRef(false)
  const [monitorOpen, setMonitorOpen] = useState<Record<string, boolean>>({})
  const [monitorVersion, setMonitorVersion] = useState<Record<string, number>>({})

  const load = useCallback(async () => {
    if (!admin) return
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
  }, [admin])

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

  const toggleMonitor = (jobId: string) => {
    setMonitorOpen((previous) => ({ ...previous, [jobId]: !previous[jobId] }))
    setMonitorVersion((previous) => ({ ...previous, [jobId]: (previous[jobId] ?? 0) + 1 }))
  }

  const bumpMonitor = (jobId: string) =>
    setMonitorVersion((previous) => ({ ...previous, [jobId]: (previous[jobId] ?? 0) + 1 }))

  /**
   * Pause/resume goes through SetJobEnabled rather than an UpdateJob patch:
   * the server recomputes next_run_at from now on resume, so a long pause does
   * not fire every missed slot at once, and it wakes the executor.
   */
  const handleToggle = async (job: Job) => {
    if (busy) return
    setBusy(true)
    try {
      const saved = await setJobEnabled(job.id, !job.enabled)
      replaceJob(saved)
      bumpMonitor(job.id)
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.updateFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(false)
    }
  }

  const handleRunNow = async (job: Job) => {
    if (busy) return
    setBusy(true)
    try {
      const started = await runJobNow(job.id)
      toast({
        type: 'info',
        title: tr('set.sch.queue'),
        sub: `${job.name} · ${tr(runStatusKey(started.status))}`,
      })
      await load()
      setMonitorOpen((previous) => ({ ...previous, [job.id]: true }))
      bumpMonitor(job.id)
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.updateFail'), sub: apiErrorMessage(error) })
    } finally {
      setBusy(false)
    }
  }

  const handleDelete = async (job: Job) => {
    if (busy || confirmingRef.current) return
    confirmingRef.current = true
    setBusy(true)
    try {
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
      await deleteJob(job.id)
      setJobs((previous) => (previous ? previous.filter((item) => item.id !== job.id) : previous))
      setSystemJobs((previous) => previous.filter((item) => item.id !== job.id))
      setMonitorOpen((previous) => {
        const next = { ...previous }
        delete next[job.id]
        return next
      })
    } catch (error) {
      toast({ type: 'error', title: tr('set.sch.deleteFail'), sub: apiErrorMessage(error) })
    } finally {
      confirmingRef.current = false
      setBusy(false)
    }
  }

  const submitForm = async () => {
    if (!form || busy) return
    if (form.kind === 'cron' && form.dayMode === 'custom' && form.customDays.length === 0) {
      toast({ type: 'error', title: tr('set.ex.fill'), sub: tr('set.sch.f.mode') })
      return
    }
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
        bumpMonitor(job.id)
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

  if (!admin) return <ForbiddenNotice />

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
        patchParam('depth_days', String(clampDepthDays(raw)))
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
                    if (event.key === 'Enter') {
                      event.preventDefault()
                      event.currentTarget.blur()
                    }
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
            onChange={(event) => patchParam(field.key, event.target.value)}
          />
          {field.key === 'symbols' ? (
            <small className="g-note">{tr('set.sch.f.symbolsHint')}</small>
          ) : null}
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

  const renderJob = (job: Job) => {
    const type = typeOf(types, job.jobType)
    const description = job.description || type?.description || ''
    const quote = isQuoteJob(job)
    const lastRun = job.lastRun
    return (
      <div className={`job${job.enabled ? '' : ' off'}${quote ? ' is-quote' : ''}`} key={job.id}>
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
              {quote ? (
                <span className="badge blue">
                  {tr('set.sch.quoteBadge', {
                    provider: providerName(quoteProviderOf(job.jobType) ?? ''),
                  })}
                </span>
              ) : null}
              {job.enabled ? null : (
                <span className="badge gray">{tr('set.sch.paused')}</span>
              )}
            </b>
            <small title={description}>
              {typeTitle(job.jobType)}
              {description ? ` · ${description}` : ''}
            </small>
          </div>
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
          <button
            type="button"
            className={`btn sm plain${monitorOpen[job.id] ? ' tinted' : ''}`}
            aria-pressed={Boolean(monitorOpen[job.id])}
            title={tr('set.sch.runs')}
            onClick={() => toggleMonitor(job.id)}
          >
            {tr('set.sch.runs')}
          </button>
          {canManageJob(job) ? (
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
          <label className="switch sm">
            <input
              type="checkbox"
              checked={job.enabled}
              aria-label={`${tr('set.sch.f.enabled')}: ${job.name}`}
              disabled={busy}
              onChange={() => void handleToggle(job)}
            />
            <span />
          </label>
        </div>

        <div className="job-meta">
          <span>
            {scheduleText(job, tr, locale)} · {paramsSummary(job, type, providerName, tr)}
          </span>
          <span data-next>
            <ClockIcon size={13} />
            {nextRunText(job, tr, locale)}
          </span>
          <span title={lastRun ? runDetail(lastRun) : undefined}>
            {tr('set.sch.last', {
              when: lastRunText(lastRun, tr, locale, job.timezone),
            })}
            {lastRun ? (
              <>
                {' '}
                <em className={runStatusBadge(lastRun.status)}>
                  {tr(runStatusKey(lastRun.status))}
                </em>
              </>
            ) : null}
          </span>
        </div>

        {monitorOpen[job.id] ? (
          <JobMonitor
            job={job}
            canManage={admin}
            version={monitorVersion[job.id] ?? 0}
            onChanged={() => void load()}
          />
        ) : null}
      </div>
    )
  }

  const allJobs = [...jobs, ...systemJobs]
  const quoteJobs = quoteJobsOf(allJobs)
  const otherJobs = otherJobsOf(allJobs)

  return (
    <div className="schedule-section">
      <p className="set-desc">{tr('set.sch.hint')}</p>

      <div className="g-title">
        <span>{tr('set.sch.title')}</span>
        <button
          type="button"
          className="btn sm tinted"
          disabled={busy || types.length === 0}
          onClick={() => setForm(newDraft(types))}
        >
          {tr('set.sch.add')}
        </button>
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

      {allJobs.length === 0 ? (
        <div className="group">
          <div className="row">
            <div className="t faint">{tr('set.sch.empty')}</div>
          </div>
        </div>
      ) : null}

      {quoteJobs.length > 0 ? (
        <>
          <div className="g-title">
            <span>{tr('set.sch.quoteGroup')}</span>
          </div>
          <div className="group jobs-group">{quoteJobs.map(renderJob)}</div>
        </>
      ) : null}

      {otherJobs.length > 0 ? (
        <>
          <div className="g-title">
            <span>{tr('set.sch.otherGroup')}</span>
          </div>
          <div className="group jobs-group">{otherJobs.map(renderJob)}</div>
        </>
      ) : null}
    </div>
  )
}
