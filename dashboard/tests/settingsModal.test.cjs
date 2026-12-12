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

test('normalizeSettings fills every field for legacy storage', () => {
  const normalized = settings.normalizeSettings({
    chartStyle: 'line',
    timezone: 'utc',
    density: 'compact',
  })
  assert.equal(normalized.chartStyle, 'line')
  assert.equal(normalized.timezone, 'utc')
  assert.equal(normalized.density, 'compact')
  assert.equal(normalized.motion, true)
  assert.equal(normalized.riskToBacktest, true)
  assert.equal('keys' in normalized, false)
  assert.equal('risk' in normalized, false)
  assert.equal('maxDailyLoss' in normalized, false)
  assert.equal('maxPositions' in normalized, false)
  assert.equal('schedules' in normalized, false)
  assert.equal('loadLog' in normalized, false)
  assert.deepEqual(normalized.conn, {
    finam: { ok: false, at: null },
    hyperliquid: { ok: false, at: null },
  })
})

test('normalizeSettings rejects unknown enums', () => {
  const normalized = settings.normalizeSettings({
    motion: 'yes',
    maxPositions: 'many',
    maxDailyLoss: null,
    risk: { finam: 'high' },
    conn: { finam: null },
  })
  assert.equal(normalized.motion, true)
  assert.equal('risk' in normalized, false)
  assert.equal('maxDailyLoss' in normalized, false)
  assert.equal('maxPositions' in normalized, false)
  assert.deepEqual(normalized.conn.finam, { ok: false, at: null })
  assert.equal('keys' in normalized, false)
})

test('normalizeSettings ignores removed local risk keys from legacy storage', () => {
  const normalized = settings.normalizeSettings({
    chartStyle: 'line',
    risk: { finam: 4.5, hyperliquid: 2 },
    maxDailyLoss: 7,
    maxPositions: 12,
    riskToBacktest: false,
  })
  assert.equal(normalized.chartStyle, 'line')
  assert.equal(normalized.riskToBacktest, false)
  assert.equal('risk' in normalized, false)
  assert.equal('maxDailyLoss' in normalized, false)
  assert.equal('maxPositions' in normalized, false)
  const serialized = JSON.stringify(normalized)
  assert.equal(serialized.includes('maxDailyLoss'), false)
  assert.equal(serialized.includes('maxPositions'), false)
})

test('normalizeSettings drops provider credentials kept by the legacy schema', () => {
  const normalized = settings.normalizeSettings({
    keys: {
      finam: { token: 'fnm_live_secret', accountId: '1234567' },
      hyperliquid: { address: '0xabc', apiKey: '0xagent_secret', network: 'testnet' },
    },
  })
  assert.equal('keys' in normalized, false)
  const serialized = JSON.stringify(normalized)
  assert.equal(serialized.includes('fnm_live_secret'), false)
  assert.equal(serialized.includes('0xagent_secret'), false)
})

test('riskMoney converts a percent of equity into money', () => {
  assert.equal(settings.riskMoney(1_256_960, 1), 12_569.6)
  assert.ok(Math.abs(settings.riskMoney(48_382.3, 0.5) - 241.9115) < 1e-9)
  assert.equal(settings.riskMoney(1000, 0), 0)
})
