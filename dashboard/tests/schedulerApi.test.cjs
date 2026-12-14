const assert = require('node:assert/strict')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')

/**
 * Records every request the API layer makes. Axios itself is replaced, so
 * these tests assert the URL, the method and the exact JSON body each
 * dashboard action sends to the scheduler contract.
 */
function recorder() {
  const calls = []
  const replies = new Map()
  const client = {
    async get(url, config) {
      calls.push({ method: 'get', url, config })
      return reply(url)
    },
    async post(url, body, config) {
      calls.push({ method: 'post', url, body, config })
      return reply(url)
    },
    async put(url, body, config) {
      calls.push({ method: 'put', url, body, config })
      return reply(url)
    },
  }
  function reply(url) {
    if (!replies.has(url)) throw new Error(`unexpected request to ${url}`)
    const factory = replies.get(url)
    const value = typeof factory === 'function' ? factory() : factory
    if (value instanceof Error) throw value
    return { data: value }
  }
  return {
    client,
    calls,
    on(url, value) {
      replies.set(url, value)
      return this
    },
  }
}

function loadApi() {
  const fake = recorder()
  const { load } = createLoader()
  const api = load('api/scheduler.ts', { './client': { apiClient: fake.client } })
  return { api, fake }
}

function jobBody(overrides = {}) {
  return {
    id: 'job-1',
    name: 'Загрузка котировок с Finam',
    description: '',
    job_type: 'quotes.finam',
    params: { symbols: [], depth_mode: 'max', depth_days: 30 },
    schedule_kind: 'cron',
    cron_expr: '0 20 0 * * *',
    timezone: 'Europe/Moscow',
    interval_seconds: null,
    run_at: null,
    enabled: true,
    is_system: true,
    overlap_policy: 'forbid',
    misfire_policy: 'run_once',
    timeout_seconds: 3600,
    max_attempts: 3,
    next_run_at: '2026-03-11T21:20:00Z',
    last_run_at: null,
    created_at: '2026-03-01T00:00:00Z',
    updated_at: '2026-03-02T00:00:00Z',
    ...overrides,
  }
}

function runBody(overrides = {}) {
  return {
    id: 'run-1',
    job_id: 'job-1',
    status: 'running',
    trigger: 'manual',
    attempt: 1,
    scheduled_for: null,
    started_at: '2026-03-10T00:00:10Z',
    finished_at: null,
    error: null,
    error_details: {},
    result: {},
    progress: {
      total_instruments: 3,
      processed_instruments: 1,
      candles_loaded: 120,
      current_symbol: 'BTCUSDT',
      message: '',
    },
    checkpoint: { processed: 1, candles: 120, symbol: 'BTCUSDT', bars: null },
    worker_id: 'maintenance-1',
    heartbeat_at: '2026-03-10T00:01:10Z',
    lease_until: '2026-03-10T00:03:10Z',
    created_at: '2026-03-10T00:00:00Z',
    ...overrides,
  }
}

test('SetJobEnabled posts the job id with the target enabled flag', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/SetJobEnabled', jobBody({ enabled: false }))
  const saved = await api.setJobEnabled('job-1', false)
  assert.deepEqual(fake.calls, [
    { method: 'post', url: '/api/SetJobEnabled', body: { id: 'job-1', enabled: false }, config: undefined },
  ])
  assert.equal(saved.enabled, false)
  assert.equal(saved.id, 'job-1')

  fake.calls.length = 0
  fake.on('/api/SetJobEnabled', jobBody({ enabled: true }))
  await api.setJobEnabled('job-1', true)
  assert.deepEqual(fake.calls[0].body, { id: 'job-1', enabled: true })
})

test('SetJobEnabled refuses a body without a job so the list cannot show a ghost', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/SetJobEnabled', { ok: true })
  await assert.rejects(() => api.setJobEnabled('job-1', true), /unexpected body/)
})

test('RunJobNow posts the id and returns the pending run id it started', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/RunJobNow', { id: 'job-1', run_id: 'run-9', status: 'pending' })
  const result = await api.runJobNow('job-1')
  assert.deepEqual(fake.calls[0], {
    method: 'post',
    url: '/api/RunJobNow',
    body: { id: 'job-1' },
    config: undefined,
  })
  assert.deepEqual(result, { id: 'job-1', runId: 'run-9', status: 'pending' })
  fake.on('/api/RunJobNow', { status: 'pending' })
  await assert.rejects(() => api.runJobNow('job-1'), /unexpected body/)
})

test('CancelJobRun sends the run id, not the job id, and reads the cancelled run', async () => {
  const { api, fake } = loadApi()
  fake.on(
    '/api/CancelJobRun',
    runBody({ status: 'cancelled', finished_at: '2026-03-10T00:02:00Z' }),
  )
  const cancelled = await api.cancelJobRun('run-1')
  assert.deepEqual(fake.calls[0].body, { id: 'run-1' })
  assert.equal(cancelled.status, 'cancelled')
  assert.equal(cancelled.id, 'run-1')
  assert.equal(cancelled.finishedAt, '2026-03-10T00:02:00Z')
})

test('FetchRun asks for ?id=<run_id> and parses live progress', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/FetchRun', runBody())
  const run = await api.fetchRun('run-1')
  assert.equal(fake.calls[0].method, 'get')
  assert.equal(fake.calls[0].url, '/api/FetchRun')
  assert.deepEqual(fake.calls[0].config, { params: { id: 'run-1' } })
  assert.deepEqual(run.progress, {
    totalInstruments: 3,
    processedInstruments: 1,
    candlesLoaded: 120,
    currentSymbol: 'BTCUSDT',
    message: '',
  })
  assert.equal(run.workerId, 'maintenance-1')
  assert.equal(run.heartbeatAt, '2026-03-10T00:01:10Z')
  assert.equal(run.leaseUntil, '2026-03-10T00:03:10Z')
})

