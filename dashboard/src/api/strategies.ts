import { apiClient } from './client'

export interface Strategy {
  id: string
  name: string
  description: string
  classname: string | null
  owner: string | null
  is_public: boolean
  active_version_hash: string | null
  islivetradingon: boolean
  isexecutionon: boolean
  isactive: boolean
  generation_status?: string | null
  generation_task_id?: string | null
}

export interface ParamSchemaItem {
  name: string
  label: string | null
  kind: string
  defaultValue: unknown
  min: number | null
  max: number | null
  step: number | null
  options: unknown[]
}

export interface StrategyIndicator {
  alias: string
  indicatorKind: string
  indicator: string
  name: string
  params: Record<string, unknown>
  paramsSchema: ParamSchemaItem[]
  ordinal: number
}

export interface StrategyVersionSummary {
  versionHash: string
  strategyId: string | null
  createdAt: string
  isActive: boolean
}

export interface StrategyVersion {
  versionHash: string
  strategyId: string | null
  source: string | null
  language: string
  warmupBars: number
  strategySchema: ParamSchemaItem[]
  indicators: StrategyIndicator[]
  createdAt: string
  isActive: boolean
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function optionalText(value: unknown): string | null {
  return typeof value === 'string' && value !== '' ? value : null
}

function numberValue(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) return value
  if (typeof value === 'string' && value.trim() !== '') {
    const parsed = Number(value)
    return Number.isFinite(parsed) ? parsed : null
  }
  return null
}

function parseParamSchemaItem(raw: unknown): ParamSchemaItem | null {
  if (!isRecord(raw)) return null
  const name = text(raw.name)
  if (!name) return null
  return {
    name,
    label: optionalText(raw.label),
    kind: text(raw.type) || text(raw.kind) || 'number',
    defaultValue: raw.default ?? raw.value ?? null,
    min: numberValue(raw.min),
    max: numberValue(raw.max),
    step: numberValue(raw.step),
    options: Array.isArray(raw.options) ? raw.options : [],
  }
}

function parseParamSchema(raw: unknown): ParamSchemaItem[] {
  return Array.isArray(raw)
    ? raw.map((item) => parseParamSchemaItem(item)).filter((item): item is ParamSchemaItem => item !== null)
    : []
}

function parseParams(raw: unknown): Record<string, unknown> {
  return isRecord(raw) ? { ...raw } : {}
}

function parseIndicator(raw: unknown): StrategyIndicator | null {
  if (!isRecord(raw)) return null
  const alias = text(raw.alias)
  if (!alias) return null
  return {
    alias,
    indicatorKind: text(raw.indicator_kind) || 'system',
    indicator: text(raw.indicator),
    name: text(raw.name) || text(raw.indicator) || alias,
    params: parseParams(raw.params),
    paramsSchema: parseParamSchema(raw.params_schema),
    ordinal: numberValue(raw.ordinal) ?? 0,
  }
}

export function parseStrategyIndicators(raw: unknown): StrategyIndicator[] {
  const list = isRecord(raw) && Array.isArray(raw.indicators) ? raw.indicators : Array.isArray(raw) ? raw : []
  return list
    .map((item) => parseIndicator(item))
    .filter((item): item is StrategyIndicator => item !== null)
}

export function parseStrategyVersionSummary(raw: unknown): StrategyVersionSummary | null {
  if (!isRecord(raw)) return null
  const versionHash = text(raw.version_hash)
  if (!versionHash) return null
  return {
    versionHash,
    strategyId: optionalText(raw.strategy_id),
    createdAt: text(raw.created_at),
    isActive: raw.is_active === true,
  }
}

export function parseStrategyVersion(raw: unknown): StrategyVersion | null {
  if (!isRecord(raw)) return null
  const versionHash = text(raw.version_hash)
  if (!versionHash) return null
  const schema = isRecord(raw.params_schema) ? raw.params_schema : {}
  return {
    versionHash,
    strategyId: optionalText(raw.strategy_id),
    source: optionalText(raw.source),
    language: text(raw.language) || 'luau',
    warmupBars: numberValue(raw.warmup_bars) ?? 0,
    strategySchema: parseParamSchema(schema.strategy),
    indicators: parseStrategyIndicators(raw.indicators ?? schema.indicators),
    createdAt: text(raw.created_at),
    isActive: raw.is_active === true,
  }
}

export async function fetchStrategies(): Promise<Strategy[]> {
  const { data } = await apiClient.get<unknown>('/api/FetchStrategies')
  const list = isRecord(data) && Array.isArray(data.strategies) ? data.strategies : []
  return list
    .map((item) => parseStrategy(item))
    .filter((item): item is Strategy => item !== null)
}

