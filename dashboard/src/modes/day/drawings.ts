import type { Timeframe } from './dayData'

export const DRAWINGS_STORAGE_KEY = 'bt.drawings'

export type DrawingTool = 'cursor' | 'level' | 'trend' | 'zone' | 'eraser'

export interface DrawingPoint {
  time: string
  price: number
}

export interface LevelDrawing {
  id: string
  kind: 'level'
  price: number
}

export interface SegmentDrawing {
  id: string
  kind: 'trend' | 'zone'
  from: DrawingPoint
  to: DrawingPoint
}

export type Drawing = LevelDrawing | SegmentDrawing

export interface DrawingsStore {
  levels: Record<string, LevelDrawing[]>
  D1: Record<string, Drawing[]>
  H1: Record<string, Drawing[]>
  M1: Record<string, Drawing[]>
}

export function emptyDrawingsStore(): DrawingsStore {
  return { levels: {}, D1: {}, H1: {}, M1: {} }
}

export function drawingBucket(
  timeframe: Timeframe,
  symbol: string,
  isoDate: string,
): string {
  return timeframe === 'D1' ? symbol : `${symbol}:${isoDate}`
}

export function createDrawingId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `d-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

function isDrawingPoint(value: unknown): value is DrawingPoint {
  if (typeof value !== 'object' || value === null) return false
  const point = value as Record<string, unknown>
  return (
    typeof point.time === 'string' &&
    Number.isFinite(Date.parse(point.time)) &&
    typeof point.price === 'number' &&
    Number.isFinite(point.price)
  )
}

function normalizeDrawing(raw: unknown): Drawing | null {
  if (typeof raw !== 'object' || raw === null) return null
  const drawing = raw as Record<string, unknown>
  if (typeof drawing.id !== 'string') return null
  if (drawing.kind === 'level') {
    if (typeof drawing.price !== 'number' || !Number.isFinite(drawing.price)) return null
    return { id: drawing.id, kind: 'level', price: drawing.price }
  }
  if (drawing.kind === 'trend' || drawing.kind === 'zone') {
    if (!isDrawingPoint(drawing.from) || !isDrawingPoint(drawing.to)) return null
    return { id: drawing.id, kind: drawing.kind, from: drawing.from, to: drawing.to }
  }
  return null
}

function normalizeBucket(raw: unknown): Record<string, Drawing[]> {
  if (typeof raw !== 'object' || raw === null) return {}
  const bucket: Record<string, Drawing[]> = {}
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (!Array.isArray(value)) continue
    const drawings = value
      .map((item) => normalizeDrawing(item))
      .filter((item): item is Drawing => item !== null)
    if (drawings.length) bucket[key] = drawings
  }
  return bucket
}

function normalizeLevels(raw: unknown): Record<string, LevelDrawing[]> {
  const bucket = normalizeBucket(raw)
  const levels: Record<string, LevelDrawing[]> = {}
  for (const [key, drawings] of Object.entries(bucket)) {
    const onlyLevels = drawings.filter((drawing): drawing is LevelDrawing => drawing.kind === 'level')
    if (onlyLevels.length) levels[key] = onlyLevels
  }
  return levels
}

export function normalizeDrawingsStore(raw: unknown): DrawingsStore {
  if (typeof raw !== 'object' || raw === null) return emptyDrawingsStore()
  const store = raw as Record<string, unknown>
  return {
    levels: normalizeLevels(store.levels),
    D1: normalizeBucket(store.D1),
    H1: normalizeBucket(store.H1),
    M1: normalizeBucket(store.M1),
  }
}

function storage(): Storage | null {
  return typeof localStorage === 'undefined' ? null : localStorage
}

export function loadDrawingsStore(): DrawingsStore {
  const store = storage()
  if (!store) return emptyDrawingsStore()
  try {
    const raw = store.getItem(DRAWINGS_STORAGE_KEY)
    return raw ? normalizeDrawingsStore(JSON.parse(raw)) : emptyDrawingsStore()
  } catch {
    return emptyDrawingsStore()
  }
}

let snapshot = loadDrawingsStore()

export function getDrawingsSnapshot(): DrawingsStore {
  return snapshot
}

export function setDrawingsSnapshot(store: DrawingsStore): void {
  snapshot = normalizeDrawingsStore(store)
  const target = storage()
  if (!target) return
  try {
    target.setItem(DRAWINGS_STORAGE_KEY, JSON.stringify(snapshot))
  } catch {
    /* localStorage can be unavailable in private mode */
  }
}

export function getDrawings(
  store: DrawingsStore,
  timeframe: Timeframe,
  symbol: string,
  isoDate: string,
): Drawing[] {
  const bucket = drawingBucket(timeframe, symbol, isoDate)
  return store[timeframe][bucket] ?? []
}

export function getLevels(store: DrawingsStore, symbol: string): LevelDrawing[] {
  return store.levels[symbol] ?? []
}

function withLevels(store: DrawingsStore, symbol: string, levels: LevelDrawing[]): DrawingsStore {
  const next = { ...store.levels }
  if (levels.length) next[symbol] = levels
  else delete next[symbol]
  return { ...store, levels: next }
}

export function withLevelAdded(
  store: DrawingsStore,
  symbol: string,
  level: LevelDrawing,
): DrawingsStore {
  return withLevels(store, symbol, [...getLevels(store, symbol), level])
}

export function withLevelRemoved(
  store: DrawingsStore,
  symbol: string,
  levelId: string,
): DrawingsStore {
  return withLevels(
    store,
    symbol,
    getLevels(store, symbol).filter((level) => level.id !== levelId),
  )
}

const TIMEFRAMES: Timeframe[] = ['D1', 'H1', 'M1']

export function countVisibleDrawings(
  store: DrawingsStore,
  symbol: string,
  isoDate: string,
): number {
  return TIMEFRAMES.reduce(
    (total, timeframe) => total + getDrawings(store, timeframe, symbol, isoDate).length,
    getLevels(store, symbol).length,
  )
}

export function withVisibleDrawingsCleared(
  store: DrawingsStore,
  symbol: string,
  isoDate: string,
): DrawingsStore {
  let next = withLevels(store, symbol, [])
  for (const timeframe of TIMEFRAMES) {
    next = withDrawingsCleared(next, timeframe, symbol, isoDate)
  }
  return next
}

export function withDrawingErased(
  store: DrawingsStore,
  timeframe: Timeframe,
  symbol: string,
  isoDate: string,
  drawingId: string,
): DrawingsStore {
  if (getLevels(store, symbol).some((level) => level.id === drawingId)) {
    return withLevelRemoved(store, symbol, drawingId)
  }
  return withDrawingRemoved(store, timeframe, symbol, isoDate, drawingId)
}

function withBucket(
  store: DrawingsStore,
  timeframe: Timeframe,
  bucket: string,
  drawings: Drawing[],
): DrawingsStore {
  const nextBucket = { ...store[timeframe] }
  if (drawings.length) nextBucket[bucket] = drawings
  else delete nextBucket[bucket]
  return { ...store, [timeframe]: nextBucket }
}

export function withDrawingAdded(
  store: DrawingsStore,
  timeframe: Timeframe,
  symbol: string,
  isoDate: string,
  drawing: Drawing,
): DrawingsStore {
  const bucket = drawingBucket(timeframe, symbol, isoDate)
  const drawings = [...getDrawings(store, timeframe, symbol, isoDate), drawing]
  return withBucket(store, timeframe, bucket, drawings)
}

export function withDrawingRemoved(
  store: DrawingsStore,
  timeframe: Timeframe,
  symbol: string,
  isoDate: string,
  drawingId: string,
): DrawingsStore {
  const bucket = drawingBucket(timeframe, symbol, isoDate)
  const drawings = getDrawings(store, timeframe, symbol, isoDate).filter(
    (drawing) => drawing.id !== drawingId,
  )
  return withBucket(store, timeframe, bucket, drawings)
}

export function withDrawingsCleared(
  store: DrawingsStore,
  timeframe: Timeframe,
  symbol: string,
  isoDate: string,
): DrawingsStore {
  const bucket = drawingBucket(timeframe, symbol, isoDate)
  return withBucket(store, timeframe, bucket, [])
}
