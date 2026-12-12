const numberFormatCache = new Map<string, Intl.NumberFormat>()

function numberFormat(locale: string, digits: number): Intl.NumberFormat {
  const key = `${locale}|${digits}`
  let formatter = numberFormatCache.get(key)
  if (!formatter) {
    formatter = new Intl.NumberFormat(locale, {
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
    })
    numberFormatCache.set(key, formatter)
  }
  return formatter
}

export function formatNumber(value: number, locale: string, digits = 0): string {
  return numberFormat(locale, digits).format(value)
}

export function formatPercent(
  value: number | null,
  locale: string,
  digits = 2,
  signed = true,
): string {
  if (value === null || !Number.isFinite(value)) return '—'
  const formatter = new Intl.NumberFormat(locale, {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
    signDisplay: signed ? 'exceptZero' : 'auto',
  })
  return `${formatter.format(value)}%`
}

export function formatPrice(value: number, locale: string, precision = 6): string {
  return new Intl.NumberFormat(locale, {
    minimumFractionDigits: 0,
    maximumFractionDigits: precision,
  }).format(value)
}

export function formatUtcTime(value: string, locale: string): string {
  if (!value) return '—'
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return value
  const parts = new Intl.DateTimeFormat(locale, {
    timeZone: 'UTC',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).format(parsed)
  return `${parts}Z`
}

export function formatRatio(value: number | null, digits = 2): string {
  return value === null || !Number.isFinite(value) ? '—' : value.toFixed(digits)
}

export function formatBars(value: number | null): string {
  return value === null || !Number.isFinite(value) ? '—' : String(Math.round(value))
}

export function formatVersionHash(hash: string, length = 12): string {
  return hash ? hash.slice(0, length) : '—'
}

export function humanizeParamName(name: string): string {
  const text = name.replace(/[_-]+/g, ' ').trim().replace(/\s+/g, ' ')
  if (!text) return name
  return text.charAt(0).toUpperCase() + text.slice(1)
}

export function formatSignedNumber(value: number, locale: string, digits = 2): string {
  const formatter = new Intl.NumberFormat(locale, {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
    signDisplay: 'exceptZero',
  })
  return formatter.format(value)
}
