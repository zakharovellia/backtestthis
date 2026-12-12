const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const Module = require('node:module')
const test = require('node:test')
const ts = require('typescript')

const stubs = {
  '@/api/client': { apiClient: {} },
  './client': { apiClient: {} },
  'axios': {
    default: { create: () => ({}) },
    isAxiosError: () => false,
  },
}

const originalLoad = Module._load
Module._load = function stubbedLoad(request, parent, isMain) {
  if (Object.hasOwn(stubs, request)) return stubs[request]
  return originalLoad.call(this, request, parent, isMain)
}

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

const scheduler = loadTs('../src/api/scheduler.ts')

const job = {
  id: '00000000-0000-0000-0000-000000000001',
  system_key: 'quotes.daily_load',
  is_system: true,
  owner: null,
  name: 'Ночная загрузка котировок',
  description: 'Загружает 1min и 1D.',
  job_type: 'quotes.daily_load',
  params: { providers: ['finam'] },
  schedule_kind: 'cron',
  cron_expr: '0 0 3 * * *',
  timezone: 'Europe/Moscow',
  interval_seconds: null,
  run_at: null,
  enabled: true,
  overlap_policy: 'forbid',
  misfire_policy: 'skip',
  timeout_seconds: 1800,
  max_attempts: 3,
  notify_on_failure: false,
  next_run_at: '2026-03-11T00:00:00Z',
  last_run_at: '2026-03-10T00:00:00Z',
  created_at: '2026-03-01T00:00:00Z',
  updated_at: '2026-03-02T00:00:00Z',
}

test('normalizeJobs splits personal and system jobs and drops broken entries', () => {
  const parsed = scheduler.normalizeJobs({
    jobs: [job, { id: ' ' }, 'nope', null],
    system_jobs: [job],
  })
  assert.equal(parsed.jobs.length, 1)
  assert.equal(parsed.systemJobs.length, 1)
  const first = parsed.jobs[0]
  assert.equal(first.systemKey, 'quotes.daily_load')
  assert.equal(first.isSystem, true)
  assert.equal(first.jobType, 'quotes.daily_load')
  assert.deepEqual(first.params, { providers: ['finam'] })
  assert.equal(first.scheduleKind, 'cron')
  assert.equal(first.overlapPolicy, 'forbid')
  assert.equal(first.misfirePolicy, 'skip')
  assert.equal(first.nextRunAt, '2026-03-11T00:00:00Z')
  assert.equal(first.updatedAt, '2026-03-02T00:00:00Z')
})

test('normalizeJobs falls back to safe defaults for unknown enums and garbage', () => {
  const parsed = scheduler.normalizeJobs({
    jobs: [{ ...job, id: 'j2', schedule_kind: 'yearly', overlap_policy: 'x' }],
    system_jobs: 'nope',
  })
  assert.equal(parsed.systemJobs.length, 0)
  const second = parsed.jobs[0]
  assert.equal(second.scheduleKind, 'cron')
  assert.equal(second.overlapPolicy, 'forbid')
  assert.equal(second.misfirePolicy, 'skip')
  assert.equal(second.timezone, 'Europe/Moscow')
  assert.equal(
    scheduler.normalizeJobs({ jobs: [{ ...job, id: 'j3', timezone: '  ' }] }).jobs[0]
      .timezone,
    'UTC',
  )
  assert.deepEqual(scheduler.normalizeJobs(null), { jobs: [], systemJobs: [] })
})

test('normalizeJobTypes reads params_schema and default_params', () => {
  const types = scheduler.normalizeJobTypes({
    types: [
      {
        type: 'quotes.daily_load',
        title: 'Ночная загрузка котировок',
        description: 'desc',
        params_schema: { fields: [{ key: 'providers', type: 'string_array', required: false }] },
        default_params: { providers: [] },
        min_interval_seconds: 3600,
        timeout_seconds: 1800,
        max_attempts: 3,
      },
      { id: 'no-type' },
    ],
  })
  assert.equal(types.length, 1)
  const first = types[0]
  assert.equal(first.type, 'quotes.daily_load')
  assert.deepEqual(first.paramsSchemaFields, [
    { key: 'providers', kind: 'string_array', required: false },
  ])
  assert.deepEqual(first.defaultParams, { providers: [] })
  assert.equal(first.minIntervalSeconds, 3600)
  assert.deepEqual(scheduler.normalizeJobTypes({ types: 'nope' }), [])
})

test('normalizeJobRuns reads run entries and drops bodies without ids', () => {
  const runs = scheduler.normalizeJobRuns({
    runs: [
      {
        id: 'r1',
        job_id: '00000000-0000-0000-0000-000000000001',
        status: 'error',
        attempt: 2,
        trigger: 'manual',
        scheduled_for: null,
        started_at: '2026-03-10T00:00:00Z',
        finished_at: '2026-03-10T00:01:00Z',
        error: 'провайдер недоступен',
        result: { bars: 42 },
        created_at: '2026-03-10T00:00:00Z',
      },
      { id: 'r2' },
    ],
  })
  assert.equal(runs.length, 1)
  const first = runs[0]
  assert.equal(first.status, 'error')
  assert.equal(first.trigger, 'manual')
  assert.equal(first.attempt, 2)
  assert.equal(first.error, 'провайдер недоступен')
  assert.deepEqual(first.result, { bars: 42 })
  assert.deepEqual(scheduler.normalizeJobRuns({ runs: null }), [])
  assert.deepEqual(scheduler.normalizeJobRuns({ runs: [{ status: 'weird' }] }), [])
})
