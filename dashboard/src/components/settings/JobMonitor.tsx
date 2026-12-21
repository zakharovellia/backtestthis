import { useCallback, useEffect, useRef, useState } from 'react'
import { apiErrorMessage } from '@/api/client'
import {
  cancelJobRun,
  fetchJobRuns,
  fetchRun,
  type Job,
  type JobRun,
  type JobRunStatus,
} from '@/api/scheduler'
import { confirmDialog } from '@/components/ConfirmHost'
import { ChevronDownIcon, ClockIcon, RefreshIcon } from '@/components/Icons'
import { toast } from '@/components/ToastHost'
import { useI18n } from '@/i18n/I18nContext'
import type { Locale } from '@/i18n/translations'
import {
  RUNS_LIMIT,
  RUN_FILTER_STATUSES,
  RUN_POLL_MS,
  appendRuns,
  hasProgress,
  isActiveRunStatus,
  mergeRuns,
  progressPercent,
  runCheckpointText,
  runErrorText,
  runResultText,
  runStatusBadge,
  runStatusKey,
  runTimestamp,
  runTriggerKey,
} from '@/settings/jobRuns'
import { instantInZone } from '@/settings/schedule'
import '@/styles/settings-misc.css'

export interface JobMonitorProps {
  job: Job
  /** Admin only: a non-admin sees the history without the mutating controls. */
  canManage: boolean
  /** Parent bump that asks for a fresh history, e.g. after Run Now. */
  version: number
  /** Called after a run is cancelled so the job list can refresh. */
  onChanged: () => void
  /** Test seam for the live-progress interval. */
  pollIntervalMs?: number
}

function stamp(iso: string | null, locale: Locale, timeZone: string): string {
  return iso ? instantInZone(iso, locale, timeZone) : '—'
}

function ProgressBar({ run }: { run: JobRun }) {
  const percent = progressPercent(run.progress)
  return (
    <div
      className="progress"
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={percent ?? 0}
      aria-label={run.id}
    >
      <i style={{ width: `${percent ?? 0}%` }} />
    </div>
  )
}

function RunCard({
  run,
  canManage,
  busy,
  locale,
  timeZone,
  onCancel,
}: {
  run: JobRun
  canManage: boolean
  busy: boolean
  locale: Locale
  timeZone: string
  onCancel: (run: JobRun) => void
}) {
  const { t } = useI18n()
  const active = isActiveRunStatus(run.status)
  const progress = run.progress
  const failure = runErrorText(run)
  const result = runResultText(run)
  const checkpoint = runCheckpointText(run)

  return (
    <div className={`job-run${active ? ' is-active' : ''} is-${run.status}`}>
      <div className="job-run-top">
        <span className={runStatusBadge(run.status)}>{t(runStatusKey(run.status))}</span>
        <span className="job-run-when">
          {t(runTriggerKey(run.trigger))} · {stamp(runTimestamp(run), locale, timeZone)}
        </span>
        <div className="grow" />
        {active && canManage ? (
          <button
            type="button"
            className="btn sm is-danger"
            disabled={busy}
            onClick={() => onCancel(run)}
          >
            {busy ? t('set.sch.mon.cancelling') : t('set.sch.mon.cancel')}
          </button>
        ) : null}
      </div>

      {active || hasProgress(progress) ? (
        <div className="job-run-progress">
          <ProgressBar run={run} />
          <div className="job-progress-text">
            {t('set.sch.mon.counters', {
              done: progress.processedInstruments,
              total: progress.totalInstruments,
              candles: progress.candlesLoaded,
            })}
            {progress.currentSymbol
              ? ` · ${t('set.sch.mon.symbol', { symbol: progress.currentSymbol })}`
              : ''}
            {progress.message ? ` · ${progress.message}` : ''}
          </div>
        </div>
      ) : null}

      <div className="job-run-meta">
        <span>{t('set.sch.mon.started', { when: stamp(run.startedAt, locale, timeZone) })}</span>
        <span>
          {t('set.sch.mon.heartbeat', { when: stamp(run.heartbeatAt, locale, timeZone) })}
        </span>
        <span>
          {t('set.sch.mon.finished', { when: stamp(run.finishedAt, locale, timeZone) })}
        </span>
        <span>{t('set.sch.mon.worker', { id: run.workerId ?? '—' })}</span>
        <span>{t('set.sch.mon.attempt', { n: run.attempt })}</span>
      </div>

      {failure !== '' ? (
        <div className="job-run-error" role="alert">
          <b>{t('set.sch.mon.error')}</b>
          <div>{failure}</div>
          {run.error && run.error !== failure ? <small>{run.error}</small> : null}
          {run.errorDetails.jobType ? (
            <small>{t('set.sch.mon.errorJob', { type: run.errorDetails.jobType })}</small>
          ) : null}
        </div>
      ) : null}

      {result !== '' ? (
        <div className="job-run-result">
          <b>{t('set.sch.mon.result')}</b> {result}
        </div>
      ) : null}
      {checkpoint !== '' ? (
        <div className="job-run-result">
          <b>{t('set.sch.mon.checkpoint')}</b> {checkpoint}
        </div>
      ) : null}
    </div>
  )
}

/**
 * Run history of one job with live progress. The history reloads when the
 * parent bumps `version` (after Run Now); while any visible run is pending or
 * running the panel asks for that run every `pollIntervalMs` so counters,
 * heartbeat and worker stay current, and stops once nothing is active.
 */
