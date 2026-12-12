export type ProviderFieldOption = {
  readonly value: string
  readonly labelKey: string | null
}

interface ProviderFieldBase {
  readonly key: string
  readonly required: boolean
  readonly labelKey: string
  readonly placeholder: string | null
}

export type ProviderField =
  | (ProviderFieldBase & { readonly kind: 'secret' })
  | (ProviderFieldBase & { readonly kind: 'text' })
  | (ProviderFieldBase & { readonly kind: 'select'; readonly options: readonly ProviderFieldOption[] })

export interface ProviderSpec {
  readonly code: string
  readonly name: string
  readonly quoteProbeSupported: boolean
  readonly tradingAuthSupported: boolean
  readonly serviceConnectionRequired: boolean
  readonly fields: readonly ProviderField[]
  readonly instrumentExchanges: readonly string[]
  readonly quoteLoad: boolean
  readonly instrumentsCount: number
  readonly lastCheck: ProviderCheckRecord | null
}

export interface ProviderCheckRecord {
  readonly ok: boolean
  readonly latencyMs: number | null
  readonly checkedAt: string | null
  readonly summary: string | null
  readonly error: string | null
}

export interface ProviderSecretState {
  readonly fieldKey: string
  readonly hasValue: boolean
  readonly updatedAt: string | null
}

export interface ProviderConnection {
  readonly id: string
  readonly provider: string
  readonly owner: string | null
  readonly label: string
  readonly isActive: boolean
  readonly settings: Readonly<Record<string, string>>
  readonly secrets: readonly ProviderSecretState[]
  readonly createdAt: string | null
  readonly updatedAt: string | null
}

export interface ProviderSettingsResponse {
  readonly providers: readonly ProviderSpec[]
  readonly connections: readonly ProviderConnection[]
}

export interface ProviderAccount {
  readonly id: string
  readonly provider: string
  readonly connectionId: string
  readonly owner: string | null
  readonly externalAccountId: string
  readonly label: string
  readonly currency: string
  readonly isActive: boolean
  readonly riskPct: number
  readonly maxDailyLossPct: number | null
  readonly maxPositions: number | null
}

export interface DiscoveredAccount {
  readonly externalAccountId: string
  readonly label: string
  readonly currency: string
}

export interface ProviderTestResult {
  readonly ok: boolean
  readonly latencyMs: number | null
  readonly checkedAt: string | null
  readonly summary: string | null
  readonly error: string | null
  readonly accounts: readonly DiscoveredAccount[]
}

export interface ProviderDraft {
  readonly label: string
  readonly settings: Readonly<Record<string, string>>
  readonly secrets: Readonly<Record<string, string>>
}

export interface SaveConnectionPayload {
  readonly id?: string
  readonly provider: string
  readonly label: string
  readonly is_service: boolean
  readonly settings: Record<string, string>
  readonly secrets: Record<string, string>
}

export type TestConnectionPayload =
  | { readonly id: string }
  | {
      readonly provider: string
      readonly settings: Record<string, string>
      readonly secrets: Record<string, string>
    }
  | {
      readonly provider_code: string
      readonly secrets?: Record<string, string>
    }

export interface CreateAccountPayload {
  readonly connection_id: string
  readonly external_account_id: string
  readonly label: string
  readonly currency: string
}

export interface UpdateAccountPayload {
  readonly id: string
  readonly risk_pct?: number
  readonly max_daily_loss_pct?: number | null
  readonly max_positions?: number | null
}

/** Backend default risk for a freshly created account. */
const DEFAULT_RISK_PCT = 1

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
  return typeof value === 'number' && Number.isFinite(value)
    ? Math.max(0, Math.trunc(value))
    : 0
}

function items(value: unknown): readonly unknown[] {
  return Array.isArray(value) ? value : []
}

function stringList(raw: unknown): string[] {
  return items(raw).reduce<string[]>((acc, item) => {
    const value = text(item)
    if (value) acc.push(value)
    return acc
  }, [])
}

function collect<T>(raw: unknown, parse: (item: unknown) => T | null): T[] {
  return items(raw).reduce<T[]>((acc, item) => {
    const parsed = parse(item)
    if (parsed) acc.push(parsed)
    return acc
  }, [])
}

