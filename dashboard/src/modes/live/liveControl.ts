// Live-режим: разбор карточки счёта из FetchLiveState. Логика вынесена из
// компонента, чтобы её проверяли тесты без DOM.
import { formatNumber, formatSignedNumber } from '@/modes/backtest/backtestFormat'

export interface LiveAccountSummary {
  accountId: string
  provider: string
  label: string
  currency: string
  equity: number | null
  dayPnl: number | null
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function numberValue(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && value.trim() !== '') {
    const parsed = Number(value)
    return Number.isFinite(parsed) ? parsed : null
  }
  return null
}

/**
 * Читает `account` из FetchLiveState: это account.Summary, который live-service
 * отдаёт заранее сериализованным, либо null, когда у пользователя нет счёта.
 * Битое или пустое значение даёт null, чтобы карточки Equity и Day PnL
 * показывали прочерк, а не NaN.
 */
export function parseLiveAccount(raw: unknown): LiveAccountSummary | null {
  if (!isRecord(raw)) return null
  const accountId = text(raw.account_id)
  const provider = text(raw.provider)
  if (!accountId && !provider) return null
  return {
    accountId,
    provider,
    label: text(raw.label) || provider || accountId,
    currency: text(raw.currency),
    equity: numberValue(raw.equity),
    dayPnl: numberValue(raw.day_pnl),
  }
}

function withCurrency(value: number, locale: string, currency: string, digits: number, signed: boolean): string {
  const text = signed
    ? formatSignedNumber(value, locale, digits)
    : formatNumber(value, locale, digits)
  return currency ? `${text} ${currency}` : text
}

/** Деньги карточки счёта: прочерк при отсутствии значения. */
export function formatMoney(
  value: number | null,
  locale: string,
  currency: string,
  digits = 2,
): string {
  if (value === null || !Number.isFinite(value)) return '—'
  return withCurrency(value, locale, currency, digits, false)
}

/** Деньги со знаком: так Day PnL показывает направление результата. */
export function formatSignedMoney(
  value: number | null,
  locale: string,
  currency: string,
  digits = 2,
): string {
  if (value === null || !Number.isFinite(value)) return '—'
  return withCurrency(value, locale, currency, digits, true)
}