export async function fetchStrategyVersions(strategyId: string): Promise<StrategyVersionSummary[]> {
  const { data } = await apiClient.get<unknown>('/api/FetchStrategyVersions', {
    params: { strategy_id: strategyId },
  })
  const list = isRecord(data) && Array.isArray(data.versions) ? data.versions : []
  return list
    .map((item) => parseStrategyVersionSummary(item))
    .filter((item): item is StrategyVersionSummary => item !== null)
}

export async function fetchStrategyVersion(versionHash: string): Promise<StrategyVersion | null> {
  const { data } = await apiClient.get<unknown>('/api/FetchStrategyVersion', {
    params: { version_hash: versionHash },
  })
  return parseStrategyVersion(data)
}

export async function fetchStrategyIndicators(versionHash: string): Promise<StrategyIndicator[]> {
  const { data } = await apiClient.get<unknown>('/api/FetchStrategyIndicators', {
    params: { version_hash: versionHash },
  })
  return parseStrategyIndicators(data)
}

export interface CreateStrategyPayload {
  name: string
  description?: string
  isPublic?: boolean
  initialVersion: {
    source: string
    strategyParamsSchema?: ParamSchemaItem[]
    indicators?: Array<{
      alias: string
      indicator: string
      params: Record<string, unknown>
      ordinal?: number
    }>
    warmupBars?: number
  }
}

export interface CreateStrategyVersionPayload {
  strategyId: string
  source: string
  strategyParamsSchema?: ParamSchemaItem[]
  indicators?: Array<{
    alias: string
    indicator: string
    params: Record<string, unknown>
    ordinal?: number
  }>
  warmupBars?: number
  activate?: boolean
  name?: string
  description?: string
}

export interface UpdateStrategyPayload {
  id: string
  name?: string
  description?: string
  is_public?: boolean
}

export function parseStrategy(raw: unknown): Strategy | null {
  if (!isRecord(raw)) return null
  const id = text(raw.id)
  if (!id) return null
  return {
    id,
    name: text(raw.name),
    description: text(raw.description),
    classname: optionalText(raw.classname),
    owner: optionalText(raw.owner),
    is_public: raw.is_public === true,
    active_version_hash: optionalText(raw.active_version_hash),
    islivetradingon: raw.islivetradingon === true,
    isexecutionon: raw.isexecutionon === true,
    isactive: raw.isactive !== false,
    generation_status: optionalText(raw.generation_status),
    generation_task_id: optionalText(raw.generation_task_id),
  }
}

function serializeParamSchemaItem(item: ParamSchemaItem): Record<string, unknown> {
  const out: Record<string, unknown> = {
    name: item.name,
    type: item.kind,
    default: item.defaultValue,
  }
  if (item.label !== null) out.label = item.label
  if (item.min !== null) out.min = item.min
  if (item.max !== null) out.max = item.max
  if (item.step !== null) out.step = item.step
  if (item.options.length > 0) out.options = item.options
  return out
}

export async function createStrategy(payload: CreateStrategyPayload): Promise<Strategy | null> {
  const version: Record<string, unknown> = {
    source: payload.initialVersion.source,
    warmup_bars: payload.initialVersion.warmupBars ?? 0,
  }
  if (payload.initialVersion.strategyParamsSchema) {
    version.strategy_params_schema =
      payload.initialVersion.strategyParamsSchema.map(serializeParamSchemaItem)
  }
  if (payload.initialVersion.indicators) version.indicators = payload.initialVersion.indicators
  const body: Record<string, unknown> = { name: payload.name, initial_version: version }
  if (payload.description) body.description = payload.description
  if (payload.isPublic !== undefined) body.is_public = payload.isPublic
  const { data } = await apiClient.post<unknown>('/api/CreateStrategy', body)
  return parseStrategy(data)
}

export async function createStrategyVersion(
  payload: CreateStrategyVersionPayload,
): Promise<StrategyVersion | null> {
  const body: Record<string, unknown> = {
    strategy_id: payload.strategyId,
    source: payload.source,
  }
  if (payload.warmupBars !== undefined) body.warmup_bars = payload.warmupBars
  if (payload.activate !== undefined) body.activate = payload.activate
  if (payload.name !== undefined) body.name = payload.name
  if (payload.description !== undefined) body.description = payload.description
  if (payload.strategyParamsSchema) {
    body.strategy_params_schema =
      payload.strategyParamsSchema.map(serializeParamSchemaItem)
  }
  if (payload.indicators) body.indicators = payload.indicators
  const { data } = await apiClient.post<unknown>('/api/CreateStrategyVersion', body)
  return parseStrategyVersion(data)
}

