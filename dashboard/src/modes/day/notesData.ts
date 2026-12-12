import type { SessionNote } from '@/api/sessionNotes'

export const TAG_PRESETS = [
  'Тренд',
  'Флэт',
  'Разворот',
  'Гэп',
  'Новости',
  'Высокая волатильность',
  'По плану',
  'Ошибка',
] as const

export const MAX_TAGS = 20
export const MAX_TAG_LENGTH = 64
export const JOURNAL_PAGE = 12

/** Debounce for the note editor: typing pauses, then the note is saved. */
export const AUTOSAVE_DELAY_MS = 800
export const NOTE_RATING_MAX = 5
export const NOTE_STORE_KEY = 'bt.day.noteStore'
export const NOTE_STORE_VERSION = 2

export type NoteRating = 0 | 1 | 2 | 3 | 4 | 5

/** Ratings keyed by session-note id, kept client-side next to the API record. */
export type NoteRatingMap = Record<string, NoteRating>

export interface NoteDraft {
  id: string | null
  text: string
  tags: string[]
  rating: NoteRating
}

export type RatedNote = SessionNote & { rating: NoteRating }

export interface NoteFilters {
  author: string
  tag: string
}

export function sortNotes(notes: SessionNote[]): SessionNote[] {
  return [...notes].sort((left, right) => {
    if (left.note_date !== right.note_date) return left.note_date < right.note_date ? 1 : -1
    if (left.created_at === right.created_at) return 0
    return left.created_at < right.created_at ? 1 : -1
  })
}

export function filterNotes(notes: SessionNote[], filters: NoteFilters): SessionNote[] {
  return notes.filter(
    (note) =>
      (!filters.author || note.author === filters.author) &&
      (!filters.tag || note.tags.includes(filters.tag)),
  )
}

function uniqueValues(values: Iterable<string>): string[] {
  const seen = new Set<string>()
  const result: string[] = []
  for (const value of values) {
    if (!value || seen.has(value)) continue
    seen.add(value)
    result.push(value)
  }
  return result
}

export function noteAuthors(notes: SessionNote[]): string[] {
  return uniqueValues(notes.map((note) => note.author)).sort()
}

export function noteTags(notes: SessionNote[]): string[] {
  return uniqueValues(notes.flatMap((note) => note.tags))
}

export function tagOptions(notes: SessionNote[], selected: string[]): string[] {
  return uniqueValues([...TAG_PRESETS, ...noteTags(notes), ...selected])
}

export function normalizeTag(value: string): string {
  return value.trim().replace(/\s+/g, ' ').slice(0, MAX_TAG_LENGTH)
}

export function toggleTag(selected: string[], tag: string): string[] {
  if (selected.includes(tag)) return selected.filter((value) => value !== tag)
  if (selected.length >= MAX_TAGS) return selected
  return [...selected, tag]
}

export function addTag(selected: string[], raw: string): string[] {
  const tag = normalizeTag(raw)
  if (!tag || selected.includes(tag) || selected.length >= MAX_TAGS) return selected
  return [...selected, tag]
}

export function noteDateSet(notes: SessionNote[]): Set<string> {
  return new Set(notes.map((note) => note.note_date))
}

export function normalizeRating(value: unknown): NoteRating {
  const numeric =
    typeof value === 'number'
      ? value
      : typeof value === 'string' && value.trim()
        ? Number(value)
        : Number.NaN
  if (!Number.isFinite(numeric)) return 0
  return Math.min(NOTE_RATING_MAX, Math.max(0, Math.round(numeric))) as NoteRating
}

/** Reads the rating carried by a note record; old records without one default to 0. */
export function noteRating(note: SessionNote): NoteRating {
  return normalizeRating((note as SessionNote & { rating?: unknown }).rating)
}

/** Merges API notes with the local rating cache, preferring the note record's own value. */
export function withNoteRatings(notes: SessionNote[], ratings: NoteRatingMap): RatedNote[] {
  return notes.map((note) => {
    const own = (note as SessionNote & { rating?: unknown }).rating
    return {
      ...note,
      rating: own === undefined || own === null ? ratings[note.id] ?? 0 : normalizeRating(own),
    }
  })
}

/**
 * Stable key for the autosave debounce: whitespace-only edits do not trigger a save,
 * while text, tag or rating changes do.
 */
export function draftSignature(draft: NoteDraft): string {
  return JSON.stringify([draft.id ?? '', draft.text.trim(), draft.tags, draft.rating])
}

export function hasDraftContent(draft: NoteDraft): boolean {
  return Boolean(draft.id || draft.text.trim() || draft.tags.length || draft.rating)
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function parseJson(value: string): unknown {
  try {
    return JSON.parse(value) as unknown
  } catch {
    return null
  }
}

const RESERVED_KEYS = new Set([
  '__proto__',
  'constructor',
  'prototype',
  'version',
  'ratings',
  'notes',
  'items',
  'rating',
])

/**
 * Reads the persisted rating map and upgrades older shapes:
 * - v2 `{ version, ratings: { id: n } }`
 * - v1 `{ notes: [{ id, rating }] }` or a bare `[{ id, rating }]`
 * - the legacy per-session record `{ rating, items: [{ id }] }`
 * - a bare `{ id: n }` map
 * Missing or invalid ratings become 0, so old notes load untouched.
 */
export function migrateNoteStore(raw: unknown): NoteRatingMap {
  const source = typeof raw === 'string' ? parseJson(raw) : raw
  const ratings: NoteRatingMap = {}
  const put = (id: unknown, value: unknown) => {
    if (typeof id !== 'string' || !id || RESERVED_KEYS.has(id)) return
    const rating = normalizeRating(value)
    if (rating > 0) ratings[id] = rating
    else delete ratings[id]
  }
  if (Array.isArray(source)) {
    for (const item of source) {
      if (isRecord(item)) put(item.id, item.rating)
    }
    return ratings
  }
  if (!isRecord(source)) return ratings
  if (isRecord(source.ratings)) {
    for (const [id, value] of Object.entries(source.ratings)) put(id, value)
    return ratings
  }
  if (Array.isArray(source.notes)) {
    for (const item of source.notes) {
      if (isRecord(item)) put(item.id, item.rating)
    }
    return ratings
  }
  if (isRecord(source.notes)) {
    for (const [id, value] of Object.entries(source.notes)) put(id, value)
    return ratings
  }
  if (Array.isArray(source.items)) {
    const sessionRating = normalizeRating(source.rating)
    for (const item of source.items) {
      if (!isRecord(item)) continue
      put(item.id, item.rating ?? sessionRating)
    }
    return ratings
  }
  for (const [id, value] of Object.entries(source)) {
    if (typeof value === 'number' || typeof value === 'string') put(id, value)
  }
  return ratings
}

export function serializeNoteStore(ratings: NoteRatingMap): string {
  return JSON.stringify({ version: NOTE_STORE_VERSION, ratings })
}
