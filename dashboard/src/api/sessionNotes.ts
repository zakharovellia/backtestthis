import { apiClient } from './client'

export interface SessionNote {
  id: string
  note_date: string
  symbol?: string | null
  author: string
  note_text: string
  tags: string[]
  created_at: string
  updated_at: string
}

export interface SessionNoteFilters {
  date_from?: string
  date_to?: string
  symbol?: string
  author?: string
  tag?: string
}

export interface CreateSessionNoteInput {
  note_date: string
  symbol?: string | null
  author: string
  note_text: string
  tags?: string[]
}

export interface UpdateSessionNoteInput {
  id: string
  note_text?: string
  tags?: string[]
}

export async function fetchSessionNotes(
  filters: SessionNoteFilters = {},
): Promise<SessionNote[]> {
  const { data } = await apiClient.get<{ notes?: SessionNote[] }>(
    '/api/FetchSessionNotes',
    { params: filters },
  )
  return Array.isArray(data?.notes) ? data.notes : []
}

export async function createSessionNote(
  input: CreateSessionNoteInput,
): Promise<SessionNote> {
  const { data } = await apiClient.post<SessionNote>('/api/CreateSessionNote', input)
  return data
}

export async function updateSessionNote(
  input: UpdateSessionNoteInput,
): Promise<SessionNote> {
  const { data } = await apiClient.put<SessionNote>('/api/UpdateSessionNote', input)
  return data
}

export async function deleteSessionNote(id: string): Promise<void> {
  await apiClient.post('/api/DeleteSessionNote', { id })
}
