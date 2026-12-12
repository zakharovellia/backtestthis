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

const originalLoad = Module._load
const fakeClient = {
  apiClient: {
    get: async () => ({ data: {} }),
    post: async () => ({ data: {} }),
    put: async () => ({ data: {} }),
  },
}
Module._load = function (request, parent, isMain) {
  if (
    request === './client' &&
    parent &&
    typeof parent.filename === 'string' &&
    parent.filename.endsWith(`api${path.sep}strategies.ts`)
  ) {
    return fakeClient
  }
  return originalLoad.call(this, request, parent, isMain)
}
const api = loadTs('../src/api/strategies.ts')
Module._load = originalLoad

test('parseStrategy reads the FetchStrategies contract', () => {
  const parsed = api.parseStrategy({
    id: 'abc',
    name: 'Krechetov Waves',
    description: 'волны',
    owner: 'aska',
    is_public: true,
    active_version_hash: 'a'.repeat(64),
    islivetradingon: true,
    isexecutionon: false,
    isactive: true,
  })
  assert.equal(parsed.id, 'abc')
  assert.equal(parsed.name, 'Krechetov Waves')
  assert.equal(parsed.owner, 'aska')
  assert.equal(parsed.is_public, true)
  assert.equal(parsed.active_version_hash, 'a'.repeat(64))
  assert.equal(parsed.islivetradingon, true)
  assert.equal(parsed.isexecutionon, false)
})

test('parseStrategy defaults flags and system owner, rejects a missing id', () => {
  const parsed = api.parseStrategy({ id: 'x', name: 'System' })
  assert.equal(parsed.owner, null)
  assert.equal(parsed.is_public, false)
  assert.equal(parsed.islivetradingon, false)
  assert.equal(parsed.isactive, true)
  assert.equal(api.parseStrategy({ name: 'no id' }), null)
  assert.equal(api.parseStrategy(null), null)
})

test('parseStrategyGeneration reads a completed draft with both param sections', () => {
  const parsed = api.parseStrategyGeneration({
    task_id: 'task-1',
    status: 'done',
    attempt: 2,
    max_attempts: 3,
    created_at: '2026-03-10T10:00:00Z',
    expires_at: '2026-03-11T10:00:00Z',
    draft: {
      name: 'Идея',
      description: 'тест',
      source: 'return 1',
      timeframes: ['H1'],
      warmup_bars: 30,
      strategy_params_schema: [{ name: 'lookback', type: 'number', default: 30 }],
      indicators: [{ alias: 'wiggle', indicator: 'krechetov_waves', params: { n: 3 }, ordinal: 1 }],
    },
    error: null,
  })
  assert.equal(parsed.taskId, 'task-1')
  assert.equal(parsed.status, 'done')
  assert.equal(parsed.attempt, 2)
  assert.equal(parsed.maxAttempts, 3)
  assert.equal(parsed.draft.name, 'Идея')
  assert.equal(parsed.draft.source, 'return 1')
  assert.deepEqual(parsed.draft.timeframes, ['H1'])
  assert.equal(parsed.draft.warmupBars, 30)
  assert.equal(parsed.draft.strategySchema.length, 1)
  assert.equal(parsed.draft.strategySchema[0].name, 'lookback')
  assert.equal(parsed.draft.strategySchema[0].defaultValue, 30)
  assert.equal(parsed.draft.indicators.length, 1)
  assert.equal(parsed.draft.indicators[0].alias, 'wiggle')
  assert.equal(parsed.error, null)
})

test('parseStrategyGeneration surfaces a generator error without a draft', () => {
  const parsed = api.parseStrategyGeneration({
    task_id: 'task-2',
    status: 'error',
    attempt: 3,
    max_attempts: 3,
    draft: null,
    error: { kind: 'sandbox_error', detail: 'luau syntax', attempts_log: ['a', 'b'] },
  })
  assert.equal(parsed.draft, null)
  assert.equal(parsed.error.kind, 'sandbox_error')
  assert.equal(parsed.error.detail, 'luau syntax')
  assert.equal(parsed.error.attemptsLog.length, 2)
})

test('parseStrategyGeneration rejects a payload without a task id', () => {
  assert.equal(api.parseStrategyGeneration({ status: 'pending' }), null)
  assert.equal(api.parseStrategyGeneration(undefined), null)
})

test('parseStrategyIndicators tolerates both response shapes', () => {
  const wrapped = api.parseStrategyIndicators({
    indicators: [{ alias: 'a', indicator: 'EMA', params: { period: 9 } }],
  })
  assert.equal(wrapped.length, 1)
  assert.equal(wrapped[0].indicator, 'EMA')
  assert.equal(wrapped[0].ordinal, 0)
  const bare = api.parseStrategyIndicators([{ alias: 'b', indicator: 'SMA' }])
  assert.deepEqual(bare.map((item) => item.alias), ['b'])
  assert.deepEqual(api.parseStrategyIndicators(null), [])
})