function plainSettings(raw: unknown): Record<string, string> {
  if (!isRecord(raw)) return {}
  const result: Record<string, string> = {}
  for (const [key, value] of Object.entries(raw)) {
    if (typeof value === 'string') result[key] = value
    else if (typeof value === 'number' || typeof value === 'boolean') result[key] = String(value)
  }
  return result
}

function parseOption(raw: unknown): ProviderFieldOption | null {
  const value = text(raw)
  if (value) return { value, labelKey: null }
  if (!isRecord(raw)) return null
  const optionValue = text(raw.value)
  if (!optionValue) return null
  return { value: optionValue, labelKey: text(raw.label_key) }
}

function parseField(raw: unknown): ProviderField | null {
  if (!isRecord(raw)) return null
  const key = text(raw.key)
  if (!key) return null
  const base = {
    key,
    required: flag(raw.required, false),
    labelKey: text(raw.label_key) ?? key,
    placeholder: text(raw.placeholder),
  }
  if (raw.kind === 'secret') return { ...base, kind: 'secret' }
  if (raw.kind === 'text') return { ...base, kind: 'text' }
  if (raw.kind === 'select') {
    return { ...base, kind: 'select', options: collect(raw.options, parseOption) }
  }
  return null
}

function parseCheckRecord(raw: unknown): ProviderCheckRecord | null {
  if (!isRecord(raw)) return null
  return {
    ok: flag(raw.ok, false),
    latencyMs: amount(raw.latency_ms),
    checkedAt: text(raw.checked_at),
    summary: text(raw.summary),
    error: text(raw.error),
  }
}

function parseSpec(raw: unknown): ProviderSpec | null {
  if (!isRecord(raw)) return null
  const code = text(raw.code)
  if (!code) return null
  return {
    code,
    name: text(raw.name) ?? code,
    quoteProbeSupported: flag(raw.quote_probe_supported, false),
    tradingAuthSupported: flag(raw.trading_auth_supported, false),
    serviceConnectionRequired: flag(raw.service_connection_required, true),
    fields: collect(raw.fields, parseField),
    instrumentExchanges: stringList(raw.instrument_exchanges),
    quoteLoad: flag(raw.quote_load, false),
    instrumentsCount: count(raw.instruments_count),
    lastCheck: parseCheckRecord(raw.last_check),
  }
}

function parseSecretState(raw: unknown): ProviderSecretState | null {
  if (!isRecord(raw)) return null
  const fieldKey = text(raw.field_key)
  if (!fieldKey) return null
  return {
    fieldKey,
    hasValue: flag(raw.has_value, false),
    updatedAt: text(raw.updated_at),
  }
}

function parseConnection(raw: unknown): ProviderConnection | null {
  if (!isRecord(raw)) return null
  const id = text(raw.id)
  const provider = text(raw.provider)
  if (!id || !provider) return null
  return {
    id,
    provider,
    owner: text(raw.owner),
    label: text(raw.label) ?? provider,
    isActive: flag(raw.is_active, true),
    settings: plainSettings(raw.settings),
    secrets: collect(raw.secrets, parseSecretState),
    createdAt: text(raw.created_at),
    updatedAt: text(raw.updated_at),
  }
}

function parseAccount(raw: unknown): ProviderAccount | null {
  if (!isRecord(raw)) return null
  const id = text(raw.id)
  const externalAccountId = text(raw.external_account_id)
  if (!id || !externalAccountId) return null
  return {
    id,
    provider: text(raw.provider) ?? '',
    connectionId: text(raw.connection_id) ?? '',
    owner: text(raw.owner),
    externalAccountId,
    label: text(raw.label) ?? externalAccountId,
    currency: text(raw.currency) ?? '',
    isActive: flag(raw.is_active, true),
    riskPct: amount(raw.risk_pct) ?? DEFAULT_RISK_PCT,
    maxDailyLossPct: amount(raw.max_daily_loss_pct),
    maxPositions: amount(raw.max_positions),
  }
}

function parseDiscoveredAccount(raw: unknown): DiscoveredAccount | null {
  if (!isRecord(raw)) return null
  const externalAccountId = text(raw.external_account_id)
  if (!externalAccountId) return null
  return {
    externalAccountId,
    label: text(raw.label) ?? externalAccountId,
    currency: text(raw.currency) ?? '',
  }
}

