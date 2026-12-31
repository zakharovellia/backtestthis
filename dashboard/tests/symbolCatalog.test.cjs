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

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, relativePath), 'utf8')
}

const catalog = loadTs('../src/api/symbolCatalog.ts')

function payload(symbols) {
  return { symbols }
}

test('parseSymbols reads a boolean is_active', () => {
  const parsed = catalog.parseSymbols(
    payload([
      { exchange: 'moex', symbol: 'SBER', type: 'stock', is_active: true },
      { exchange: 'moex', symbol: 'DELIST', type: 'stock', is_active: false },
    ]),
  )
  assert.deepEqual(
    parsed.map((item) => [item.symbol, item.is_active]),
    [
      ['SBER', true],
      ['DELIST', false],
    ],
  )
})

test('parseSymbols drops rows whose is_active is not a boolean', () => {
  const parsed = catalog.parseSymbols(
    payload([
      { exchange: 'moex', symbol: 'SBER', is_active: true },
      { exchange: 'moex', symbol: 'DELIST', is_active: false },
      { exchange: 'moex', symbol: 'MISSING' },
      { exchange: 'moex', symbol: 'NULL', is_active: null },
      { exchange: 'moex', symbol: 'TEXT', is_active: 'false' },
    ]),
  )
  assert.deepEqual(
    parsed.map((item) => [item.symbol, item.is_active]),
    [
      ['SBER', true],
      ['DELIST', false],
    ],
  )
})

test('parseSymbols drops malformed rows and duplicate exchange:symbol pairs', () => {
  const parsed = catalog.parseSymbols(
    payload([
      { exchange: 'moex', symbol: 'SBER', is_active: true },
      { exchange: 'moex', symbol: 'SBER', is_active: false },
      { exchange: '', symbol: 'GAZP', is_active: true },
      { exchange: 'moex', symbol: '', is_active: true },
      'nope',
      null,
    ]),
  )
  assert.deepEqual(
    parsed.map((item) => `${item.exchange}:${item.symbol}`),
    ['moex:SBER'],
  )
})

test('parseSymbols tolerates a missing symbols list', () => {
  assert.deepEqual(catalog.parseSymbols(null), [])
  assert.deepEqual(catalog.parseSymbols({}), [])
  assert.deepEqual(catalog.parseSymbols('junk'), [])
})

const twins = [
  { exchange: 'spb', symbol: 'SBER', is_active: false },
  { exchange: 'moex', symbol: 'SBER', is_active: true },
  { exchange: 'moex', symbol: 'DELIST', is_active: false },
]

test('findSymbolInfo prefers the active twin over an inactive namesake', () => {
  const info = catalog.findSymbolInfo(twins, 'SBER')
  assert.equal(info.exchange, 'moex')
  assert.equal(info.is_active, true)
  assert.equal(catalog.findSymbolInfo(twins, 'DELIST').is_active, false)
  assert.equal(catalog.findSymbolInfo(twins, 'NOPE'), null)
})

test('filterVisibleSymbols hides inactive instruments when the toggle is off', () => {
  assert.deepEqual(
    catalog.filterVisibleSymbols(twins, false, 'SBER').map((item) => item.symbol),
    ['SBER'],
  )
})

test('filterVisibleSymbols keeps an inactive namesake out when the active twin exists', () => {
  const visible = catalog.filterVisibleSymbols(twins, false, 'SBER')
  assert.deepEqual(
    visible.map((item) => `${item.exchange}:${item.symbol}`),
    ['moex:SBER'],
  )
})

test('filterVisibleSymbols keeps the current inactive instrument and marks it first', () => {
  const visible = catalog.filterVisibleSymbols(twins, false, 'DELIST')
  assert.deepEqual(visible.map((item) => item.symbol), ['DELIST', 'SBER'])
  assert.equal(visible[0].is_active, false)
})

test('filterVisibleSymbols shows every instrument when the toggle is on', () => {
  assert.deepEqual(
    catalog.filterVisibleSymbols(twins, true, 'DELIST').map(
      (item) => `${item.exchange}:${item.symbol}`,
    ),
    ['spb:SBER', 'moex:SBER', 'moex:DELIST'],
  )
})

