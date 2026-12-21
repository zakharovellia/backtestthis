import type {
  Job,
  JobMisfirePolicy,
  JobOverlapPolicy,
  JobRun,
  JobScheduleKind,
  JobType,
} from '@/api/scheduler'
import type { Locale, TranslationKey } from '@/i18n/translations'

export type Translate = (
  key: TranslationKey,
  vars?: Record<string, string | number>,
) => string

export type DayMode = 'daily' | 'weekdays' | 'custom'

export type ParamDraft = Record<string, string | string[]>

export interface JobDraft {
  editing: Job | null
  name: string
  description: string
  jobType: string
  params: ParamDraft
  kind: JobScheduleKind
  time: string
  dayMode: DayMode
  customDays: number[]
  timezone: string
  intervalSeconds: number
  runAtLocal: string
  enabled: boolean
  overlap: JobOverlapPolicy
  misfire: JobMisfirePolicy
}

export const TIMEZONES = ['Europe/Moscow', 'UTC'] as const

export const DAYS_ORDER = [1, 2, 3, 4, 5, 6, 0] as const

export const INTERVAL_CHOICES = [300, 900, 1800, 3600, 7200, 14400, 21600, 43200, 86400]

const DEFAULT_TIMEZONE = 'Europe/Moscow'

function pad2(value: number): string {
  return value < 10 ? `0${value}` : String(value)
}

function localeTag(locale: Locale | string): string {
  return locale === 'ru' ? 'ru-RU' : locale === 'zh' ? 'zh-CN' : 'en-US'
}

function zoneParts(iso: string | Date, timeZone: string): Record<string, string> {
  const date = typeof iso === 'string' ? new Date(iso) : iso
  if (Number.isNaN(date.getTime())) return {}
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone,
    hour12: false,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).formatToParts(date)
  return parts.reduce<Record<string, string>>((acc, part) => {
    if (part.type !== 'literal') acc[part.type] = part.value
    return acc
  }, {})
}

function zoneOffsetMs(date: Date, timeZone: string): number {
  const parts = zoneParts(date, timeZone)
  if (!parts.year) return 0
  const asUtc = Date.UTC(
    Number(parts.year),
    Number(parts.month) - 1,
    Number(parts.day),
    Number(parts.hour) % 24,
    Number(parts.minute),
    Number(parts.second),
  )
  return asUtc - Math.floor(date.getTime() / 1000) * 1000
}

/** Wall-clock time in `timeZone` to an ISO instant (UTC). */
export function zonedLocalToIso(value: string, timeZone: string): string | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(value.trim())
  if (!match) return null
  const [year, month, day, hour, minute] = match.slice(1).map(Number)
  const guess = Date.UTC(year, month - 1, day, hour, minute)
  let instant = guess
  for (let index = 0; index < 2; index += 1) {
    instant = guess - zoneOffsetMs(new Date(instant), timeZone)
  }
  return new Date(instant).toISOString()
}

/** ISO instant to a `datetime-local` value in `timeZone`. */
export function isoToZonedLocal(iso: string | null, timeZone: string): string {
  if (!iso) return ''
  const parts = zoneParts(iso, timeZone)
  if (!parts.year) return ''
  return `${parts.year}-${parts.month}-${parts.day}T${pad2(Number(parts.hour) % 24)}:${parts.minute}`
}

export function instantInZone(iso: string | null, locale: Locale | string, timeZone: string): string {
  if (!iso) return '—'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(localeTag(locale), {
    timeZone,
    day: '2-digit',
    month: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  }).format(date)
}

export function weekdayLabel(dow: number, locale: Locale | string): string {
  const date = new Date(Date.UTC(2024, 0, 7 + dow))
  return new Intl.DateTimeFormat(localeTag(locale), {
    weekday: 'short',
    timeZone: 'UTC',
  }).format(date)
}

export function cronFields(expr: string): { minute: number; hour: number; dow: string } | null {
  const fields = expr.trim().split(/\s+/)
  if (fields.length !== 6) return null
  const minute = Number(fields[1])
  const hour = Number(fields[2])
  if (!Number.isInteger(minute) || !Number.isInteger(hour)) return null
  if (minute < 0 || minute > 59 || hour < 0 || hour > 23) return null
  return { minute, hour, dow: fields[5] }
}

