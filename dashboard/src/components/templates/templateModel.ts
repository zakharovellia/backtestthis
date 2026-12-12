export interface TemplateInstrument {
  symbol: string
  exchange: string
}

export interface InstrumentTemplate {
  id: string
  name: string
  instruments: TemplateInstrument[]
  isSystem: boolean
  createdAt: string
  updatedAt: string
}

export const TEMPLATE_NAME_MAX = 60
export const TEMPLATE_INSTRUMENTS_MAX = 50

export type TemplateNameError = 'empty' | 'long' | 'duplicate'

export type InstrumentMode = 'single' | 'template'

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

export function instrumentKey(instrument: TemplateInstrument): string {
  return `${instrument.exchange}:${instrument.symbol}`
}

export function parseTemplateInstrument(raw: unknown): TemplateInstrument | null {
  if (!isRecord(raw)) return null
  const symbol = text(raw.symbol).trim()
  const exchange = text(raw.exchange).trim()
  if (!symbol || !exchange) return null
  return { symbol, exchange }
}

export function parseInstrumentList(raw: unknown): TemplateInstrument[] {
  const list = Array.isArray(raw) ? raw : []
  const seen = new Set<string>()
  const instruments: TemplateInstrument[] = []
  for (const item of list) {
    const instrument = parseTemplateInstrument(item)
    if (!instrument) continue
    const key = instrumentKey(instrument)
    if (seen.has(key)) continue
    seen.add(key)
    instruments.push(instrument)
  }
  return instruments
}

export function parseInstrumentTemplate(raw: unknown): InstrumentTemplate | null {
  if (!isRecord(raw)) return null
  const id = text(raw.id).trim()
  const name = text(raw.name).trim()
  if (!id || !name) return null
  return {
    id,
    name,
    instruments: parseInstrumentList(raw.instruments),
    isSystem: raw.is_system === true,
    createdAt: text(raw.created_at),
    updatedAt: text(raw.updated_at),
  }
}

export function parseInstrumentTemplates(payload: unknown): InstrumentTemplate[] {
  const list = isRecord(payload) && Array.isArray(payload.templates) ? payload.templates : []
  return list
    .map(parseInstrumentTemplate)
    .filter((item): item is InstrumentTemplate => item !== null)
}

export function templateNameError(name: string, taken: string[]): TemplateNameError | null {
  const value = name.trim()
  if (!value) return 'empty'
  if (value.length > TEMPLATE_NAME_MAX) return 'long'
  const needle = value.toLowerCase()
  if (taken.some((item) => item.trim().toLowerCase() === needle)) return 'duplicate'
  return null
}

export function addInstrument(
  list: TemplateInstrument[],
  instrument: TemplateInstrument,
): TemplateInstrument[] {
  const key = instrumentKey(instrument)
  if (list.some((item) => instrumentKey(item) === key)) return list
  if (list.length >= TEMPLATE_INSTRUMENTS_MAX) return list
  return [...list, instrument]
}

export function removeInstrument(
  list: TemplateInstrument[],
  instrument: TemplateInstrument,
): TemplateInstrument[] {
  const key = instrumentKey(instrument)
  return list.filter((item) => instrumentKey(item) !== key)
}

export interface RunInstrumentsSource {
  mode: InstrumentMode
  symbol: string
  exchange: string
  template: InstrumentTemplate | null
}

// Набор инструментов запуска: либо выбранный шаблон целиком, либо один инструмент.
export function runInstruments(source: RunInstrumentsSource): TemplateInstrument[] {
  if (source.mode === 'template') {
    return (source.template?.instruments ?? []).slice(0, TEMPLATE_INSTRUMENTS_MAX)
  }
  const symbol = source.symbol.trim()
  if (!symbol) return []
  return [{ symbol, exchange: source.exchange.trim() }]
}

export function instrumentPayload(
  list: TemplateInstrument[],
): Array<{ symbol: string; exchange?: string }> {
  return list.map((item) =>
    item.exchange ? { symbol: item.symbol, exchange: item.exchange } : { symbol: item.symbol },
  )
}