test('uniqueSymbolOptions collapses namesakes into one active-if-any option', () => {
  const options = catalog.uniqueSymbolOptions(twins)
  assert.deepEqual(options, [
    { symbol: 'SBER', is_active: true },
    { symbol: 'DELIST', is_active: false },
  ])
  const values = options.map((option) => option.symbol)
  assert.equal(new Set(values).size, values.length)
})

test('selectPreferredSymbol keeps the user choice even when it is inactive', () => {
  const options = [
    { symbol: 'DELIST', is_active: false },
    { symbol: 'SBER', is_active: true },
  ]
  assert.equal(catalog.selectPreferredSymbol(options, 'DELIST'), 'DELIST')
  assert.equal(catalog.selectPreferredSymbol(options, 'SBER'), 'SBER')
})

test('selectPreferredSymbol picks the first active instrument when the current one is gone', () => {
  const options = [
    { symbol: 'DELIST', is_active: false },
    { symbol: 'SBER', is_active: true },
    { symbol: 'BTC', is_active: true },
  ]
  assert.equal(catalog.selectPreferredSymbol(options, 'GAZP'), 'SBER')
  assert.equal(catalog.selectPreferredSymbol([], 'GAZP'), 'GAZP')
})

test('selectPreferredSymbol falls back to the first instrument when none is active', () => {
  const options = [
    { symbol: 'DELIST', is_active: false },
    { symbol: 'XDELIST', is_active: false },
  ]
  assert.equal(catalog.selectPreferredSymbol(options, 'GAZP'), 'DELIST')
  assert.equal(catalog.selectPreferredSymbol(options, 'XDELIST'), 'XDELIST')
})

test('a catalog refresh keeps a deliberately chosen inactive instrument', () => {
  const before = [
    { symbol: 'DELIST', is_active: false },
    { symbol: 'SBER', is_active: true },
  ]
  const after = [
    { symbol: 'DELIST', is_active: false },
    { symbol: 'SBER', is_active: true },
    { symbol: 'BTC', is_active: true },
  ]
  assert.equal(catalog.selectPreferredSymbol(before, 'DELIST'), 'DELIST')
  assert.equal(catalog.selectPreferredSymbol(after, 'DELIST'), 'DELIST')
})

test('symbolActiveMap marks a symbol inactive only when every record is inactive', () => {
  const activity = catalog.symbolActiveMap(twins)
  assert.equal(catalog.symbolIsActive(activity, 'SBER'), true)
  assert.equal(catalog.symbolIsActive(activity, 'DELIST'), false)
  assert.equal(catalog.symbolIsActive(activity, 'UNKNOWN'), true)
})

test('symbolOptionLabel appends the inactive marker to the ticker', () => {
  assert.equal(catalog.symbolOptionLabel('SBER', true, 'неактивен'), 'SBER')
  assert.equal(catalog.symbolOptionLabel('DELIST', false, 'неактивен'), 'DELIST · неактивен')
})

test('instrumentCapabilities keep history and backtest but block live and execution when inactive', () => {
  assert.deepEqual(catalog.instrumentCapabilities(false), {
    history: true,
    backtest: true,
    live: false,
    execution: false,
  })
  assert.deepEqual(catalog.instrumentCapabilities(true), {
    history: true,
    backtest: true,
    live: true,
    execution: true,
  })
})

test('the general default-instrument select aggregates to unique ticker values', () => {
  const source = readSource('../src/components/settings/GeneralSection.tsx')
  assert.match(source, /uniqueSymbolOptions\(symbols\)/)
  assert.match(source, /key=\{symbol\.symbol\} value=\{symbol\.symbol\}/)
})

test('sortSymbols orders letter tickers, then numeric, then service ids', () => {
  const info = (symbol, exchange) => ({ exchange, symbol, is_active: true })
  const sorted = catalog.sortSymbols([
    info('@1', 'HYPERLIQUID'),
    info('1000PEPEUSDT', 'BYBIT'),
    info('SBER', 'MOEX'),
    info('BTCUSDT', 'BYBIT'),
  ])
  assert.deepEqual(
    sorted.map((item) => item.symbol),
    ['BTCUSDT', 'SBER', '1000PEPEUSDT', '@1'],
  )
})

