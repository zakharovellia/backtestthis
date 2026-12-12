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

const bank = loadTs('../src/modes/backtest/bankModel.ts')

function strategy(id, extra = {}) {
  return {
    id,
    name: `Strategy ${id}`,
    description: '',
    classname: null,
    owner: 'aska',
    is_public: false,
    active_version_hash: null,
    islivetradingon: false,
    isexecutionon: false,
    isactive: true,
    ...extra,
  }
}

const strategies = [
  strategy('a', { name: 'Donchian Breakout', owner: 'aska', is_public: true }),
  strategy('b', { name: 'Пробой 30 часов', description: 'тренд на часах', owner: 'turtle', is_public: true }),
  strategy('c', { name: 'RSI Reversal', owner: 'aska', is_public: false }),
  strategy('d', { name: 'System Waves', owner: null, is_public: true }),
]

test('published scope keeps only public strategies', () => {
  const rows = bank.bankScope(strategies, 'rating', 'aska')
  assert.deepEqual(rows.map((item) => item.id), ['a', 'b', 'd'])
})

test('mine scope needs a login and keeps the owner only', () => {
  assert.deepEqual(bank.bankScope(strategies, 'mine', 'aska').map((item) => item.id), ['a', 'c'])
  assert.deepEqual(bank.bankScope(strategies, 'mine', null), [])
})

test('owner filter and search narrow the published rows', () => {
  const byOwner = bank.filterBankStrategies(
    strategies,
    { q: '', owner: 'turtle' },
    'rating',
    'aska',
  )
  assert.deepEqual(byOwner.map((item) => item.id), ['b'])
  const byName = bank.filterBankStrategies(
    strategies,
    { q: 'donchian', owner: 'all' },
    'rating',
    'aska',
  )
  assert.deepEqual(byName.map((item) => item.id), ['a'])
  const byDescription = bank.filterBankStrategies(
    strategies,
    { q: 'тренд', owner: 'all' },
    'rating',
    'aska',
  )
  assert.deepEqual(byDescription.map((item) => item.id), ['b'])
})

test('an unmatched search yields an empty list, not a fallback row', () => {
  const rows = bank.filterBankStrategies(
    strategies,
    { q: 'nothing-matches', owner: 'all' },
    'rating',
    'aska',
  )
  assert.deepEqual(rows, [])
})

test('rows sort by strategy name', () => {
  const rows = bank.filterBankStrategies(strategies, bank.DEFAULT_BANK_FILTERS, 'rating', 'aska')
  const names = rows.map((item) => item.name)
  assert.deepEqual(names, [...names].sort((left, right) => left.localeCompare(right)))
  assert.equal(names[0], 'Donchian Breakout')
})

test('owners come from the visible scope only, system owner excluded', () => {
  assert.deepEqual(bank.bankOwners(strategies, 'rating', 'aska'), ['aska', 'turtle'])
  assert.deepEqual(bank.bankOwners(strategies, 'mine', 'aska'), ['aska'])
})

test('an empty API response yields empty states for both tabs', () => {
  for (const tab of ['rating', 'mine']) {
    assert.deepEqual(bank.bankScope([], tab, 'aska'), [])
    assert.deepEqual(bank.bankOwners([], tab, 'aska'), [])
    assert.deepEqual(bank.filterBankStrategies([], bank.DEFAULT_BANK_FILTERS, tab, 'aska'), [])
  }
})