export function JobMonitor({
  job,
  canManage,
  version,
  onChanged,
  pollIntervalMs = RUN_POLL_MS,
}: JobMonitorProps) {
  const { t, locale } = useI18n()
  const [runs, setRuns] = useState<JobRun[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [statusFilter, setStatusFilter] = useState<JobRunStatus | 'all'>('all')
  const [busyRun, setBusyRun] = useState<string | null>(null)
  const [more, setMore] = useState(false)
  const requestId = useRef(0)
  const confirmingRef = useRef(false)
  const onChangedRef = useRef(onChanged)
  onChangedRef.current = onChanged

  const load = useCallback(
    async (offset: number) => {
      const ticket = requestId.current + 1
      requestId.current = ticket
      try {
        const page = await fetchJobRuns({
          jobId: job.id,
          status: statusFilter === 'all' ? undefined : statusFilter,
          limit: RUNS_LIMIT,
          offset,
        })
        if (requestId.current !== ticket) return
        setRuns((previous) =>
          offset === 0 ? page : appendRuns(previous ?? [], page),
        )
        setError(null)
        setMore(page.length >= RUNS_LIMIT)
      } catch (caught) {
        if (requestId.current !== ticket) return
        setError(apiErrorMessage(caught))
        setMore(false)
      }
    },
    [job.id, statusFilter],
  )

  useEffect(() => {
    void load(0)
  }, [load, version])

  const activeIds = (runs ?? [])
    .filter((run) => isActiveRunStatus(run.status))
    .map((run) => run.id)
  const activeKey = activeIds.join(',')

  useEffect(() => {
    if (activeKey === '') return
    let cancelled = false
    let timer: number | undefined
    const ids = activeKey.split(',')
    const generation = requestId.current

    const schedule = () => {
      if (cancelled) return
      timer = window.setTimeout(() => void tick(), pollIntervalMs)
    }

    const tick = async () => {
      const settled = await Promise.allSettled(ids.map((id) => fetchRun(id)))
      if (cancelled || requestId.current !== generation) return
      const fresh: JobRun[] = []
      for (const result of settled) {
        if (result.status === 'fulfilled') fresh.push(result.value)
      }
      if (fresh.length > 0) {
        const finished = fresh.some((run) => !isActiveRunStatus(run.status))
        setRuns((previous) => (previous ? mergeRuns(previous, fresh) : fresh))
        if (finished) onChangedRef.current()
      }
      schedule()
    }

    schedule()
    return () => {
      cancelled = true
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [activeKey, pollIntervalMs, statusFilter])

  const cancel = async (run: JobRun) => {
    if (busyRun || confirmingRef.current) return
    confirmingRef.current = true
    setBusyRun(run.id)
    try {
      const confirmed = await confirmDialog({
        title: t('set.sch.mon.cancelConfirm'),
        message: t('set.sch.mon.cancelMsg'),
        ok: t('set.sch.mon.cancel'),
        cancel: t('set.sch.confirm.cancel'),
        danger: true,
      })
      if (!confirmed) return
      const cancelled = await cancelJobRun(run.id)
      setRuns((previous) => (previous ? mergeRuns(previous, [cancelled]) : [cancelled]))
      toast({ type: 'info', title: t('set.sch.mon.cancelled'), sub: run.id })
      onChangedRef.current()
    } catch (caught) {
      toast({
        type: 'error',
        title: t('set.sch.mon.cancelFail'),
        sub: apiErrorMessage(caught),
      })
    } finally {
      confirmingRef.current = false
      setBusyRun(null)
    }
  }

  return (
    <div className="job-runs job-monitor">
      <div className="job-monitor-bar">
        <span className="job-monitor-title">
          <ClockIcon size={13} />
          {t('set.sch.mon.title')}
        </span>
        <div className="grow" />
        <label className="job-monitor-filter">
          <span>{t('set.sch.mon.filter')}</span>
          <select
            className="select"
            value={statusFilter}
            onChange={(event) => setStatusFilter(event.target.value as JobRunStatus | 'all')}
          >
            <option value="all">{t('set.sch.mon.filterAll')}</option>
            {RUN_FILTER_STATUSES.map((status) => (
              <option key={status} value={status}>
                {t(runStatusKey(status))}
              </option>
            ))}
          </select>
        </label>
        <button
          type="button"
          className="btn sm plain icon"
          aria-label={t('set.sch.mon.refresh')}
          title={t('set.sch.mon.refresh')}
          onClick={() => void load(0)}
        >
          <RefreshIcon size={13} />
        </button>
      </div>

      {error ? (
        <div className="g-note" role="alert">
          {t('set.sch.loadFail')}: {error}
        </div>
      ) : null}

      {runs === null ? (
        <div className="faint">{t('set.sch.mon.loading')}</div>
      ) : runs.length === 0 ? (
        <div className="faint">{t('set.sch.runs.empty')}</div>
      ) : (
        <div className="job-run-list">
          {runs.map((run) => (
            <RunCard
              key={run.id}
              run={run}
              canManage={canManage}
              busy={busyRun === run.id}
              locale={locale}
              timeZone={job.timezone}
              onCancel={(target) => void cancel(target)}
            />
          ))}
        </div>
      )}

      {more && runs !== null ? (
        <button type="button" className="btn sm plain" onClick={() => void load(runs.length)}>
          <ChevronDownIcon size={13} />
          {t('set.sch.mon.more')}
        </button>
      ) : null}
    </div>
  )
}