test('filterSymbols matches ticker and exchange, whitespace query keeps the list', () => {
  const info = (symbol, exchange) => ({ exchange, symbol, is_active: true })
  const list = [info('BTCUSDT', 'BYBIT'), info('SBER', 'MOEX')]
  assert.deepEqual(catalog.filterSymbols(list, 'bybit').map((item) => item.symbol), ['BTCUSDT'])
  assert.deepEqual(catalog.filterSymbols(list, 'sb').map((item) => item.symbol), ['SBER'])
  assert.equal(catalog.filterSymbols(list, '   ').length, 2)
})

test('symbolPage slices the list and clamps the requested page', () => {
  const items = Array.from({ length: 120 }, (_, index) => ({
    exchange: 'MOEX',
    symbol: `S${index}`,
    is_active: true,
  }))
  const first = catalog.symbolPage(items, 1)
  assert.deepEqual(
    [first.items.length, first.from, first.to, first.pages, first.total],
    [50, 1, 50, 3, 120],
  )
  const last = catalog.symbolPage(items, 3)
  assert.deepEqual([last.items.length, last.from, last.to], [20, 101, 120])
  assert.equal(catalog.symbolPage(items, 99).page, 3)
  const empty = catalog.symbolPage([], 1)
  assert.deepEqual([empty.total, empty.from, empty.to, empty.items.length], [0, 0, 0, 0])
})

test('symbolSubtitle joins the exchange and the instrument type', () => {
  assert.equal(
    catalog.symbolSubtitle({ exchange: 'BYBIT', symbol: 'BTCUSDT', type: 'perp', is_active: true }),
    'BYBIT · perp',
  )
  assert.equal(catalog.symbolSubtitle({ exchange: 'MOEX', symbol: 'SBER', is_active: true }), 'MOEX')
  assert.equal(catalog.symbolSubtitle(null), '')
  assert.equal(catalog.symbolSubtitle(undefined), '')
})

test('avatarText and avatarToken label an instrument chip from the ticker', () => {
  assert.equal(catalog.avatarText('Si-6.26'), 'SI62')
  assert.equal(catalog.avatarText('@1'), '1')
  assert.equal(catalog.avatarToken('SBER'), catalog.avatarToken('SBER'))
})

test('day and templates modal render the same shared paginated instrument picker', () => {
  const picker = readSource('../src/components/SymbolPicker.tsx')
  const day = readSource('../src/modes/day/DayToolbar.tsx')
  const templatesModal = readSource('../src/components/templates/InstrumentTemplatesModal.tsx')
  const rail = readSource('../src/modes/backtest/LaunchPanel.tsx')
  assert.match(picker, /symbolPage\(filterSymbols\(sortSymbols\(items\), query\), page\)/)
  assert.match(picker, /t\('symbol\.range', \{ from: view\.from, to: view\.to, total: view\.total \}\)/)
  assert.doesNotMatch(picker, /<optgroup/)
  assert.match(day, /from '@\/components\/SymbolPicker'/)
  assert.match(templatesModal, /from '@\/components\/SymbolPicker'/)
  assert.doesNotMatch(day, /InstrumentPicker/)
  assert.doesNotMatch(rail, /bt-picker-list is-symbols/)
  assert.doesNotMatch(readSource('../src/modes/day/day.css'), /\.inst-row/)
  assert.doesNotMatch(readSource('../src/modes/backtest/backtest.css'), /\.bt-pager/)
})

test('parseSymbols reads a numeric turnover_7d and nulls everything else', () => {
  const parsed = catalog.parseSymbols(
    payload([
      { exchange: 'moex', symbol: 'SBER', is_active: true, turnover_7d: 1234567.89 },
      { exchange: 'moex', symbol: 'TEXTED', is_active: true, turnover_7d: '5000' },
      { exchange: 'moex', symbol: 'NANNED', is_active: true, turnover_7d: Number.NaN },
      { exchange: 'moex', symbol: 'ZEROED', is_active: true, turnover_7d: 0 },
      { exchange: 'moex', symbol: 'NEGATED', is_active: true, turnover_7d: -5 },
      { exchange: 'moex', symbol: 'SKIPPED', is_active: true },
    ]),
  )
  assert.equal(parsed.find((item) => item.symbol === 'SBER').turnover_7d, 1234567.89)
  for (const symbol of ['TEXTED', 'NANNED', 'ZEROED', 'NEGATED', 'SKIPPED']) {
    assert.equal(parsed.find((item) => item.symbol === symbol).turnover_7d, null)
  }
})