export function cronDayMode(dow: string): { mode: DayMode; customDays: number[] } {
  if (dow === '*') return { mode: 'daily', customDays: [] }
  if (dow === '1-5') return { mode: 'weekdays', customDays: [] }
  const days = dow
    .split(',')
    .map((value) => Number(value))
    .filter((value) => Number.isInteger(value) && value >= 0 && value <= 6)
  if (days.length > 0) return { mode: 'custom', customDays: days }
  return { mode: 'daily', customDays: [] }
}

export function buildCronExpr(
  draft: Pick<JobDraft, 'time' | 'dayMode' | 'customDays'>,
): string {
  const [rawHour, rawMinute] = draft.time.split(':')
  const hour = Math.min(23, Math.max(0, Number(rawHour) || 0))
  const minute = Math.min(59, Math.max(0, Number(rawMinute) || 0))
  const dow =
    draft.dayMode === 'daily'
      ? '*'
      : draft.dayMode === 'weekdays'
        ? '1-5'
        : [...draft.customDays].sort((left, right) => left - right).join(',') || '1-5'
  return `0 ${minute} ${hour} * * ${dow}`
}

export function intervalLabel(seconds: number, t: Translate): string {
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return t('set.sch.f.everyMin', { n: minutes })
  const hours = minutes / 60
  return t('set.sch.f.everyN', { n: Number.isInteger(hours) ? hours : hours.toFixed(1) })
}

export function intervalOptions(minSeconds: number, current: number): number[] {
  const options = INTERVAL_CHOICES.filter((seconds) => seconds >= Math.max(60, minSeconds))
  if (!options.includes(current)) options.push(current)
  return [...new Set(options)].sort((left, right) => left - right)
}

export function clampDepthDays(raw: string): number {
  const trimmed = raw.trim()
  if (trimmed === '') return 3
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed)) return 3
  return Math.min(36500, Math.max(1, Math.trunc(parsed)))
}

export function commitDepthDays(raw: string, current: number): number | null {
  const trimmed = raw.trim()
  const parsed = trimmed === '' ? 3 : Number(trimmed)
  if (!Number.isFinite(parsed)) return null
  const clamped = Math.min(36500, Math.max(1, Math.trunc(parsed)))
  return clamped === current ? null : clamped
}

function depthDaysValue(value: unknown): number {
  const parsed = typeof value === 'number' ? value : Number(value)
  return Number.isFinite(parsed) && parsed > 0 ? Math.trunc(parsed) : 3
}

export function paramsSummary(
  job: Pick<Job, 'params'>,
  type: JobType | undefined,
  providerName: (code: string) => string,
  t: Translate,
): string {
  const keys = type ? type.paramsSchemaFields.map((field) => field.key) : Object.keys(job.params)
  const parts: string[] = []
  for (const key of keys) {
    const raw = job.params[key]
    if (key === 'depth_days') continue
    if (key === 'depth_mode') {
      const mode = raw === 'max' ? 'max' : 'days'
      parts.push(
        mode === 'max'
          ? t('set.sch.depth.summaryMax')
          : t('set.sch.depth.summaryDays', {
              days: depthDaysValue(job.params.depth_days),
            }),
      )
      continue
    }
    const items = Array.isArray(raw)
      ? raw.filter((item): item is string => typeof item === 'string')
      : []
    if (items.length === 0) {
      if (key === 'providers') parts.push(t('set.sch.providersAll'))
      else if (key === 'symbols') parts.push(t('set.sch.symbolsAll'))
      else if (key === 'strategy_ids') parts.push(t('set.sch.strategiesAll'))
      continue
    }
    if (key === 'providers') parts.push(items.map(providerName).join(', '))
    else parts.push(items.join(', '))
  }
  return parts.length > 0 ? parts.join(' · ') : t('set.sch.paramsAll')
}

