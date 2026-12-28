import type {
  Job,
  JobRun,
  JobRunStatus,
  JobTrigger,
  RunErrorDetails,
  RunProgress,
} from '@/api/scheduler'
import type { TranslationKey } from '@/i18n/translations'

/** How often an open run monitor asks for live progress of a pending or running run. */
export const RUN_POLL_MS = 3000

/** Run-history page the monitor loads; the API accepts 1..200. */
export const RUNS_LIMIT = 10

/** Statuses the executor can still act on, so polling stays meaningful. */
const ACTIVE_STATUSES: readonly JobRunStatus[] = ['pending', 'running']

/**
 * Quote-load job types executed by the maintenance container. The dashboard
 * marks them in the list because they are the background sync jobs an admin
 * watches, unlike the HTTP-side freshness jobs.
 */
export const QUOTE_JOB_PROVIDERS: Readonly<Record<string, string>> = {
  'quotes.finam': 'finam',
  'quotes.bybit': 'bybit',
  'quotes.hyperliquid': 'hyperliquid',
}

export function quoteProviderOf(jobType: string): string | null {
  return QUOTE_JOB_PROVIDERS[jobType] ?? null
}

export function isQuoteJob(job: Pick<Job, 'jobType'>): boolean {
  return quoteProviderOf(job.jobType) !== null
}

export function isActiveRunStatus(status: JobRunStatus): boolean {
  return ACTIVE_STATUSES.includes(status)
}

/** Replaces the run with the same id, or prepends a run the list lacks. */
export function mergeRun(runs: readonly JobRun[], run: JobRun): JobRun[] {
  const index = runs.findIndex((item) => item.id === run.id)
  if (index < 0) return [run, ...runs]
  const next = [...runs]
  next[index] = run
  return next
}

/** Folds a batch of fresh run views into the list, keeping order stable. */
export function mergeRuns(runs: readonly JobRun[], fresh: readonly JobRun[]): JobRun[] {
  return fresh.reduce<JobRun[]>((acc, run) => mergeRun(acc, run), [...runs])
}

/**
 * Completed share of the instrument loop as a 0..100 number, or null while
 * the executor has not reported a total yet — the bar then stays empty
 * instead of claiming zero progress.
 */
export function progressPercent(progress: RunProgress): number | null {
  if (progress.totalInstruments <= 0) return null
  const done = Math.min(progress.processedInstruments, progress.totalInstruments)
  return Math.round((done / progress.totalInstruments) * 100)
}

/** True when the executor reported anything an admin can display. */
export function hasProgress(progress: RunProgress): boolean {
  return (
    progress.totalInstruments > 0 ||
    progress.processedInstruments > 0 ||
    progress.candlesLoaded > 0 ||
    progress.currentSymbol !== '' ||
    progress.message !== ''
  )
}

/** Most specific timestamp a run carries. */
export function runTimestamp(run: JobRun): string | null {
  return run.finishedAt ?? run.startedAt ?? run.createdAt
}

function scalar(value: unknown): string | null {
  if (typeof value === 'string') return value.trim() === '' ? null : value.trim()
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  if (Array.isArray(value)) {
    const items = value.map(scalar).filter((item): item is string => item !== null)
    return items.length > 0 ? items.join(', ') : null
  }
  return null
}

/**
 * One-line rendering of the execution's structured jsonb: `code · message`
 * for error_details, `key=value · key=value` for result. Nested objects are
 * skipped rather than printed as [object Object]; a body with no printable
 * field renders as an empty string and the caller hides the line.
 */
export function jsonSummary(raw: Readonly<Record<string, unknown>>): string {
  return Object.entries(raw)
    .map(([key, value]) => {
      const text = scalar(value)
      return text === null ? null : `${key}=${text}`
    })
    .filter((item): item is string => item !== null)
    .join(' · ')
}

export function errorDetailsSummary(details: RunErrorDetails): string {
  if (details.code === '' && details.message === '') return ''
  const parts = [details.code, details.message].filter((item) => item !== '')
  return parts.join(' · ')
}

/** The failure line: the structured code and message, else the plain error. */
export function runErrorText(run: JobRun): string {
  const details = errorDetailsSummary(run.errorDetails)
  if (details !== '') return details
  return run.error ?? ''
}

export function runResultText(run: JobRun): string {
  return jsonSummary(run.result)
}

export function runCheckpointText(run: JobRun): string {
  return jsonSummary(run.checkpoint)
}

/** Statuses offered as an optional history filter, newest states first. */
export const RUN_FILTER_STATUSES: readonly JobRunStatus[] = [
  'success',
  'error',
  'timeout',
  'cancelled',
  'running',
  'pending',
]

/** Translation key of a run status, shared by the badge and the filter. */
export function runStatusKey(status: JobRunStatus): TranslationKey {
  return `set.sch.st.${status}` as TranslationKey
}

/** Translation key of a run trigger. */
export function runTriggerKey(trigger: JobTrigger): TranslationKey {
  if (trigger === 'manual') return 'set.sch.trigger.manual'
  if (trigger === 'continue') return 'set.sch.trigger.continue'
  return 'set.sch.trigger.schedule'
}

/** Badge class the settings CSS already styles for each run status. */
export function runStatusBadge(status: JobRunStatus): string {
  if (status === 'success') return 'badge long'
  if (status === 'error' || status === 'timeout') return 'badge short'
  if (status === 'running') return 'badge blue'
  return 'badge gray'
}

/** Appends a page of history, skipping runs already listed. */
export function appendRuns(runs: readonly JobRun[], page: readonly JobRun[]): JobRun[] {
  const seen = new Set(runs.map((run) => run.id))
  return [...runs, ...page.filter((run) => !seen.has(run.id))]
}