test('sortSymbols orders by turnover_7d descending, then the plain ticker order', () => {
  const info = (symbol, exchange, turnover) => ({
    exchange,
    symbol,
    is_active: true,
    turnover_7d: turnover,
  })
  const sorted = catalog.sortSymbols([
    info('AAA', 'MOEX', 100),
    info('ZZZ', 'MOEX', 5000),
    info('MMM', 'MOEX', 750),
  ])
  assert.deepEqual(sorted.map((item) => item.symbol), ['ZZZ', 'MMM', 'AAA'])
})

test('sortSymbols breaks turnover ties with the plain ticker order', () => {
  const info = (symbol, exchange, turnover) => ({
    exchange,
    symbol,
    is_active: true,
    turnover_7d: turnover,
  })
  const sorted = catalog.sortSymbols([
    info('MMM', 'MOEX', 750),
    info('ZZZ', 'MOEX', 750),
    info('AAA', 'MOEX', 750),
  ])
  assert.deepEqual(sorted.map((item) => item.symbol), ['AAA', 'MMM', 'ZZZ'])
})

test('sortSymbols puts instruments without turnover after every instrument with one', () => {
  const info = (symbol, exchange, turnover) => ({
    exchange,
    symbol,
    is_active: true,
    turnover_7d: turnover,
  })
  const sorted = catalog.sortSymbols([
    info('ZZZ', 'MOEX', null),
    info('AAA', 'MOEX', 100),
    info('MMM', 'MOEX', 0),
    info('BBB', 'MOEX', 5000),
  ])
  assert.deepEqual(sorted.map((item) => item.symbol), ['BBB', 'AAA', 'MMM', 'ZZZ'])
})

test('sortSymbols ranks every missing shape below numeric turnover and orders them by ticker', () => {
  const info = (symbol, turnover) => ({ exchange: 'MOEX', symbol, is_active: true, turnover_7d: turnover })
  // The tickers are deliberately at odds with the expected order: an
  // alphabetical list would put the two priced instruments in the middle.
  const sorted = catalog.sortSymbols([
    info('AAA', Number.NaN),
    info('BBB', 250),
    info('CCC', undefined),
    info('DDD', 1000),
    info('EEE', null),
    info('FFF', 0),
  ])
  // Numeric turnover first, highest first; every missing shape after it,
  // ordered by the plain ticker order regardless of which shape it is.
  assert.deepEqual(sorted.map((item) => item.symbol), ['DDD', 'BBB', 'AAA', 'CCC', 'EEE', 'FFF'])
})

test('sortSymbols breaks an equal-turnover tie alphabetically across exchanges, then by exchange', () => {
  const info = (symbol, exchange, turnover) => ({ exchange, symbol, is_active: true, turnover_7d: turnover })
  const sorted = catalog.sortSymbols([
    info('SBER', 'SPB', 900),
    info('SBER', 'MOEX', 900),
    info('GAZP', 'MOEX', 900),
    info('AKRN', 'MOEX', 900),
  ])
  assert.deepEqual(
    sorted.map((item) => `${item.symbol}:${item.exchange}`),
    ['AKRN:MOEX', 'GAZP:MOEX', 'SBER:MOEX', 'SBER:SPB'],
  )
})

test('a list without any turnover stays in the plain ticker order', () => {
  const info = (symbol) => ({ exchange: 'MOEX', symbol, is_active: true })
  const sorted = catalog.sortSymbols([info('SBER'), info('1000PEPE'), info('BTC'), info('@1')])
  assert.deepEqual(sorted.map((item) => item.symbol), ['BTC', 'SBER', '1000PEPE', '@1'])
})

test('the picker sorts by turnover before it filters and paginates', () => {
  const picker = readSource('../src/components/SymbolPicker.tsx')
  // Order matters: a filter before the sort would rank only the matches, and a
  // page before the sort would rank only the first page.
  assert.match(picker, /symbolPage\(filterSymbols\(sortSymbols\(items\), query\), page\)/)
})

test('formatTurnover renders a short compact string for ru, en and zh', () => {
  for (const locale of ['ru', 'en', 'zh']) {
    const text = catalog.formatTurnover(1234567.89, locale)
    assert.equal(typeof text, 'string')
    assert.ok(text.length > 0)
    assert.ok(text.length < String(1234567.89).length)
  }
})
