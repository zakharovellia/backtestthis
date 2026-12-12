import { useMemo, type CSSProperties } from 'react'
import type { Quote } from '@/api/quotes'
import { ChevronLeftIcon, ChevronRightIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import {
  isoMonthOf,
  monthGrid,
  returnIntensity,
  sessionReturnAt,
  shiftIsoMonth,
  weekdayLabels,
} from './dayData'

interface DayCalendarProps {
  sessions: string[]
  daily: Quote[]
  typicalReturn: number
  selectedIndex: number
  noteDates: Set<string>
  monthKey: string
  onMonthChange: (monthKey: string) => void
  onSelect: (index: number) => void
}

export function DayCalendar({
  sessions,
  daily,
  typicalReturn,
  selectedIndex,
  noteDates,
  monthKey,
  onMonthChange,
  onSelect,
}: DayCalendarProps) {
  const { t, locale } = useI18n()
  const indexByDate = useMemo(
    () => new Map(sessions.map((date, index) => [date, index])),
    [sessions],
  )
  const firstMonth = sessions.length ? isoMonthOf(sessions[0]) : monthKey
  const lastMonth = sessions.length ? isoMonthOf(sessions[sessions.length - 1]) : monthKey
  const labels = useMemo(() => weekdayLabels(locale), [locale])
  const monthLabel = useMemo(
    () =>
      new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric', timeZone: 'UTC' })
        .format(new Date(`${monthKey}-15T12:00:00Z`))
        .replace(/\s?г\.$/, ''),
    [locale, monthKey],
  )
  const cells = useMemo(() => {
    const grid = monthGrid(monthKey)
    let lastDay = grid.length - 1
    while (lastDay >= 0 && grid[lastDay].iso === null) lastDay -= 1
    return grid.slice(0, Math.ceil((lastDay + 1) / 7) * 7)
  }, [monthKey])

  return (
    <div className="day-popover day-calendar" role="dialog" aria-label={t('day.pickDate')}>
      <div className="cal-head">
        <button
          type="button"
          className="btn plain sm icon"
          aria-label={t('day.calendar.prevMonth')}
          title={t('day.calendar.prevMonth')}
          disabled={monthKey <= firstMonth}
          onClick={() => onMonthChange(shiftIsoMonth(monthKey, -1))}
        >
          <ChevronLeftIcon size={14} strokeWidth={2.2} />
        </button>
        <b>{monthLabel}</b>
        <button
          type="button"
          className="btn plain sm icon"
          aria-label={t('day.calendar.nextMonth')}
          title={t('day.calendar.nextMonth')}
          disabled={monthKey >= lastMonth}
          onClick={() => onMonthChange(shiftIsoMonth(monthKey, 1))}
        >
          <ChevronRightIcon size={14} strokeWidth={2.2} />
        </button>
      </div>
      <div className="cal-grid">
        {labels.map((label, index) => (
          <span className="cal-dow" key={`${label}-${index}`}>
            {label}
          </span>
        ))}
        {cells.map((cell, position) => {
          if (!cell.iso || cell.day === null) return <span key={`empty-${position}`} />
          const index = indexByDate.get(cell.iso)
          if (index === undefined) {
            return (
              <button key={cell.iso} type="button" className="cal-d na" disabled>
                {cell.day}
              </button>
            )
          }
          const value = sessionReturnAt(daily, index) ?? 0
          const style = { '--a': returnIntensity(value, typicalReturn).toFixed(2) } as CSSProperties
          const hasNotes = noteDates.has(cell.iso)
          return (
            <button
              key={cell.iso}
              type="button"
              className={`cal-d ${value >= 0 ? 'up' : 'dn'}${index === selectedIndex ? ' sel' : ''}`}
              style={style}
              aria-label={cell.iso}
              aria-pressed={index === selectedIndex}
              title={`${value >= 0 ? '+' : ''}${(value * 100).toFixed(2)}%${
                hasNotes ? ` · ${t('day.calendar.hasNotes')}` : ''
              }`}
              onClick={() => onSelect(index)}
            >
              {cell.day}
              {hasNotes ? <i className="nd" /> : null}
            </button>
          )
        })}
      </div>
      <div className="cal-foot">
        <span>
          <i className="cal-swatch up" />
          {t('day.calendar.up')}
        </span>
        <span>
          <i className="cal-swatch dn" />
          {t('day.calendar.down')}
        </span>
        <span>
          <i className="cal-swatch note" />
          {t('day.calendar.note')}
        </span>
      </div>
    </div>
  )
}
