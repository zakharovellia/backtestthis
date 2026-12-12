import type { TimezoneMode } from '@/settings/settings'

const TIME_ZONES: Record<TimezoneMode, string | undefined> = {
  msk: 'Europe/Moscow',
  utc: 'UTC',
  local: undefined,
}

export function timeZoneFor(mode: TimezoneMode): string | undefined {
  return TIME_ZONES[mode]
}

export function formatClock(date: Date, mode: TimezoneMode, locale: string): string {
  return new Intl.DateTimeFormat(locale, {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23',
    timeZone: TIME_ZONES[mode],
  }).format(date)
}
