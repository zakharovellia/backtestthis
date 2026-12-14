const assert = require('node:assert/strict')
const path = require('node:path')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')

const { load } = createLoader()

const scheduler = load('api/scheduler.ts')
const runs = load('settings/jobRuns.ts')

const QUOTE_TYPE = {
  type: 'quotes.bybit',
  title: 'Загрузка котировок с Bybit',
  description: 'Догружает минутные и дневные котировки.',
  params_schema: {
    fields: [
      { key: 'symbols', type: 'string_array', required: false },
      { key: 'depth_mode', type: 'string', required: false },
      { key: 'depth_days', type: 'int', required: false },
    ],
  },
  default_params: { symbols: [], depth_mode: 'days', depth_days: 30 },
  min_interval_seconds: 60,
  timeout_seconds: 3600,
  max_attempts: 3,
  maintenance: true,
}

function job(overrides = {}) {
  return {
    id: '00000000-0000-0000-0000-000000000001',
    system_key: 'quotes.bybit',
    is_system: true,
    owner: null,
    name: 'Загрузка котировок с Bybit',
    description: 'Догружает минутные и дневные котировки.',
    job_type: 'quotes.bybit',
    params: { symbols: [], depth_mode: 'days', depth_days: 30 },
    schedule_kind: 'interval',
    cron_expr: null,
    timezone: 'UTC',
    interval_seconds: 3600,
    run_at: null,
    enabled: true,
    overlap_policy: 'forbid',
    misfire_policy: 'run_once',
    timeout_seconds: 3600,
    max_attempts: 3,
    next_run_at: '2026-03-11T00:00:00Z',
    last_run_at: '2026-03-10T00:00:00Z',
    created_at: '2026-03-01T00:00:00Z',
    updated_at: '2026-03-02T00:00:00Z',
    ...overrides,
  }
}

function run(overrides = {}) {
  return {
    id: 'run-1',
    job_id: '00000000-0000-0000-0000-000000000001',
    status: 'running',
    trigger: 'manual',
    attempt: 2,
    scheduled_for: null,
    started_at: '2026-03-10T00:00:10Z',
    finished_at: null,
    error: null,
    error_details: {},
    result: {},
    progress: {},
    checkpoint: {},
    worker_id: 'worker-a',
    heartbeat_at: '2026-03-10T00:01:10Z',
    lease_until: '2026-03-10T00:03:10Z',
    created_at: '2026-03-10T00:00:00Z',
    ...overrides,
  }
}

const PROGRESS = {
  total_instruments: 40,
  processed_instruments: 10,
  candles_loaded: 1234,
  current_symbol: 'BTCUSDT',
  message: '',
}

test('normalizeJobTypes keeps the maintenance flag the backend exposes', () => {
  const types = scheduler.normalizeJobTypes({
    types: [QUOTE_TYPE, { ...QUOTE_TYPE, type: 'quotes.backfill', maintenance: false }],
  })
  assert.equal(types.length, 2)
  assert.equal(types[0].maintenance, true)
  assert.equal(types[1].maintenance, false)
  assert.deepEqual(types[0].paramsSchemaFields, [
    { key: 'symbols', kind: 'string_array', required: false },
    { key: 'depth_mode', kind: 'string', required: false },
    { key: 'depth_days', kind: 'int', required: false },
  ])
  // A registry without the flag parses as non-maintenance rather than breaking.
  const legacy = scheduler.normalizeJobTypes({
    types: [{ ...QUOTE_TYPE, maintenance: undefined }],
  })
  assert.equal(legacy[0].maintenance, false)
})

test('normalizeJobRun reads live progress, checkpoint, lease and error details', () => {
  const parsed = scheduler.normalizeJobRun(
    run({
      progress: PROGRESS,
      checkpoint: { processed: 10, candles: 1234, symbol: 'BTCUSDT', bars: null },
      error_details: { code: 'handler_failed', job_type: 'quotes.bybit', message: 'boom' },
      result: { loader: 'bybit', loaded: 10 },
    }),
  )
  assert.deepEqual(parsed.progress, {
    totalInstruments: 40,
    processedInstruments: 10,
    candlesLoaded: 1234,
    currentSymbol: 'BTCUSDT',
    message: '',
  })
  assert.deepEqual(parsed.checkpoint, {
    processed: 10,
    candles: 1234,
    symbol: 'BTCUSDT',
    bars: null,
  })
  assert.deepEqual(parsed.errorDetails, {
    code: 'handler_failed',
    jobType: 'quotes.bybit',
    message: 'boom',
  })
  assert.deepEqual(parsed.result, { loader: 'bybit', loaded: 10 })
  assert.equal(parsed.workerId, 'worker-a')
  assert.equal(parsed.heartbeatAt, '2026-03-10T00:01:10Z')
  assert.equal(parsed.leaseUntil, '2026-03-10T00:03:10Z')
  assert.equal(parsed.attempt, 2)
  assert.equal(parsed.trigger, 'manual')
})

