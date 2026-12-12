import type { ProviderCheckRecord, ProviderSpec } from './providerForms'
import type { TranslationKey } from '@/i18n/translations'

export interface QuoteProviderMeta {
  readonly channel: TranslationKey
  readonly target: string
  readonly okDetail: TranslationKey
}

const QUOTE_PROVIDER_ORDER: readonly string[] = [
  'finam',
  't-invest',
  'hyperliquid',
  'bybit',
  'tradingview',
]

const META: Readonly<Record<string, QuoteProviderMeta>> = {
  finam: {
    channel: 'set.pr.channel.finam',
    target: 'api.finam.ru/v1/sessions',
    okDetail: 'set.pr.detail.finam',
  },
  't-invest': {
    channel: 'set.pr.channel.t-invest',
    target: 'invest-public-api.tbank.ru/rest',
    okDetail: 'set.pr.detail.t-invest',
  },
  hyperliquid: {
    channel: 'set.pr.channel.hyperliquid',
    target: 'api.hyperliquid.xyz/info',
    okDetail: 'set.pr.detail.hyperliquid',
  },
  bybit: {
    channel: 'set.pr.channel.bybit',
    target: 'api.bybit.com/v5/market/kline',
    okDetail: 'set.pr.detail.bybit',
  },
  tradingview: {
    channel: 'set.pr.channel.tradingview',
    target: 'data.tradingview.com/socket.io/websocket',
    okDetail: 'set.pr.detail.tradingview',
  },
}

export function quoteProviderMeta(code: string): QuoteProviderMeta | null {
  return META[code] ?? null
}

export function sortQuoteProviders(specs: readonly ProviderSpec[]): ProviderSpec[] {
  const rank = (code: string) => {
    const index = QUOTE_PROVIDER_ORDER.indexOf(code)
    return index === -1 ? QUOTE_PROVIDER_ORDER.length : index
  }
  return [...specs].sort((a, b) => rank(a.code) - rank(b.code) || a.name.localeCompare(b.name))
}

type NounForms = readonly [string, string, string]

const COUNT_NOUNS: Readonly<Record<string, Readonly<Record<string, NounForms>>>> = {
  finam: {
    ru: ['тикер', 'тикера', 'тикеров'],
    en: ['instrument', 'instruments', 'instruments'],
    zh: ['个标的', '个标的', '个标的'],
  },
  hyperliquid: {
    ru: ['перп', 'перпа', 'перпов'],
    en: ['perp', 'perps', 'perps'],
    zh: ['个合约', '个合约', '个合约'],
  },
  bybit: {
    ru: ['перп', 'перпа', 'перпов'],
    en: ['perp', 'perps', 'perps'],
    zh: ['个合约', '个合约', '个合约'],
  },
}

export function countNoun(code: string, count: number, locale: string): string | null {
  const forms = COUNT_NOUNS[code]?.[locale] ?? COUNT_NOUNS[code]?.en
  if (!forms) return null
  const rest = Math.abs(count) % 100
  const last = rest % 10
  if (rest > 10 && rest < 20) return forms[2]
  if (last === 1) return forms[0]
  if (last >= 2 && last <= 4) return forms[1]
  return forms[2]
}

export function quoteCountText(code: string, count: number, locale: string): string | null {
  const noun = countNoun(code, count, locale)
  if (!noun) return null
  const formatted = new Intl.NumberFormat(locale).format(count)
  return `${formatted} ${noun}`
}

export type QuoteProbeStatus = 'idle' | 'no-token' | 'testing' | 'ok' | 'error'

export function quoteProbeStatus(options: {
  readonly testing: boolean
  readonly tokenRequired: boolean
  readonly hasToken: boolean
  readonly lastCheck: ProviderCheckRecord | null
}): QuoteProbeStatus {
  if (options.testing) return 'testing'
  if (options.tokenRequired && !options.hasToken) return 'no-token'
  if (options.lastCheck) return options.lastCheck.ok ? 'ok' : 'error'
  return 'idle'
}

export function checkAgoText(checkedAt: string | null, locale: string): string {
  if (!checkedAt) return '—'
  const at = Date.parse(checkedAt)
  if (!Number.isFinite(at)) return '—'
  const diff = Math.max(0, Math.floor((Date.now() - at) / 1000))
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
  if (diff < 45) return rtf.format(0, 'second')
  if (diff < 3600) return rtf.format(-Math.floor(diff / 60), 'minute')
  if (diff < 86400) return rtf.format(-Math.floor(diff / 3600), 'hour')
  return rtf.format(-Math.floor(diff / 86400), 'day')
}
