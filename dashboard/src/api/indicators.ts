import { apiClient } from './client'

export type IndicatorKind = 'system' | 'user'

export type IndicatorOutputType = 'line' | 'histogram' | 'band' | 'composite' | 'segments'

export type IndicatorScale = 'price' | 'separate'

export type IndicatorParameterType = 'int' | 'float' | 'enum' | 'source'

export interface IndicatorOutput {
  key: string
  name: string
}

export interface IndicatorParameter {
  name: string
  type: IndicatorParameterType
  default: unknown
  min?: number
  max?: number
  enum?: string[]
}

export interface IndicatorDefinition {
  code: string
  kind: IndicatorKind
  name: string
  description: string
  output_type: IndicatorOutputType
  scale: IndicatorScale
  outputs: IndicatorOutput[]
  parameters: IndicatorParameter[]
  min_bars: number
  is_published: boolean
  version: string | null
}

export interface IndicatorSelectionRequest {
  instance_id: string
  code: string
  params: Record<string, unknown>
}

export interface IndicatorSeriesRequest {
  symbol: string
  exchange?: string
  interval: string
  date_from: string
  date_to: string
  indicators: IndicatorSelectionRequest[]
}

export interface IndicatorSeriesPoint {
  datetime: string
  values: Record<string, number | null>
}

export interface IndicatorSeriesSegmentPoint {
  time: string
  price: number
}

export interface IndicatorSeriesSegment {
  ordinal: number
  side: string
  status: string
  armed_at: string
  ended_at: string
  p1: IndicatorSeriesSegmentPoint
  n1: IndicatorSeriesSegmentPoint
  p2: IndicatorSeriesSegmentPoint
  n2: IndicatorSeriesSegmentPoint
  wave_end_price: number | null
  neck_end_price: number | null
  trigger_price: number | null
  invalidation_reason: string | null
}

export interface IndicatorDrawing {
  id?: string
  kind: string
  t1_ms: number
  p1: number
  t2_ms: number
  p2: number
  color?: string
  label?: string
  style?: string
}

export interface IndicatorSeriesResult {
  instance_id: string
  code: string
  kind: IndicatorKind
  output_type: IndicatorOutputType
  scale: IndicatorScale
  outputs: string[]
  params: Record<string, unknown>
  points: IndicatorSeriesPoint[]
  segments?: IndicatorSeriesSegment[]
  drawings?: IndicatorDrawing[]
}

export interface IndicatorSeriesResponse {
  symbol: string
  exchange: string | null
  interval: string
  indicators: IndicatorSeriesResult[]
  warnings: string[]
  cached: boolean
  computed_at: string
}

interface DefinitionsResponse {
  indicators: IndicatorDefinition[]
}

export async function fetchIndicatorDefinitions(
  includeUser = true,
): Promise<IndicatorDefinition[]> {
  const { data } = await apiClient.get<DefinitionsResponse>('/api/FetchIndicatorDefinitions', {
    params: { include_user: includeUser },
  })
  const list = data?.indicators
  if (!Array.isArray(list)) return []
  return list
    .filter((entry) => entry && typeof entry.code === 'string')
    .map((entry) => ({
      ...entry,
      outputs: Array.isArray(entry.outputs) ? entry.outputs : [],
      parameters: Array.isArray(entry.parameters) ? entry.parameters : [],
    }))
}

export async function fetchIndicatorSeries(
  request: IndicatorSeriesRequest,
): Promise<IndicatorSeriesResponse> {
  const { data } = await apiClient.post<IndicatorSeriesResponse>(
    '/api/FetchIndicatorSeries',
    request,
  )
  return {
    ...data,
    indicators: Array.isArray(data?.indicators) ? data.indicators : [],
  }
}
