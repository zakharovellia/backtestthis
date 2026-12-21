const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const Module = require('node:module')
const test = require('node:test')
const ts = require('typescript')

function loadTs(relativePath) {
  const filename = path.resolve(__dirname, relativePath)
  const source = fs.readFileSync(filename, 'utf8')
  const compiled = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
      esModuleInterop: true,
    },
  }).outputText
  const loaded = new Module(filename, module)
  loaded.filename = filename
  loaded.paths = Module._nodeModulePaths(path.dirname(filename))
  loaded._compile(compiled, filename)
  return loaded.exports
}

const drawings = loadTs('../src/modes/day/drawings.ts')

const level = { id: 'l1', kind: 'level', price: 100.5 }
const trend = {
  id: 't1',
  kind: 'trend',
  from: { time: '2026-03-10T10:00:00Z', price: 100 },
  to: { time: '2026-03-11T12:00:00Z', price: 105 },
}

test('drawing buckets separate timeframes and sessions', () => {
  assert.equal(drawings.drawingBucket('D1', 'SBER', '2026-03-11'), 'SBER')
  assert.equal(drawings.drawingBucket('H1', 'SBER', '2026-03-11'), 'SBER:2026-03-11')
  assert.equal(drawings.drawingBucket('M1', 'SBER', '2026-03-11'), 'SBER:2026-03-11')
})

test('drawings are added, loaded and removed per bucket', () => {
  let store = drawings.emptyDrawingsStore()
  store = drawings.withDrawingAdded(store, 'D1', 'SBER', '2026-03-11', level)
  store = drawings.withDrawingAdded(store, 'H1', 'SBER', '2026-03-11', trend)
  store = drawings.withDrawingAdded(store, 'H1', 'SBER', '2026-03-12', trend)

  assert.deepEqual(drawings.getDrawings(store, 'D1', 'SBER', '2026-03-11'), [level])
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-11'), [trend])
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-12'), [trend])
  assert.deepEqual(drawings.getDrawings(store, 'M1', 'SBER', '2026-03-11'), [])

  store = drawings.withDrawingRemoved(store, 'H1', 'SBER', '2026-03-11', 't1')
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-11'), [])
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-12'), [trend])
})

test('daily drawings are shared between sessions of one instrument', () => {
  const store = drawings.withDrawingAdded(
    drawings.emptyDrawingsStore(),
    'D1',
    'SBER',
    '2026-03-11',
    level,
  )
  assert.deepEqual(drawings.getDrawings(store, 'D1', 'SBER', '2026-04-01'), [level])
  assert.deepEqual(drawings.getDrawings(store, 'D1', 'GAZP', '2026-03-11'), [])
})

test('clearing a bucket keeps other buckets intact', () => {
  let store = drawings.emptyDrawingsStore()
  store = drawings.withDrawingAdded(store, 'H1', 'SBER', '2026-03-11', trend)
  store = drawings.withDrawingAdded(store, 'H1', 'SBER', '2026-03-12', trend)
  store = drawings.withDrawingsCleared(store, 'H1', 'SBER', '2026-03-11')
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-11'), [])
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-12'), [trend])
})

test('normalizeDrawingsStore drops invalid entries', () => {
  const normalized = drawings.normalizeDrawingsStore({
    D1: { SBER: [level, { id: 'broken' }, { kind: 'level' }] },
    H1: 'nope',
    M1: { 'GAZP:2026-03-11': [trend, { id: 'x', kind: 'zone', from: 1, to: 2 }] },
  })
  assert.deepEqual(normalized.D1.SBER, [level])
  assert.deepEqual(normalized.H1, {})
  assert.deepEqual(normalized.M1['GAZP:2026-03-11'], [trend])
})

test('levels are shared by the instrument across timeframes and sessions', () => {
  let store = drawings.emptyDrawingsStore()
  store = drawings.withLevelAdded(store, 'SBER', level)
  assert.deepEqual(drawings.getLevels(store, 'SBER'), [level])
  assert.deepEqual(drawings.getLevels(store, 'GAZP'), [])
  store = drawings.withLevelRemoved(store, 'SBER', 'l1')
  assert.deepEqual(store.levels, {})
})

test('erasing removes a shared level or a pane drawing', () => {
  let store = drawings.emptyDrawingsStore()
  store = drawings.withLevelAdded(store, 'SBER', level)
  store = drawings.withDrawingAdded(store, 'M1', 'SBER', '2026-03-11', trend)
  store = drawings.withDrawingErased(store, 'M1', 'SBER', '2026-03-11', 'l1')
  assert.deepEqual(drawings.getLevels(store, 'SBER'), [])
  assert.deepEqual(drawings.getDrawings(store, 'M1', 'SBER', '2026-03-11'), [trend])
  store = drawings.withDrawingErased(store, 'M1', 'SBER', '2026-03-11', 't1')
  assert.deepEqual(drawings.getDrawings(store, 'M1', 'SBER', '2026-03-11'), [])
})

test('visible drawings are counted and cleared for one session only', () => {
  let store = drawings.emptyDrawingsStore()
  store = drawings.withLevelAdded(store, 'SBER', level)
  store = drawings.withDrawingAdded(store, 'D1', 'SBER', '2026-03-11', trend)
  store = drawings.withDrawingAdded(store, 'H1', 'SBER', '2026-03-11', trend)
  store = drawings.withDrawingAdded(store, 'H1', 'SBER', '2026-03-12', trend)
  store = drawings.withLevelAdded(store, 'GAZP', level)
  assert.equal(drawings.countVisibleDrawings(store, 'SBER', '2026-03-11'), 3)
  store = drawings.withVisibleDrawingsCleared(store, 'SBER', '2026-03-11')
  assert.equal(drawings.countVisibleDrawings(store, 'SBER', '2026-03-11'), 0)
  assert.deepEqual(drawings.getDrawings(store, 'H1', 'SBER', '2026-03-12'), [trend])
  assert.deepEqual(drawings.getLevels(store, 'GAZP'), [level])
})

test('stores saved before shared levels still load', () => {
  const legacy = drawings.normalizeDrawingsStore({ D1: { SBER: [level] }, H1: {}, M1: {} })
  assert.deepEqual(legacy.levels, {})
  assert.deepEqual(legacy.D1.SBER, [level])
  const mixed = drawings.normalizeDrawingsStore({ levels: { SBER: [level, trend] } })
  assert.deepEqual(mixed.levels.SBER, [level])
})

test('normalizeDrawingsStore rejects non-finite prices and invalid timestamps', () => {
  const normalized = drawings.normalizeDrawingsStore({
    levels: {
      SBER: [
        level,
        { id: 'nan-level', kind: 'level', price: Number.NaN },
        { id: 'inf-level', kind: 'level', price: Number.POSITIVE_INFINITY },
      ],
    },
    H1: {
      'SBER:2026-03-11': [
        trend,
        {
          id: 'bad-time',
          kind: 'trend',
          from: { time: 'not-a-date', price: 100 },
          to: { time: '2026-03-11T12:00:00Z', price: 105 },
        },
        {
          id: 'bad-price',
          kind: 'zone',
          from: { time: '2026-03-10T10:00:00Z', price: Number.NaN },
          to: { time: '2026-03-11T12:00:00Z', price: 105 },
        },
      ],
    },
  })
  assert.deepEqual(normalized.levels.SBER, [level])
  assert.deepEqual(normalized.H1['SBER:2026-03-11'], [trend])
})