export function scheduleText(job: Job, t: Translate, locale: Locale | string): string {
  if (job.scheduleKind === 'interval') {
    const minutes = Math.round((job.intervalSeconds ?? 3600) / 60)
    if (minutes < 60) return t('set.sch.mode.minutes', { n: minutes })
    const hours = minutes / 60
    return t('set.sch.mode.hours', {
      n: Number.isInteger(hours) ? hours : Number(hours.toFixed(1)),
    })
  }
  if (job.scheduleKind === 'once') {
    return t('set.sch.mode.once', {
      when: instantInZone(job.runAt, locale, job.timezone),
      tz: job.timezone,
    })
  }
  if (!job.cronExpr) return '—'
  const fields = cronFields(job.cronExpr)
  if (!fields) return job.cronExpr
  const time = `${pad2(fields.hour)}:${pad2(fields.minute)}`
  const tz = job.timezone
  if (fields.dow === '*') return t('set.sch.mode.daily', { time, tz })
  if (fields.dow === '1-5') return t('set.sch.mode.weekdays', { time, tz })
  const days = fields.dow
    .split(',')
    .map((value) => Number(value))
    .filter((value) => Number.isInteger(value) && value >= 0 && value <= 6)
    .map((value) => weekdayLabel(value, locale))
    .join(', ')
  if (!days) return job.cronExpr
  return t('set.sch.mode.custom', { days, time, tz })
}

export function nextRunText(
  job: Job,
  t: Translate,
  locale: Locale | string,
): string {
  if (!job.enabled) return t('set.sch.paused')
  if (!job.nextRunAt) {
    return job.scheduleKind === 'once' ? t('set.sch.onceDone') : t('set.sch.nextNone')
  }
  return t('set.sch.next', {
    when: instantInZone(job.nextRunAt, locale, job.timezone),
    tz: job.timezone,
  })
}

export function lastRunText(
  run: JobRun | null | undefined,
  t: Translate,
  locale: Locale | string,
  timeZone: string,
): string {
  if (!run) return t('set.sch.never')
  const at = run.finishedAt ?? run.startedAt ?? run.createdAt
  const when = at ? instantInZone(at, locale, timeZone) : '—'
  const statusKey: TranslationKey = `set.sch.st.${run.status}`
  return `${t(statusKey)} · ${when}`
}

export function runDetail(run: JobRun): string {
  if (run.error) return run.error
  const detail = run.result.detail
  if (typeof detail === 'string' && detail.trim() !== '') return detail
  const summary = run.result.summary
  if (typeof summary === 'string' && summary.trim() !== '') return summary
  return '—'
}

export function typeOf(types: readonly JobType[], code: string): JobType | undefined {
  return types.find((entry) => entry.type === code)
}

export function draftParams(
  type: JobType | undefined,
  source: Readonly<Record<string, unknown>>,
): ParamDraft {
  const draft: ParamDraft = {}
  if (!type) return draft
  for (const field of type.paramsSchemaFields) {
    const value = source[field.key]
    if (field.kind === 'string_array') {
      draft[field.key] = Array.isArray(value)
        ? value.filter((item): item is string => typeof item === 'string')
        : []
    } else if (field.kind === 'bool') {
      draft[field.key] = value === true ? 'true' : 'false'
    } else {
      if (value === undefined || value === null) {
        const fallback = type.defaultParams[field.key]
        draft[field.key] =
          fallback === undefined || fallback === null ? '' : String(fallback)
      } else {
        draft[field.key] = String(value)
      }
    }
  }
  return draft
}

export function buildParams(type: JobType | undefined, draft: ParamDraft): Record<string, unknown> {
  const params: Record<string, unknown> = {}
  if (!type) return params
  for (const field of type.paramsSchemaFields) {
    const value = draft[field.key]
    if (field.kind === 'string_array') {
      const items = splitList(Array.isArray(value) ? value.join(',') : value ?? '')
      if (items.length > 0) params[field.key] = items
      continue
    }
    if (field.kind === 'int') {
      const text = typeof value === 'string' ? value.trim() : ''
      if (text === '') continue
      const parsed = Number(text)
      if (Number.isFinite(parsed)) {
        const intValue = Math.trunc(parsed)
        params[field.key] =
          field.key === 'depth_days' ? Math.min(36500, Math.max(1, intValue)) : intValue
      }
      continue
    }
    if (field.kind === 'bool') {
      params[field.key] = value === 'true'
      continue
    }
    const text = typeof value === 'string' ? value.trim() : ''
    if (text !== '') params[field.key] = text
  }
  return params
}