test('an empty jsonb body from the API parses as empty progress and details', () => {
  // The handlers answer `{}` for every empty jsonb column.
  const parsed = scheduler.normalizeJobRun(
    run({ progress: {}, checkpoint: {}, error_details: {}, result: {} }),
  )
  assert.deepEqual(parsed.progress, {
    totalInstruments: 0,
    processedInstruments: 0,
    candlesLoaded: 0,
    currentSymbol: '',
    message: '',
  })
  assert.deepEqual(parsed.errorDetails, { code: '', jobType: '', message: '' })
  assert.deepEqual(parsed.checkpoint, {})
  assert.deepEqual(parsed.result, {})
})

test('progress counters reject non-numeric and negative values instead of printing NaN', () => {
  const parsed = scheduler.normalizeProgress({
    total_instruments: 'many',
    processed_instruments: -3,
    candles_loaded: Number.NaN,
    current_symbol: '  ',
    message: 42,
  })
  assert.deepEqual(parsed, {
    totalInstruments: 0,
    processedInstruments: 0,
    candlesLoaded: 0,
    currentSymbol: '',
    message: '',
  })
  assert.equal(scheduler.normalizeProgress(null).totalInstruments, 0)
  assert.equal(
    scheduler.normalizeProgress({ total_instruments: 12.9 }).totalInstruments,
    12,
  )
})

test('normalizeJob carries the last run with its progress', () => {
  const parsed = scheduler.normalizeJob(job({ last_run: run({ progress: PROGRESS }) }))
  assert.equal(parsed.lastRun.status, 'running')
  assert.equal(parsed.lastRun.progress.processedInstruments, 10)
  assert.equal(parsed.lastRun.progress.totalInstruments, 40)
  assert.equal(parsed.lastRun.progress.currentSymbol, 'BTCUSDT')
})

test('RUN_FILTER_STATUSES covers every run status the API documents', () => {
  assert.deepEqual([...runs.RUN_FILTER_STATUSES].sort(), [
    'cancelled',
    'error',
    'pending',
    'running',
    'success',
    'timeout',
  ])
})

test('only pending and running runs count as active, which is what drives polling', () => {
  for (const status of ['pending', 'running']) {
    assert.equal(runs.isActiveRunStatus(status), true, `${status} must poll`)
  }
  for (const status of ['success', 'error', 'timeout', 'cancelled']) {
    assert.equal(runs.isActiveRunStatus(status), false, `${status} must not poll`)
  }
})

test('mergeRun replaces in place and prepends a run the list lacks', () => {
  const first = scheduler.normalizeJobRun(run({ id: 'a', status: 'pending' }))
  const second = scheduler.normalizeJobRun(run({ id: 'b', status: 'success' }))
  const list = [first, second]

  const updated = scheduler.normalizeJobRun(run({ id: 'a', status: 'running' }))
  const merged = runs.mergeRun(list, updated)
  assert.deepEqual(
    merged.map((item) => [item.id, item.status]),
    [
      ['a', 'running'],
      ['b', 'success'],
    ],
  )
  const fresh = scheduler.normalizeJobRun(run({ id: 'c', status: 'pending' }))
  assert.deepEqual(
    runs.mergeRun(list, fresh).map((item) => item.id),
    ['c', 'a', 'b'],
  )
  // A run the list lacks goes to the front, so the newest is always first.
  assert.deepEqual(
    runs.mergeRuns(list, [updated, fresh]).map((item) => item.id),
    ['c', 'a', 'b'],
  )
})

test('appendRuns adds the next history page without duplicating rows', () => {
  const first = scheduler.normalizeJobRun(run({ id: 'a' }))
  const second = scheduler.normalizeJobRun(run({ id: 'b' }))
  const third = scheduler.normalizeJobRun(run({ id: 'c' }))
  assert.deepEqual(
    runs.appendRuns([first, second], [second, third]).map((item) => item.id),
    ['a', 'b', 'c'],
  )
})

test('progressPercent is null until the executor reports a total, then 0..100', () => {
  assert.equal(
    runs.progressPercent({
      totalInstruments: 0,
      processedInstruments: 3,
      candlesLoaded: 0,
      currentSymbol: '',
      message: '',
    }),
    null,
  )
  assert.equal(
    runs.progressPercent({
      totalInstruments: 40,
      processedInstruments: 10,
      candlesLoaded: 0,
      currentSymbol: '',
      message: '',
    }),
    25,
  )
  // A counter past the total clamps instead of drawing a bar wider than 100%.
  assert.equal(
    runs.progressPercent({
      totalInstruments: 4,
      processedInstruments: 9,
      candlesLoaded: 0,
      currentSymbol: '',
      message: '',
    }),
    100,
  )
})

test('hasProgress separates a silent pending run from one that reported', () => {
  const silent = {
    totalInstruments: 0,
    processedInstruments: 0,
    candlesLoaded: 0,
    currentSymbol: '',
    message: '',
  }
  assert.equal(runs.hasProgress(silent), false)
  assert.equal(runs.hasProgress({ ...silent, currentSymbol: 'BTCUSDT' }), true)
  assert.equal(runs.hasProgress({ ...silent, message: 'лимит провайдера' }), true)
  assert.equal(runs.hasProgress({ ...silent, candlesLoaded: 1 }), true)
})

