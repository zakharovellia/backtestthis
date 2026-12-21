import type { TemplateInstrument } from '@/components/templates/templateModel'

// Backend StartLiveStrategy / SetLiveStrategyInstruments cap (maxInstruments in
// backend/internal/backend/live/service.go).
export const MAX_LIVE_INSTRUMENTS = 20

// Набор инструментов live-стратегии: ключ — тикер (имена в каталоге уникальны,
// биржа уточняет его, когда инструмент пришёл из шаблона).
export type LiveSelection = Map<string, TemplateInstrument>

function keyOf(symbol: string): string {
  return symbol.trim().toUpperCase()
}

function toInstrument(symbol: string, exchange?: string): TemplateInstrument {
  return { symbol: symbol.trim(), exchange: (exchange ?? '').trim() }
}

export function selectionFromSymbols(symbols: string[]): LiveSelection {
  const selection: LiveSelection = new Map()
  for (const symbol of symbols) {
    const key = keyOf(symbol)
    if (!key || selection.has(key)) continue
    selection.set(key, toInstrument(symbol))
  }
  return selection
}

// Шаблон добавляется к выбору (по кнопке), а не заменяет его: так набираются
// наборы из нескольких шаблонов, а существующие привязки не теряются.
// Если инструмент уже есть в наборе без биржи, шаблон уточняет его биржу.
export function addTemplate(
  selection: LiveSelection,
  instruments: TemplateInstrument[],
  maxCount = MAX_LIVE_INSTRUMENTS,
): LiveSelection {
  const next = new Map(selection)
  for (const instrument of instruments) {
    const key = keyOf(instrument.symbol)
    if (!key) continue
    const existing = next.get(key)
    if (existing) {
      const exchange = (instrument.exchange ?? '').trim()
      if (!existing.exchange && exchange) {
        next.set(key, toInstrument(existing.symbol, exchange))
      }
      continue
    }
    if (next.size >= maxCount) continue
    next.set(key, toInstrument(instrument.symbol, instrument.exchange))
  }
  return next
}

export function addInstrument(
  selection: LiveSelection,
  instrument: TemplateInstrument,
  maxCount = MAX_LIVE_INSTRUMENTS,
): LiveSelection {
  const key = keyOf(instrument.symbol)
  if (!key || selection.has(key) || selection.size >= maxCount) return selection
  const next = new Map(selection)
  next.set(key, toInstrument(instrument.symbol, instrument.exchange))
  return next
}

export function toggleInstrument(
  selection: LiveSelection,
  instrument: TemplateInstrument,
  maxCount = MAX_LIVE_INSTRUMENTS,
): LiveSelection {
  const key = keyOf(instrument.symbol)
  if (!key) return selection
  const next = new Map(selection)
  if (next.has(key)) {
    next.delete(key)
    return next
  }
  if (next.size >= maxCount) return selection
  next.set(key, toInstrument(instrument.symbol, instrument.exchange))
  return next
}

export function selectionSymbols(selection: LiveSelection): string[] {
  return [...selection.values()].map((instrument) => instrument.symbol)
}

export function selectionPayload(
  selection: LiveSelection,
): Array<{ symbol: string; exchange?: string }> {
  return [...selection.values()].map((instrument) =>
    instrument.exchange
      ? { symbol: instrument.symbol, exchange: instrument.exchange }
      : { symbol: instrument.symbol },
  )
}

export function selectionPreview(
  selection: LiveSelection,
  limit: number,
): { shown: string[]; hidden: number } {
  const symbols = selectionSymbols(selection)
  return { shown: symbols.slice(0, limit), hidden: Math.max(0, symbols.length - limit) }
}