export function splitList(raw: string): string[] {
  return [
    ...new Set(
      raw
        .split(/[\n,]+/)
        .map((item) => item.trim())
        .filter((item) => item !== ''),
    ),
  ]
}

export function newDraft(types: readonly JobType[], now = new Date()): JobDraft {
  const type = types[0]
  const timezone = DEFAULT_TIMEZONE
  return {
    editing: null,
    name: '',
    description: '',
    jobType: type?.type ?? '',
    params: draftParams(type, {}),
    kind: 'cron',
    time: '03:00',
    dayMode: 'daily',
    customDays: [],
    timezone,
    intervalSeconds: Math.max(3600, type?.minIntervalSeconds ?? 0),
    runAtLocal: isoToZonedLocal(new Date(now.getTime() + 10 * 60_000).toISOString(), timezone),
    enabled: true,
    overlap: 'forbid',
    misfire: 'skip',
  }
}

/**
 * Системные задания заданы реестром кода — в UI их расписание read-only:
 * кнопки «Изменить» и «Удалить» скрыты, остаются «Сейчас», история и пауза.
 * Причина — упрощённая модель формы (целые минута/час и дни) не выражает
 * произвольные выражения (например, шаг минут 30 и часы 7-23, дни TUE-SAT),
 * поэтому сохранение формы молча переписало бы расписание системного задания.
 */
export function canManageJob(job: Pick<Job, 'isSystem'>): boolean {
  return !job.isSystem
}

export function draftFromJob(job: Job, types: readonly JobType[], now = new Date()): JobDraft {
  const type = typeOf(types, job.jobType)
  const timezone = TIMEZONES.includes(job.timezone as (typeof TIMEZONES)[number])
    ? job.timezone
    : DEFAULT_TIMEZONE
  const draft: JobDraft = {
    editing: job,
    name: job.name,
    description: job.description,
    jobType: job.jobType,
    params: draftParams(type, job.params),
    kind: job.scheduleKind,
    time: '03:00',
    dayMode: 'daily',
    customDays: [],
    timezone,
    intervalSeconds: Math.max(
      job.intervalSeconds ?? 3600,
      type?.minIntervalSeconds ?? 0,
      60,
    ),
    runAtLocal: isoToZonedLocal(
      job.runAt ?? new Date(now.getTime() + 10 * 60_000).toISOString(),
      timezone,
    ),
    enabled: job.enabled,
    overlap: job.overlapPolicy,
    misfire: job.misfirePolicy,
  }
  if (job.scheduleKind === 'cron' && job.cronExpr) {
    const fields = cronFields(job.cronExpr)
    if (fields) {
      draft.time = `${pad2(fields.hour)}:${pad2(fields.minute)}`
      const parsed = cronDayMode(fields.dow)
      draft.dayMode = parsed.mode
      draft.customDays = parsed.customDays
    }
  }
  return draft
}

export function schedulePayload(
  draft: JobDraft,
): { schedule_kind: JobScheduleKind; cron_expr?: string; interval_seconds?: number; run_at?: string; timezone?: string } {
  if (draft.kind === 'cron') {
    return {
      schedule_kind: 'cron',
      cron_expr: buildCronExpr(draft),
      timezone: draft.timezone,
    }
  }
  if (draft.kind === 'interval') {
    return { schedule_kind: 'interval', interval_seconds: Math.round(draft.intervalSeconds) }
  }
  const runAt = zonedLocalToIso(draft.runAtLocal, draft.timezone)
  return { schedule_kind: 'once', run_at: runAt ?? undefined, timezone: draft.timezone }
}