test('jsonSummary flattens the executor jsonb without printing nested objects', () => {
  assert.equal(
    runs.jsonSummary({ loader: 'bybit', loaded: 10, throttle: false }),
    'loader=bybit · loaded=10 · throttle=false',
  )
  assert.equal(runs.jsonSummary({ nested: { a: 1 }, empty: '', blank: null }), '')
  assert.equal(runs.jsonSummary({ symbols: ['BTCUSDT', 'ETHUSDT'] }), 'symbols=BTCUSDT, ETHUSDT')
  assert.equal(runs.jsonSummary({}), '')
})

test('runErrorText prefers error_details over the plain error line', () => {
  const withDetails = scheduler.normalizeJobRun(
    run({
      status: 'error',
      error: 'handler failed',
      error_details: { code: 'handler_failed', job_type: 'quotes.finam', message: 'провайдер недоступен' },
    }),
  )
  assert.equal(
    runs.runErrorText(withDetails),
    'handler_failed · провайдер недоступен',
  )
  const plain = scheduler.normalizeJobRun(
    run({ status: 'error', error: 'handler failed', error_details: {} }),
  )
  assert.equal(runs.runErrorText(plain), 'handler failed')
  const clean = scheduler.normalizeJobRun(run({ status: 'success', error_details: {} }))
  assert.equal(runs.runErrorText(clean), '')
})

test('runResultText and runCheckpointText render the executor bodies', () => {
  const parsed = scheduler.normalizeJobRun(
    run({ result: { loader: 'finam', instruments: 3, candles: 120 } }),
  )
  assert.equal(runs.runResultText(parsed), 'loader=finam · instruments=3 · candles=120')
  assert.equal(runs.runCheckpointText(parsed), '')
  const withCheckpoint = scheduler.normalizeJobRun(
    run({ checkpoint: { processed: 2, candles: 40, symbol: 'SBER' } }),
  )
  assert.equal(
    runs.runCheckpointText(withCheckpoint),
    'processed=2 · candles=40 · symbol=SBER',
  )
})

test('runTimestamp picks the most specific timestamp a run carries', () => {
  assert.equal(
    runs.runTimestamp(scheduler.normalizeJobRun(run({ finished_at: '2026-03-10T02:00:00Z' }))),
    '2026-03-10T02:00:00Z',
  )
  assert.equal(
    runs.runTimestamp(scheduler.normalizeJobRun(run({ finished_at: null }))),
    '2026-03-10T00:00:10Z',
  )
  assert.equal(
    runs.runTimestamp(
      scheduler.normalizeJobRun(run({ finished_at: null, started_at: null })),
    ),
    '2026-03-10T00:00:00Z',
  )
})

test('quote job helpers recognise the three maintenance loaders', () => {
  assert.equal(runs.quoteProviderOf('quotes.finam'), 'finam')
  assert.equal(runs.quoteProviderOf('quotes.bybit'), 'bybit')
  assert.equal(runs.quoteProviderOf('quotes.hyperliquid'), 'hyperliquid')
  assert.equal(runs.quoteProviderOf('quotes.backfill'), null)
  assert.equal(runs.isQuoteJob({ jobType: 'quotes.bybit' }), true)
  assert.equal(runs.isQuoteJob({ jobType: 'quotes.freshness.crypto' }), false)
})

test('runStatusBadge and its translation key follow the status', () => {
  assert.equal(runs.runStatusBadge('success'), 'badge long')
  assert.equal(runs.runStatusBadge('error'), 'badge short')
  assert.equal(runs.runStatusBadge('timeout'), 'badge short')
  assert.equal(runs.runStatusBadge('running'), 'badge blue')
  assert.equal(runs.runStatusBadge('pending'), 'badge gray')
  assert.equal(runs.runStatusBadge('cancelled'), 'badge gray')
  assert.equal(runs.runStatusKey('pending'), 'set.sch.st.pending')
  assert.equal(runs.runTriggerKey('manual'), 'set.sch.trigger.manual')
  assert.equal(runs.runTriggerKey('schedule'), 'set.sch.trigger.schedule')
})

test('the monitor and the source agree on where each endpoint lives', () => {
  // Contract check against backend/internal/backend/scheduler/handlers.go.
  const source = require('node:fs').readFileSync(
    path.resolve(__dirname, '../src/api/scheduler.ts'),
    'utf8',
  )
  for (const endpoint of [
    '/api/FetchJobTypes',
    '/api/FetchJobs',
    '/api/CreateJob',
    '/api/UpdateJob',
    '/api/DeleteJob',
    '/api/SetJobEnabled',
    '/api/RunJobNow',
    '/api/CancelJobRun',
    '/api/FetchJobRuns',
    '/api/FetchRun',
  ]) {
    assert.match(source, new RegExp(endpoint), `missing ${endpoint}`)
  }
})