export async function activateStrategyVersion(
  strategyId: string,
  versionHash: string,
): Promise<Strategy | null> {
  const { data } = await apiClient.post<unknown>('/api/ActivateStrategyVersion', {
    strategy_id: strategyId,
    version_hash: versionHash,
  })
  return parseStrategy(data)
}

export async function updateStrategy(payload: UpdateStrategyPayload): Promise<Strategy | null> {
  const { data } = await apiClient.put<unknown>('/api/UpdateStrategy', payload)
  return parseStrategy(data)
}

export async function deleteStrategy(id: string): Promise<void> {
  await apiClient.post('/api/DeleteStrategy', { id })
}

export interface StrategyDraft {
  name: string
  description: string
  source: string | null
  warmupBars: number
  strategySchema: ParamSchemaItem[]
  indicators: StrategyIndicator[]
  smokeSummary: unknown
  strategyId: string | null
  versionHash: string | null
}

export interface StrategyGenerationError {
  kind: string
  detail: string
  attemptsLog: unknown
}

export interface StrategyGeneration {
  taskId: string
  status: string
  attempt: number
  maxAttempts: number
  draft: StrategyDraft | null
  error: StrategyGenerationError | null
  createdAt: string
  expiresAt: string
}

export interface GenerateStrategyPayload {
  prompt: string
  strategyId?: string
  baseVersionHash?: string
  symbol?: string
}

export interface GenerateStrategyResult {
  taskId: string
  status: string
  expiresAt: string
}

function parseDraft(raw: unknown): StrategyDraft | null {
  if (!isRecord(raw)) return null
  return {
    name: text(raw.name),
    description: text(raw.description),
    source: optionalText(raw.source),
    warmupBars: numberValue(raw.warmup_bars) ?? 0,
    strategySchema: parseParamSchema(raw.strategy_params_schema ?? raw.params_schema),
    indicators: parseStrategyIndicators(raw.indicators),
    smokeSummary: raw.smoke_summary ?? null,
    strategyId: optionalText(raw.strategy_id),
    versionHash: optionalText(raw.version_hash),
  }
}

function parseGenerationError(raw: unknown): StrategyGenerationError | null {
  if (!isRecord(raw)) return null
  const kind = text(raw.kind)
  const detail = text(raw.detail)
  if (!kind && !detail) return null
  return { kind, detail: detail || kind, attemptsLog: raw.attempts_log ?? null }
}

export function parseStrategyGeneration(raw: unknown): StrategyGeneration | null {
  if (!isRecord(raw)) return null
  const taskId = text(raw.task_id)
  if (!taskId) return null
  return {
    taskId,
    status: text(raw.status),
    attempt: numberValue(raw.attempt) ?? 0,
    maxAttempts: numberValue(raw.max_attempts) ?? 0,
    draft: parseDraft(raw.draft),
    error: parseGenerationError(raw.error),
    createdAt: text(raw.created_at),
    expiresAt: text(raw.expires_at),
  }
}

export async function generateStrategy(
  payload: GenerateStrategyPayload,
): Promise<GenerateStrategyResult | null> {
  const body: Record<string, unknown> = { prompt: payload.prompt }
  if (payload.strategyId) body.strategy_id = payload.strategyId
  if (payload.baseVersionHash) body.base_version_hash = payload.baseVersionHash
  if (payload.symbol) body.symbol = payload.symbol
  const { data } = await apiClient.post<unknown>('/api/GenerateStrategy', body)
  if (!isRecord(data)) return null
  const taskId = text(data.task_id)
  if (!taskId) return null
  return { taskId, status: text(data.status), expiresAt: text(data.expires_at) }
}

export async function fetchStrategyGeneration(taskId: string): Promise<StrategyGeneration | null> {
  const { data } = await apiClient.get<unknown>('/api/FetchStrategyGeneration', {
    params: { task_id: taskId },
  })
  return parseStrategyGeneration(data)
}

export async function cancelStrategyGeneration(taskId: string): Promise<void> {
  await apiClient.post('/api/CancelStrategyGeneration', { task_id: taskId })
}

export async function deleteStrategyGeneration(taskId: string): Promise<void> {
  await apiClient.post('/api/DeleteStrategyGeneration', { task_id: taskId })
}