export function normalizeProviderSettings(raw: unknown): ProviderSettingsResponse {
  const source = isRecord(raw) ? raw : {}
  return {
    providers: collect(source.providers, parseSpec),
    connections: collect(source.connections, parseConnection),
  }
}

export function normalizeProviderConnection(raw: unknown): ProviderConnection | null {
  return parseConnection(raw)
}

export function normalizeProviderAccounts(raw: unknown): ProviderAccount[] {
  const source = isRecord(raw) ? raw : {}
  return collect(source.accounts, parseAccount)
}

export function normalizeProviderAccount(raw: unknown): ProviderAccount | null {
  return parseAccount(raw)
}

export function normalizeProviderTest(raw: unknown): ProviderTestResult {
  const source = isRecord(raw) ? raw : {}
  return {
    ok: flag(source.ok, false),
    latencyMs: amount(source.latency_ms),
    checkedAt: text(source.checked_at),
    summary: text(source.summary),
    error: text(source.error),
    accounts: collect(source.accounts, parseDiscoveredAccount),
  }
}

export function checkRecordFromTest(result: ProviderTestResult): ProviderCheckRecord {
  return {
    ok: result.ok,
    latencyMs: result.latencyMs,
    checkedAt: result.checkedAt,
    summary: result.summary,
    error: result.error,
  }
}

export function buildQuoteProbePayload(
  providerCode: string,
  draftToken: string,
): TestConnectionPayload {
  const token = draftToken.trim()
  return token === ''
    ? { provider_code: providerCode }
    : { provider_code: providerCode, secrets: { token } }
}

export function blankDraft(spec: ProviderSpec): ProviderDraft {
  return { label: spec.name, settings: {}, secrets: {} }
}

export function draftFromConnection(
  spec: ProviderSpec,
  connection: ProviderConnection,
): ProviderDraft {
  return { label: connection.label, settings: connection.settings, secrets: {} }
}

function fieldValue(field: ProviderField, draft: ProviderDraft): string {
  const source = field.kind === 'secret' ? draft.secrets : draft.settings
  return (source[field.key] ?? '').trim()
}

export function missingRequiredFields(
  spec: ProviderSpec,
  draft: ProviderDraft,
  savedSecrets: readonly ProviderSecretState[],
): ProviderField[] {
  return spec.fields.filter((field) => {
    if (!field.required) return false
    if (fieldValue(field, draft) !== '') return false
    if (field.kind !== 'secret') return true
    return !savedSecrets.some((secret) => secret.fieldKey === field.key && secret.hasValue)
  })
}

export function buildSavePayload(options: {
  spec: ProviderSpec
  connection: ProviderConnection | null
  draft: ProviderDraft
  isService?: boolean
}): SaveConnectionPayload {
  const { spec, connection, draft } = options
  const settings: Record<string, string> = {}
  const secrets: Record<string, string> = {}
  for (const field of spec.fields) {
    const value = fieldValue(field, draft)
    if (value === '') continue
    if (field.kind === 'secret') secrets[field.key] = value
    else settings[field.key] = value
  }
  const isService = connection !== null ? connection.owner === null : options.isService ?? false
  const payload = {
    provider: connection?.provider ?? spec.code,
    label: draft.label.trim() || connection?.label || spec.name,
    is_service: isService,
    settings,
    secrets,
  }
  return connection ? { ...payload, id: connection.id } : payload
}

export function buildTestPayload(options: {
  spec: ProviderSpec
  connection: ProviderConnection | null
  draft: ProviderDraft
}): TestConnectionPayload {
  const { spec, connection, draft } = options
  const settings: Record<string, string> = {}
  const secrets: Record<string, string> = {}
  for (const field of spec.fields) {
    const value = fieldValue(field, draft)
    if (value === '') continue
    if (field.kind === 'secret') secrets[field.key] = value
    else settings[field.key] = value
  }
  if (connection !== null && Object.keys(secrets).length === 0) return { id: connection.id }
  return { provider: connection?.provider ?? spec.code, settings, secrets }
}
