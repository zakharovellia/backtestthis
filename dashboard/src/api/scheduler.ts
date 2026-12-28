import { apiClient } from './client'

export type JobScheduleKind = 'cron' | 'interval' | 'once'

export type JobOverlapPolicy = 'forbid' | 'allow'

export type JobMisfirePolicy = 'skip' | 'run_once'

export type JobRunStatus =
  | 'pending'
  | 'running'
  | 'success'
  | 'error'
  | 'timeout'
  | 'cancelled'

export type JobTrigger = 'schedule' | 'manual' | 'continue'

export interface JobTypeField {
  readonly key: string
  readonly kind: 'int' | 'string' | 'bool' | 'string_array'
  readonly required: boolean
}

export interface JobType {
  readonly type: string
  readonly title: string
  readonly description: string
  readonly paramsSchemaFields: readonly JobTypeField[]
  readonly defaultParams: Readonly<Record<string, unknown>>
  readonly minIntervalSeconds: number
  readonly timeoutSeconds: number
  readonly maxAttempts: number
  /** Executed by the maintenance container rather than an HTTP-side worker. */
  readonly maintenance: boolean
}

export interface Job {
  readonly id: string
  readonly systemKey: string | null
  readonly isSystem: boolean
  readonly owner: string | null
  readonly name: string
  readonly description: string
  readonly jobType: string
  readonly params: Readonly<Record<string, unknown>>
  readonly scheduleKind: JobScheduleKind
  readonly cronExpr: string | null
  readonly timezone: string
  readonly intervalSeconds: number | null
  readonly runAt: string | null
  readonly enabled: boolean
  readonly overlapPolicy: JobOverlapPolicy
  readonly misfirePolicy: JobMisfirePolicy
  readonly timeoutSeconds: number
  readonly maxAttempts: number
  readonly nextRunAt: string | null
  readonly lastRunAt: string | null
  readonly lastRun: JobRun | null
  readonly createdAt: string | null
  readonly updatedAt: string | null
}

/** Live counters the executor writes while a quote load runs. */
export interface RunProgress {
  readonly totalInstruments: number
  readonly processedInstruments: number
  readonly candlesLoaded: number
  readonly currentSymbol: string
  readonly message: string
}

/** Structured failure written beside the single-line error. */
export interface RunErrorDetails {
  readonly code: string
  readonly jobType: string
  readonly message: string
}

export interface JobRun {
  readonly id: string
  readonly jobId: string
  readonly status: JobRunStatus
  readonly attempt: number
  readonly trigger: JobTrigger
  readonly scheduledFor: string | null
  readonly startedAt: string | null
  readonly finishedAt: string | null
  readonly error: string | null
  readonly errorDetails: RunErrorDetails
  readonly result: Readonly<Record<string, unknown>>
  readonly progress: RunProgress
  readonly checkpoint: Readonly<Record<string, unknown>>
  readonly workerId: string | null
  readonly heartbeatAt: string | null
  readonly leaseUntil: string | null
  readonly createdAt: string | null
}

export interface CreateJobPayload {
  readonly name: string
  readonly description?: string
  readonly job_type: string
  readonly params: Record<string, unknown>
  readonly schedule_kind: JobScheduleKind
  readonly cron_expr?: string
  readonly timezone?: string
  readonly interval_seconds?: number
  readonly run_at?: string
  readonly enabled: boolean
  readonly overlap_policy: JobOverlapPolicy
  readonly misfire_policy: JobMisfirePolicy
}

export interface UpdateJobPayload {
  readonly id: string
  readonly updated_at: string
  readonly allow_system?: boolean
  readonly name?: string
  readonly description?: string
  readonly job_type?: string
  readonly params?: Record<string, unknown>
  readonly schedule_kind?: JobScheduleKind
  readonly cron_expr?: string
  readonly timezone?: string
  readonly interval_seconds?: number
  readonly run_at?: string
  readonly enabled?: boolean
  readonly overlap_policy?: JobOverlapPolicy
  readonly misfire_policy?: JobMisfirePolicy
}

export interface RunNowResult {
  readonly id: string
  readonly runId: string
  readonly status: JobRunStatus
}

export interface JobRunsQuery {
  readonly jobId: string
  readonly status?: JobRunStatus
  readonly limit?: number
  readonly offset?: number
}

