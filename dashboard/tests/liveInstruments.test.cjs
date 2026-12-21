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

const selection = loadTs('../src/modes/live/liveInstruments.ts')

test('selectionFromSymbols dedupes by ticker and keeps the order', () => {
  const list = selection.selectionFromSymbols(['BTCUSDT', 'btcusdt', ' HYPE '])
  assert.deepEqual([...list.keys()], ['BTCUSDT', 'HYPE'])
  assert.deepEqual(selection.selectionSymbols(list), ['BTCUSDT', 'HYPE'])
})

test('addTemplate merges instruments without dropping the current set', () => {
  const initial = selection.selectionFromSymbols(['BTCUSDT'])
  const merged = selection.addTemplate(initial, [
    { symbol: 'BTCUSDT', exchange: 'BYBIT' },
    { symbol: 'ETHUSDT', exchange: 'BYBIT' },
    { symbol: 'HYPE', exchange: 'HYPERLIQUID' },
  ])
  assert.deepEqual(selection.selectionSymbols(merged), ['BTCUSDT', 'ETHUSDT', 'HYPE'])
  assert.deepEqual(selection.selectionPayload(merged), [
    { symbol: 'BTCUSDT', exchange: 'BYBIT' },
    { symbol: 'ETHUSDT', exchange: 'BYBIT' },
    { symbol: 'HYPE', exchange: 'HYPERLIQUID' },
  ])
  // Исходный набор не мутируется: повторное добавление того же шаблона не растёт.
  assert.deepEqual(selection.selectionSymbols(initial), ['BTCUSDT'])
  assert.deepEqual(selection.selectionSymbols(selection.addTemplate(merged, [
    { symbol: 'ETHUSDT', exchange: 'BYBIT' },
  ])), ['BTCUSDT', 'ETHUSDT', 'HYPE'])
})

test('addTemplate preserves an existing non-empty exchange', () => {
  const initial = selection.addInstrument(selection.selectionFromSymbols([]), {
    symbol: 'BTCUSDT',
    exchange: 'BINANCE',
  })
  const merged = selection.addTemplate(initial, [
    { symbol: 'BTCUSDT', exchange: 'BYBIT' },
  ])
  assert.deepEqual(selection.selectionPayload(merged), [
    { symbol: 'BTCUSDT', exchange: 'BINANCE' },
  ])
})

test('addTemplate and toggleInstrument enforce the 20-instrument cap while allowing removal', () => {
  const twenty = Array.from({ length: 20 }, (_, i) => `SYM${i + 1}`)
  const full = selection.selectionFromSymbols(twenty)
  assert.equal(full.size, 20)

  const afterTemplate = selection.addTemplate(full, [
    { symbol: 'SYM1', exchange: 'BYBIT' },
    { symbol: 'SYM21', exchange: 'BYBIT' },
  ])
  assert.equal(afterTemplate.size, 20)
  assert.equal(afterTemplate.get('SYM1').exchange, 'BYBIT')
  assert.equal(afterTemplate.has('SYM21'), false)

  const afterToggleAdd = selection.toggleInstrument(full, { symbol: 'SYM21', exchange: 'BYBIT' })
  assert.equal(afterToggleAdd.size, 20)

  const afterToggleRemove = selection.toggleInstrument(full, { symbol: 'SYM1', exchange: '' })
  assert.equal(afterToggleRemove.size, 19)
})

test('toggleInstrument adds the template instrument and removes it back', () => {
  const empty = selection.selectionFromSymbols([])
  const added = selection.toggleInstrument(empty, { symbol: 'SOLUSDT', exchange: 'BYBIT' })
  assert.deepEqual(selection.selectionPayload(added), [{ symbol: 'SOLUSDT', exchange: 'BYBIT' }])
  const removed = selection.toggleInstrument(added, { symbol: 'SOLUSDT', exchange: 'BYBIT' })
  assert.equal(removed.size, 0)
})

test('selectionPreview limits the card summary and counts the rest', () => {
  const list = selection.selectionFromSymbols(['A', 'B', 'C', 'D'])
  assert.deepEqual(selection.selectionPreview(list, 2), { shown: ['A', 'B'], hidden: 2 })
  assert.deepEqual(selection.selectionPreview(list, 10), { shown: ['A', 'B', 'C', 'D'], hidden: 0 })
})
