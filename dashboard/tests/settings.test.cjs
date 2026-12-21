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

const settings = loadTs('../src/settings/settings.ts')
const modes = loadTs('../src/utils/modes.ts')
const time = loadTs('../src/utils/time.ts')

test('normalizeSettings falls back to defaults for invalid input', () => {
  assert.deepEqual(settings.normalizeSettings(null), settings.DEFAULT_SETTINGS)
  assert.deepEqual(settings.normalizeSettings('nope'), settings.DEFAULT_SETTINGS)
  assert.deepEqual(
    settings.normalizeSettings({
      chartStyle: 'pie',
      candlePalette: 'rainbow',
      volume: 'yes',
      timezone: 'mars',
      liveRefresh: 7,
      density: 'dense',
    }),
    settings.DEFAULT_SETTINGS,
  )
})

test('normalizeSettings keeps valid values and trims strings', () => {
  const normalized = settings.normalizeSettings({
    chartStyle: 'line',
    candlePalette: 'mono',
    volume: false,
    grid: false,
    crosshair: false,
    timezone: 'utc',
    defaultSymbol: '  SBER  ',
    apiUrl: ' https://api.example.com/ ',
    confirmClose: false,
    liveRefresh: 0.5,
    sounds: true,
    density: 'compact',
  })
  assert.deepEqual(normalized, {
    ...settings.DEFAULT_SETTINGS,
    chartStyle: 'line',
    candlePalette: 'mono',
    volume: false,
    grid: false,
    crosshair: false,
    timezone: 'utc',
    defaultSymbol: 'SBER',
    apiUrl: 'https://api.example.com',
    confirmClose: false,
    liveRefresh: 0.5,
    sounds: true,
    density: 'compact',
  })
})

test('api url helpers normalize and validate addresses', () => {
  assert.equal(settings.normalizeApiUrl(' https://api.example.com/// '), 'https://api.example.com')
  assert.equal(settings.normalizeApiUrl(''), '')
  assert.equal(settings.isValidApiUrl(''), true)
  assert.equal(settings.isValidApiUrl('/api'), true)
  assert.equal(settings.isValidApiUrl('https://api.example.com'), true)
  assert.equal(settings.isValidApiUrl('http://localhost:8000'), true)
  assert.equal(settings.isValidApiUrl('api.example.com'), false)
  assert.equal(settings.isValidApiUrl('ftp://api.example.com'), false)
  assert.equal(settings.isValidApiUrl('https://'), false)
  assert.equal(settings.isValidApiUrl('//evil.example.com'), false)
  assert.equal(settings.isValidApiUrl('/api bad'), false)
})

test('settings snapshot round-trips valid values', () => {
  const before = settings.getSettingsSnapshot()
  try {
    settings.setSettingsSnapshot({ ...before, density: 'compact', apiUrl: 'https://api.example.com/' })
    const updated = settings.getSettingsSnapshot()
    assert.equal(updated.density, 'compact')
    assert.equal(updated.apiUrl, 'https://api.example.com')
    settings.resetSettingsSnapshot()
    assert.deepEqual(settings.getSettingsSnapshot(), settings.DEFAULT_SETTINGS)
  } finally {
    settings.setSettingsSnapshot(before)
  }
})

test('normalizeIndicatorTimeframe maps legacy minute intervals to the third slot', () => {
  assert.equal(settings.normalizeIndicatorTimeframe(undefined), 'auto')
  assert.equal(settings.normalizeIndicatorTimeframe('auto'), 'auto')
  assert.equal(settings.normalizeIndicatorTimeframe('1D'), '1D')
  assert.equal(settings.normalizeIndicatorTimeframe('1h'), '1h')
  assert.equal(settings.normalizeIndicatorTimeframe('third'), 'third')
  assert.equal(settings.normalizeIndicatorTimeframe('5min'), 'third')
  assert.equal(settings.normalizeIndicatorTimeframe('30m'), 'auto')
  assert.equal(settings.normalizeIndicatorTimeframe(7), 'auto')
})

test('graph indicator settings keep their timeframe through normalization', () => {
  const normalized = settings.normalizeSettings({
    graphIndicators: [
      { instanceId: 'rsi', code: 'rsi', params: {}, visible: true, timeframe: '1h' },
      { instanceId: 'ema', code: 'ema', params: {}, visible: true },
    ],
  })
  assert.deepEqual(
    normalized.graphIndicators.map((entry) => [entry.instanceId, entry.timeframe]),
    [
      ['rsi', '1h'],
      ['ema', 'auto'],
    ],
  )
})

test('dashboard modes parse hashes and hotkeys', () => {
  assert.deepEqual(modes.DASHBOARD_MODES, ['day', 'backtest', 'live'])
  assert.equal(modes.DEFAULT_DASHBOARD_MODE, 'day')
  assert.equal(modes.parseHashMode('#day'), 'day')
  assert.equal(modes.parseHashMode('#backtest'), 'backtest')
  assert.equal(modes.parseHashMode('#live'), 'live')
  assert.equal(modes.parseHashMode('#unknown'), null)
  assert.equal(modes.parseHashMode(''), null)
  assert.equal(modes.modeFromHotkey('1'), 'day')
  assert.equal(modes.modeFromHotkey('3'), 'live')
  assert.equal(modes.modeFromHotkey('4'), null)
  assert.equal(modes.modeHash('live'), '#live')
  assert.equal(modes.modeNumber('backtest'), 2)
})

test('formatClock renders the selected time zone', () => {
  const date = new Date('2026-03-11T20:50:00Z')
  assert.equal(time.formatClock(date, 'msk', 'ru'), '23:50:00')
  assert.equal(time.formatClock(date, 'utc', 'ru'), '20:50:00')
  assert.equal(time.formatClock(date, 'msk', 'en'), '23:50:00')
})