export interface JobsResponse {
  readonly jobs: readonly Job[]
  readonly systemJobs: readonly Job[]
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function text(value: unknown): string | null {
  if (typeof value !== 'string') return null
  const trimmed = value.trim()
  return trimmed === '' ? null : trimmed
}

function flag(value: unknown, fallback: boolean): boolean {
  return typeof value === 'boolean' ? value : fallback
}

function amount(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function count(value: unknown): number {
  const parsed = amount(value)
  return parsed === null ? 0 : Math.max(0, Math.trunc(parsed))
}

function int(value: unknown, fallback: number): number {
  const parsed = amount(value)
  return parsed === null ? fallback : Math.trunc(parsed)
}

function plainObject(value: unknown): Record<string, unknown> {
  return isRecord(value) ? value : {}
}

const SCHEDULE_KINDS: readonly JobScheduleKind[] = ['cron', 'interval', 'once']
const OVERLAP_POLICIES: readonly JobOverlapPolicy[] = ['forbid', 'allow']
const MISFIRE_POLICIES: readonly JobMisfirePolicy[] = ['skip', 'run_once']
const RUN_STATUSES: readonly JobRunStatus[] = [
  'pending',
  'running',
  'success',
  'error',
  'timeout',
  'cancelled',
]

function pick<T extends string>(value: unknown, allowed: readonly T[], fallback: T): T {
  return (allowed as readonly unknown[]).includes(value) ? (value as T) : fallback
}

function parseJobTypeField(raw: unknown): JobTypeField | null {
  if (!isRecord(raw)) return null
  const key = text(raw.key)
  if (!key) return null
  return {
    key,
    kind: pick(raw.type, ['int', 'string', 'bool', 'string_array'] as const, 'string'),
    required: flag(raw.required, false),
  }
}

function parseJobType(raw: unknown): JobType | null {
  if (!isRecord(raw)) return null
  const type = text(raw.type)
  if (!type) return null
  const schema = plainObject(raw.params_schema)
  return {
    type,
    title: text(raw.title) ?? type,
    description: text(raw.description) ?? '',
    paramsSchemaFields: Array.isArray(schema.fields)
      ? schema.fields.reduce<JobTypeField[]>((acc, item) => {
          const field = parseJobTypeField(item)
          if (field) acc.push(field)
          return acc
        }, [])
      : [],
    defaultParams: plainObject(raw.default_params),
    minIntervalSeconds: int(raw.min_interval_seconds, 0),
    timeoutSeconds: int(raw.timeout_seconds, 0),
    maxAttempts: int(raw.max_attempts, 1),
    maintenance: flag(raw.maintenance, false),
  }
}

export function normalizeJobTypes(raw: unknown): JobType[] {
  const source = isRecord(raw) ? raw : {}
  if (!Array.isArray(source.types)) return []
  return source.types.reduce<JobType[]>((acc, item) => {
    const parsed = parseJobType(item)
    if (parsed) acc.push(parsed)
    return acc
  }, [])
}

function parseJob(raw: unknown): Job | null {
  if (!isRecord(raw)) return null
  const id = text(raw.id)
  if (!id) return null
  return {
    id,
    systemKey: text(raw.system_key),
    isSystem: flag(raw.is_system, false),
    owner: text(raw.owner),
    name: text(raw.name) ?? id,
    description: text(raw.description) ?? '',
    jobType: text(raw.job_type) ?? '',
    params: plainObject(raw.params),
    scheduleKind: pick(raw.schedule_kind, SCHEDULE_KINDS, 'cron'),
    cronExpr: text(raw.cron_expr),
    timezone: text(raw.timezone) ?? 'UTC',
    intervalSeconds: amount(raw.interval_seconds),
    runAt: text(raw.run_at),
    enabled: flag(raw.enabled, true),
    overlapPolicy: pick(raw.overlap_policy, OVERLAP_POLICIES, 'forbid'),
    misfirePolicy: pick(raw.misfire_policy, MISFIRE_POLICIES, 'skip'),
    timeoutSeconds: int(raw.timeout_seconds, 0),
    maxAttempts: int(raw.max_attempts, 1),
    nextRunAt: text(raw.next_run_at),
    lastRunAt: text(raw.last_run_at),
    lastRun: parseJobRun(raw.last_run),
    createdAt: text(raw.created_at),
    updatedAt: text(raw.updated_at),
  }
}

export function normalizeJob(raw: unknown): Job | null {
  return parseJob(raw)
}

export function normalizeJobs(raw: unknown): JobsResponse {
  const source = isRecord(raw) ? raw : {}
  return {
    jobs: Array.isArray(source.jobs)
      ? source.jobs.reduce<Job[]>((acc, item) => {
          const job = parseJob(item)
          if (job) acc.push(job)
          return acc
        }, [])
      : [],
    systemJobs: Array.isArray(source.system_jobs)
      ? source.system_jobs.reduce<Job[]>((acc, item) => {
          const job = parseJob(item)
          if (job) acc.push(job)
          return acc
        }, [])
      : [],
  }
}

const EMPTY_PROGRESS: RunProgress = {
  totalInstruments: 0,
  processedInstruments: 0,
  candlesLoaded: 0,
  currentSymbol: '',
  message: '',
}

export function normalizeProgress(raw: unknown): RunProgress {
  if (!isRecord(raw)) return EMPTY_PROGRESS
  return {
    totalInstruments: count(raw.total_instruments),
    processedInstruments: count(raw.processed_instruments),
    candlesLoaded: count(raw.candles_loaded),
    currentSymbol: text(raw.current_symbol) ?? '',
    message: text(raw.message) ?? '',
  }
}

const EMPTY_ERROR_DETAILS: RunErrorDetails = { code: '', jobType: '', message: '' }

export function normalizeErrorDetails(raw: unknown): RunErrorDetails {
  if (!isRecord(raw)) return EMPTY_ERROR_DETAILS
  return {
    code: text(raw.code) ?? '',
    jobType: text(raw.job_type) ?? '',
    message: text(raw.message) ?? '',
  }
}

function parseJobRun(raw: unknown): JobRun | null {
  if (!isRecord(raw)) return null
  const id = text(raw.id)
  const jobId = text(raw.job_id)
  if (!id || !jobId) return null
  return {
    id,
    jobId,
    status: pick(raw.status, RUN_STATUSES, 'pending'),
    attempt: int(raw.attempt, 1),
    trigger: pick(raw.trigger, ['schedule', 'manual', 'continue'] as const, 'schedule'),
    scheduledFor: text(raw.scheduled_for),
    startedAt: text(raw.started_at),
    finishedAt: text(raw.finished_at),
    error: text(raw.error),
    errorDetails: normalizeErrorDetails(raw.error_details),
    result: plainObject(raw.result),
    progress: normalizeProgress(raw.progress),
    checkpoint: plainObject(raw.checkpoint),
    workerId: text(raw.worker_id),
    heartbeatAt: text(raw.heartbeat_at),
    leaseUntil: text(raw.lease_until),
    createdAt: text(raw.created_at),
  }
}

export function normalizeJobRun(raw: unknown): JobRun | null {
  return parseJobRun(raw)
}

export function normalizeJobRuns(raw: unknown): JobRun[] {
  const source = isRecord(raw) ? raw : {}
  if (!Array.isArray(source.runs)) return []
  return source.runs.reduce<JobRun[]>((acc, item) => {
    const run = parseJobRun(item)
    if (run) acc.push(run)
    return acc
  }, [])
}

export async function fetchJobTypes(): Promise<JobType[]> {
  const { data } = await apiClient.get<unknown>('/api/FetchJobTypes')
  return normalizeJobTypes(data)
}

export async function fetchJobs(): Promise<JobsResponse> {
  const { data } = await apiClient.get<unknown>('/api/FetchJobs')
  return normalizeJobs(data)
}

export async function createJob(payload: CreateJobPayload): Promise<Job> {
  const { data } = await apiClient.post<unknown>('/api/CreateJob', payload)
  const job = normalizeJob(data)
  if (!job) throw new Error('CreateJob returned an unexpected body')
  return job
}

export async function updateJob(payload: UpdateJobPayload): Promise<Job> {
  const { data } = await apiClient.put<unknown>('/api/UpdateJob', payload)
  const job = normalizeJob(data)
  if (!job) throw new Error('UpdateJob returned an unexpected body')
  return job
}

export async function deleteJob(id: string): Promise<void> {
  await apiClient.post('/api/DeleteJob', { id })
}

/** Pause or resume a job. The server recomputes next_run_at when resuming. */
export async function setJobEnabled(id: string, enabled: boolean): Promise<Job> {
  const { data } = await apiClient.post<unknown>('/api/SetJobEnabled', { id, enabled })
  const job = normalizeJob(data)
  if (!job) throw new Error('SetJobEnabled returned an unexpected body')
  return job
}

export async function runJobNow(id: string): Promise<RunNowResult> {
  const { data } = await apiClient.post<unknown>('/api/RunJobNow', { id })
  if (!isRecord(data) || typeof data.run_id !== 'string') {
    throw new Error('RunJobNow returned an unexpected body')
  }
  return {
    id: text(data.id) ?? id,
    runId: data.run_id,
    status: pick(data.status, RUN_STATUSES, 'pending'),
  }
}

/** Cancel a pending or running run; the server answers the cancelled run. */
export async function cancelJobRun(runId: string): Promise<JobRun> {
  const { data } = await apiClient.post<unknown>('/api/CancelJobRun', { id: runId })
  const run = parseJobRun(data)
  if (!run) throw new Error('CancelJobRun returned an unexpected body')
  return run
}

/** One run with its live progress, checkpoint, lease and error details. */
export async function fetchRun(runId: string): Promise<JobRun> {
  const { data } = await apiClient.get<unknown>('/api/FetchRun', { params: { id: runId } })
  const run = parseJobRun(data)
  if (!run) throw new Error('FetchRun returned an unexpected body')
  return run
}

export async function fetchJobRuns(query: JobRunsQuery): Promise<JobRun[]> {
  const params: Record<string, string | number> = { job_id: query.jobId }
  if (query.status) params.status = query.status
  if (query.limit !== undefined) params.limit = query.limit
  if (query.offset !== undefined) params.offset = query.offset
  const { data } = await apiClient.get<unknown>('/api/FetchJobRuns', { params })
  return normalizeJobRuns(data)
}
