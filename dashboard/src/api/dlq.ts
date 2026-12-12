import { apiClient } from './client'

export type DlqMessageState = 'new' | 'requeued' | 'archived'

export type DlqStateFilter = 'all' | 'new' | 'requeued' | 'archived'

export interface DlqMessageSummary {
  id: number
  collected_at: string
  dead_at: string | null
  dlq: string
  source_queue: string
  exchange: string | null
  routing_key: string | null
  content_type: string | null
  app_id: string | null
  message_id: string | null
  error: string | null
  reason: string | null
  deaths: number
  payload_bytes: number
  payload_preview: string
  message_kind: string | null
  state: DlqMessageState
  requeued_at: string | null
  requeue_error: string | null
  archived_at: string | null
}

export interface DlqMessageDetail extends Omit<DlqMessageSummary, 'payload_preview'> {
  payload: string
  headers: Record<string, unknown>
}

export interface DlqCounts {
  new: number
  requeued: number
  archived: number
}

export interface DlqRoute {
  dlq: string
  source_queue: string
  new_count: number
}

export interface DlqListResponse {
  messages: DlqMessageSummary[]
  has_more: boolean
  counts: DlqCounts
  routes: DlqRoute[]
  retention_days: number
}

export interface DlqListState {
  messages: DlqMessageSummary[]
  has_more: boolean
  counts: DlqCounts
  routes: DlqRoute[]
  retention_days: number
}

export async function fetchDlqMessages(params: {
  state: DlqStateFilter
  dlq: string | null
  beforeId?: number | null
}): Promise<DlqListResponse> {
  const { data } = await apiClient.get<DlqListResponse>('/api/FetchDlqMessages', {
    params: {
      state: params.state,
      dlq: params.dlq ?? undefined,
      before_id: params.beforeId ?? undefined,
    },
  })
  return data
}

export async function fetchDlqMessage(id: number): Promise<DlqMessageDetail> {
  const { data } = await apiClient.get<DlqMessageDetail>('/api/FetchDlqMessage', {
    params: { id },
  })
  return data
}

export async function archiveDlqMessage(id: number): Promise<DlqMessageSummary> {
  const { data } = await apiClient.post<DlqMessageSummary>('/api/ArchiveDlqMessage', { id })
  return data
}

export async function requeueDlqMessage(id: number): Promise<DlqMessageSummary> {
  const { data } = await apiClient.post<DlqMessageSummary>('/api/RequeueDlqMessage', { id })
  return data
}

export function mergeDlqPage(
  current: DlqListState | null,
  page: DlqListResponse,
): DlqListState {
  const seen = new Set<number>()
  const messages: DlqMessageSummary[] = []
  for (const message of [...(current?.messages ?? []), ...page.messages]) {
    if (seen.has(message.id)) continue
    seen.add(message.id)
    messages.push(message)
  }
  return {
    messages,
    has_more: page.has_more,
    counts: page.counts,
    routes: page.routes,
    retention_days: page.retention_days,
  }
}

export function formatDlqBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '—'
  if (bytes < 1024) return `${bytes} B`
  const units = ['KB', 'MB', 'GB']
  let value = bytes
  let index = -1
  do {
    value /= 1024
    index += 1
  } while (value >= 1024 && index < units.length - 1)
  const text = value >= 100 ? String(Math.round(value)) : value.toFixed(1)
  return `${text} ${units[index]}`
}

export function dlqReason(
  message: Pick<DlqMessageSummary, 'error' | 'reason'>,
): string {
  return (message.error ?? '').trim() || (message.reason ?? '').trim()
}

export function dlqPayloadExcerpt(
  message: Pick<DlqMessageSummary, 'payload_preview'>,
): string {
  return message.payload_preview.replace(/\s+/g, ' ').trim()
}

export function prettyDlqPayload(payload: string): string {
  try {
    return JSON.stringify(JSON.parse(payload), null, 2)
  } catch {
    return payload
  }
}

export function sortDlqMessages(messages: DlqMessageSummary[]): DlqMessageSummary[] {
  const timeOf = (message: DlqMessageSummary): number => {
    const parsed = Date.parse(message.collected_at)
    return Number.isFinite(parsed) ? parsed : Number.NEGATIVE_INFINITY
  }
  return [...messages].sort((left, right) => {
    const leftTime = timeOf(left)
    const rightTime = timeOf(right)
    if (leftTime !== rightTime) return rightTime - leftTime
    return right.id - left.id
  })
}
