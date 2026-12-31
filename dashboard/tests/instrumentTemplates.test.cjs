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

const model = loadTs('../src/components/templates/templateModel.ts')

function template(overrides) {
  return {
    id: 't-1',
    name: 'Голубые фишки',
    instruments: [
      { symbol: 'SBER', exchange: 'MOEX' },
      { symbol: 'GAZP', exchange: 'MOEX' },
    ],
    createdAt: '2026-11-16T09:00:00Z',
    updatedAt: '2026-11-16T10:00:00Z',
    is_system: false,
    ...overrides,
  }
}

test('parseInstrumentTemplates keeps order and drops malformed rows', () => {
  const parsed = model.parseInstrumentTemplates({
    templates: [
      template({}),
      template({ id: '', name: 'Без идентификатора' }),
      template({ id: 't-3', name: 'Крипта', instruments: [{ symbol: 'BTCUSDT', exchange: 'BYBIT' }] }),
      { bogus: true },
    ],
  })
  assert.deepEqual(
    parsed.map((item) => [item.id, item.name, item.instruments.length]),
    [
      ['t-1', 'Голубые фишки', 2],
      ['t-3', 'Крипта', 1],
    ],
  )
})

test('parseInstrumentList dedupes pairs and rejects half-filled entries', () => {
  const list = model.parseInstrumentList([
    { symbol: 'SBER', exchange: 'MOEX' },
    { symbol: 'SBER', exchange: 'MOEX' },
    { symbol: 'SBER', exchange: '' },
    { symbol: '', exchange: 'MOEX' },
    'SBER',
    { symbol: ' GAZP ', exchange: ' MOEX ' },
  ])
  assert.deepEqual(list, [
    { symbol: 'SBER', exchange: 'MOEX' },
    { symbol: 'GAZP', exchange: 'MOEX' },
  ])
})

test('parseInstrumentTemplate maps is_system to the isSystem flag', () => {
  const parsed = model.parseInstrumentTemplates({
    templates: [
      template({ is_system: true }),
      template({ is_system: false }),
      template({}),
    ],
  })
  assert.deepEqual(parsed.map((item) => item.isSystem), [true, false, false])
  assert.deepEqual(model.parseInstrumentTemplates({ templates: [{ is_system: true }] }), [])
})

test('parseInstrumentTemplates tolerates a missing payload', () => {
  assert.deepEqual(model.parseInstrumentTemplates(undefined), [])
  assert.deepEqual(model.parseInstrumentTemplates({ templates: 'nope' }), [])
})

test('templateNameError rejects blank, long and duplicate names', () => {
  assert.equal(model.templateNameError('   ', []), 'empty')
  assert.equal(model.templateNameError('я'.repeat(61), []), 'long')
  assert.equal(model.templateNameError('  голубые ФИШКИ ', ['Голубые фишки']), 'duplicate')
  assert.equal(model.templateNameError('Крипта', ['Голубые фишки']), null)
})

test('addInstrument and removeInstrument keep the pair list unique', () => {
  let list = []
  list = model.addInstrument(list, { symbol: 'SBER', exchange: 'MOEX' })
  list = model.addInstrument(list, { symbol: 'SBER', exchange: 'MOEX' })
  list = model.addInstrument(list, { symbol: 'BTCUSDT', exchange: 'BYBIT' })
  assert.deepEqual(list, [
    { symbol: 'SBER', exchange: 'MOEX' },
    { symbol: 'BTCUSDT', exchange: 'BYBIT' },
  ])
  assert.deepEqual(model.removeInstrument(list, { symbol: 'SBER', exchange: 'MOEX' }), [
    { symbol: 'BTCUSDT', exchange: 'BYBIT' },
  ])
})

test('addInstrument stops at the instrument cap', () => {
  let list = []
  for (let index = 0; index < model.TEMPLATE_INSTRUMENTS_MAX + 5; index += 1) {
    list = model.addInstrument(list, { symbol: `S${index}`, exchange: 'MOEX' })
  }
  assert.equal(list.length, model.TEMPLATE_INSTRUMENTS_MAX)
})

test('runInstruments uses the whole template in template mode', () => {
  const selected = template({})
  assert.deepEqual(
    model.runInstruments({
      mode: 'template',
      symbol: 'AAPL',
      exchange: 'MOEX',
      template: selected,
    }),
    selected.instruments,
  )
  assert.deepEqual(
    model.runInstruments({ mode: 'template', symbol: '', exchange: '', template: null }),
    [],
  )
})

test('runInstruments falls back to a single instrument', () => {
  assert.deepEqual(
    model.runInstruments({ mode: 'single', symbol: ' SBER ', exchange: 'MOEX', template: template({}) }),
    [{ symbol: 'SBER', exchange: 'MOEX' }],
  )
  assert.deepEqual(
    model.runInstruments({ mode: 'single', symbol: '   ', exchange: '', template: null }),
    [],
  )
})

test('instrumentPayload omits an empty exchange', () => {
  assert.deepEqual(
    model.instrumentPayload([
      { symbol: 'SBER', exchange: 'MOEX' },
      { symbol: 'SBER', exchange: '' },
    ]),
    [{ symbol: 'SBER', exchange: 'MOEX' }, { symbol: 'SBER' }],
  )
})

test('StartBacktest sends an instruments list', () => {
  const api = readSource('../src/api/backtest.ts')
  assert.match(api, /instruments: StartBacktestInstrument\[\]/)
  assert.match(api, /instruments: payload\.instruments/)
  assert.doesNotMatch(api, /symbol: payload\.symbol/)
})

test('the launch rail always uses instrument templates and hides timeframe selection', () => {
  const panel = readSource('../src/modes/backtest/LaunchPanel.tsx')
  assert.match(panel, /bt\.launch\.template/)
  assert.match(panel, /onOpenTemplates/)
  assert.match(panel, /selectedTemplate\.instruments/)
  assert.doesNotMatch(panel, /bt\.launch\.modeSingle/)
  assert.doesNotMatch(panel, /bt\.launch\.timeframe/)
  const mode = readSource('../src/modes/backtest/BacktestMode.tsx')
  assert.match(mode, /runInstruments\(/)
  assert.match(mode, /instrumentPayload\(launchInstruments\)/)
  assert.match(mode, /fetchInstrumentTemplates\(\)/)
})

test('templates live in their own menu with CRUD endpoints', () => {
  const menu = readSource('../src/components/TopbarMenu.tsx')
  assert.match(menu, /menu\.templates/)
  assert.match(menu, /onOpenTemplates/)
  const modal = readSource('../src/components/templates/InstrumentTemplatesModal.tsx')
  assert.match(modal, /createInstrumentTemplate/)
  assert.match(modal, /updateInstrumentTemplate/)
  assert.match(modal, /deleteInstrumentTemplate/)
  assert.match(modal, /SymbolPicker/)
})

test('system templates render read-only in the templates modal', () => {
  const modal = readSource('../src/components/templates/InstrumentTemplatesModal.tsx')
  assert.match(modal, /const readOnly = Boolean\(selected\?\.isSystem\)/)
  assert.match(modal, /tpl-badge/)
  assert.match(modal, /tpl\.system/)
  assert.match(modal, /disabled=\{readOnly\}/)
  assert.match(modal, /!readOnly \? \(/)
  assert.match(modal, /readOnly \? \(.*tpl\.systemHint/s)
  assert.match(modal, /if \(saving \|\| readOnly\) return/)
  assert.match(modal, /if \(!selected \|\| saving \|\| readOnly\) return/)
})