test('FetchRun surfaces the error_details the executor writes', async () => {
  const { api, fake } = loadApi()
  fake.on(
    '/api/FetchRun',
    runBody({
      status: 'error',
      error: 'загрузчик упал',
      error_details: { code: 'handler_failed', job_type: 'quotes.finam', message: 'timeout of 30s' },
    }),
  )
  const run = await api.fetchRun('run-1')
  assert.deepEqual(run.errorDetails, {
    code: 'handler_failed',
    jobType: 'quotes.finam',
    message: 'timeout of 30s',
  })
  assert.equal(run.error, 'загрузчик упал')
})

test('FetchRun rejects a body without a run id', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/FetchRun', { status: 'running' })
  await assert.rejects(() => api.fetchRun('run-1'), /unexpected body/)
})

test('CreateJob sends the quote params with depth_mode "max" for a full backfill', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/CreateJob', jobBody({ is_system: false }))
  const payload = {
    name: 'Полная заливка Bybit',
    description: '',
    job_type: 'quotes.bybit',
    params: { symbols: [], depth_mode: 'max', depth_days: 30 },
    schedule_kind: 'interval',
    interval_seconds: 3600,
    enabled: true,
    overlap_policy: 'forbid',
    misfire_policy: 'run_once',
  }
  const created = await api.createJob(payload)
  assert.deepEqual(fake.calls[0], {
    method: 'post',
    url: '/api/CreateJob',
    body: payload,
    config: undefined,
  })
  assert.deepEqual(fake.calls[0].body.params, {
    symbols: [],
    depth_mode: 'max',
    depth_days: 30,
  })
  assert.equal(created.isSystem, false)
})

test('CreateJob sends a symbols list when the admin narrows the load', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/CreateJob', jobBody({ is_system: false }))
  const payload = {
    name: 'Догрузка BTC',
    job_type: 'quotes.hyperliquid',
    params: { symbols: ['BTC', 'ETH'], depth_mode: 'days', depth_days: 7 },
    schedule_kind: 'once',
    run_at: '2026-03-11T00:00:00.000Z',
    timezone: 'Europe/Moscow',
    enabled: true,
    overlap_policy: 'forbid',
    misfire_policy: 'skip',
  }
  await api.createJob(payload)
  assert.deepEqual(fake.calls[0].body, payload)
  assert.deepEqual(fake.calls[0].body.params.symbols, ['BTC', 'ETH'])
  assert.equal(fake.calls[0].body.schedule_kind, 'once')
})

test('UpdateJob sends the optimistic lock and the schedule patch', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/UpdateJob', jobBody({ is_system: false, interval_seconds: 7200 }))
  const payload = {
    id: 'job-1',
    updated_at: '2026-03-02T00:00:00Z',
    schedule_kind: 'interval',
    interval_seconds: 7200,
    params: { symbols: [], depth_mode: 'max', depth_days: 30 },
  }
  const saved = await api.updateJob(payload)
  assert.deepEqual(fake.calls[0], {
    method: 'put',
    url: '/api/UpdateJob',
    body: payload,
    config: undefined,
  })
  assert.equal(saved.intervalSeconds, 7200)
})

test('DeleteJob posts the id and tolerates the 204 body', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/DeleteJob', '')
  await api.deleteJob('job-1')
  // deleteJob ignores the body: the endpoint always answers 204.
  assert.equal(fake.calls.length, 1)
  assert.equal(fake.calls[0].method, 'post')
  assert.equal(fake.calls[0].url, '/api/DeleteJob')
  assert.deepEqual(fake.calls[0].body, { id: 'job-1' })
})

test('FetchJobRuns sends only the filters it has and parses the page', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/FetchJobRuns', { runs: [runBody()], total: 1 })
  const page = await api.fetchJobRuns({ jobId: 'job-1', limit: 10 })
  assert.deepEqual(fake.calls[0], {
    method: 'get',
    url: '/api/FetchJobRuns',
    config: { params: { job_id: 'job-1', limit: 10 } },
  })
  assert.equal(page.length, 1)
  assert.equal(page[0].progress.currentSymbol, 'BTCUSDT')

  fake.calls.length = 0
  await api.fetchJobRuns({ jobId: 'job-1', status: 'error', limit: 10, offset: 10 })
  assert.deepEqual(fake.calls[0].config, {
    params: { job_id: 'job-1', status: 'error', limit: 10, offset: 10 },
  })
})

test('FetchJobs parses the quote jobs with their scheduler flags', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/FetchJobs', {
    jobs: [],
    system_jobs: [
      jobBody({ id: 'job-bybit', job_type: 'quotes.bybit', schedule_kind: 'interval', cron_expr: null, interval_seconds: 3600, timezone: 'UTC' }),
    ],
  })
  const response = await api.fetchJobs()
  assert.equal(response.jobs.length, 0)
  assert.equal(response.systemJobs.length, 1)
  const quote = response.systemJobs[0]
  assert.equal(quote.jobType, 'quotes.bybit')
  assert.equal(quote.scheduleKind, 'interval')
  assert.equal(quote.intervalSeconds, 3600)
  assert.equal(quote.misfirePolicy, 'run_once')
  assert.equal(quote.params.depth_mode, 'max')
})
