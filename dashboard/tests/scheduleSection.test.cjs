const assert = require('node:assert/strict')
const test = require('node:test')
const { createBackend, renderSchedule } = require('./support/renderSection.cjs')
const { createLoader } = require('./support/tsx.cjs')

const QUOTE_TYPES = [
  {
    type: 'quotes.finam',
    title: 'Загрузка котировок с Finam',
    description: 'Догружает минутные и дневные котировки MOEX.',
    paramsSchemaFields: [
      { key: 'symbols', kind: 'string_array', required: false },
      { key: 'depth_mode', kind: 'string', required: false },
      { key: 'depth_days', kind: 'int', required: false },
    ],
    defaultParams: { symbols: [], depth_mode: 'days', depth_days: 30 },
    minIntervalSeconds: 60,
    timeoutSeconds: 3600,
    maxAttempts: 3,
    maintenance: true,
  },
  {
    type: 'quotes.bybit',
    title: 'Загрузка котировок с Bybit',
    description: 'Догружает минутные и дневные котировки Bybit.',
    paramsSchemaFields: [
      { key: 'symbols', kind: 'string_array', required: false },
      { key: 'depth_mode', kind: 'string', required: false },
      { key: 'depth_days', kind: 'int', required: false },
    ],
    defaultParams: { symbols: [], depth_mode: 'days', depth_days: 30 },
    minIntervalSeconds: 60,
    timeoutSeconds: 3600,
    maxAttempts: 3,
    maintenance: true,
  },
  {
    type: 'quotes.hyperliquid',
    title: 'Загрузка котировок с Hyperliquid',
    description: 'Догружает минутные и дневные котировки Hyperliquid.',
    paramsSchemaFields: [
      { key: 'symbols', kind: 'string_array', required: false },
      { key: 'depth_mode', kind: 'string', required: false },
      { key: 'depth_days', kind: 'int', required: false },
    ],
    defaultParams: { symbols: [], depth_mode: 'days', depth_days: 30 },
    minIntervalSeconds: 60,
    timeoutSeconds: 3600,
    maxAttempts: 3,
    maintenance: true,
  },
  {
    type: 'quotes.backfill',
    title: 'Догрузка истории котировок',
    description: 'Догружает недостающую историю по расписанию.',
    paramsSchemaFields: [],
    defaultParams: {},
    minIntervalSeconds: 60,
    timeoutSeconds: 3600,
    maxAttempts: 3,
    maintenance: false,
  },
]

const PROVIDERS = [
  { code: 'finam', name: 'Finam' },
  { code: 'bybit', name: 'Bybit' },
  { code: 'hyperliquid', name: 'Hyperliquid' },
]

function quoteJob(overrides = {}) {
  return {
    id: 'job-bybit',
    systemKey: 'quotes.bybit',
    isSystem: true,
    owner: null,
    name: 'Загрузка котировок с Bybit',
    description: 'Догружает минутные и дневные котировки Bybit.',
    jobType: 'quotes.bybit',
    params: { symbols: [], depth_mode: 'days', depth_days: 30 },
    scheduleKind: 'interval',
    cronExpr: null,
    timezone: 'UTC',
    intervalSeconds: 3600,
    runAt: null,
    enabled: true,
    overlapPolicy: 'forbid',
    misfirePolicy: 'run_once',
    timeoutSeconds: 3600,
    maxAttempts: 3,
    nextRunAt: '2026-03-11T01:00:00Z',
    lastRunAt: '2026-03-10T00:00:00Z',
    lastRun: null,
    createdAt: '2026-03-01T00:00:00Z',
    updatedAt: '2026-03-02T00:00:00Z',
    ...overrides,
  }
}

function otherJob(overrides = {}) {
  return quoteJob({
    id: 'job-backfill',
    systemKey: 'quotes.backfill',
    name: 'Догрузка истории котировок',
    jobType: 'quotes.backfill',
    params: {},
    scheduleKind: 'cron',
    cronExpr: '0 0 3 * * *',
    intervalSeconds: null,
    nextRunAt: '2026-03-11T00:00:00Z',
    ...overrides,
  })
}

function runView(overrides = {}) {
  return {
    id: 'run-1',
    jobId: 'job-bybit',
    status: 'running',
    attempt: 1,
    trigger: 'manual',
    scheduledFor: null,
    startedAt: '2026-03-10T00:00:10Z',
    finishedAt: null,
    error: null,
    errorDetails: { code: '', jobType: '', message: '' },
    result: {},
    progress: {
      totalInstruments: 40,
      processedInstruments: 10,
      candlesLoaded: 1234,
      currentSymbol: 'BTCUSDT',
      message: '',
    },
    checkpoint: {},
    workerId: 'maintenance-1',
    heartbeatAt: '2026-03-10T00:01:10Z',
    leaseUntil: '2026-03-10T00:03:10Z',
    createdAt: '2026-03-10T00:00:00Z',
    ...overrides,
  }
}

function baseBackend(options = {}) {
  return createBackend({
    jobs: options.jobs ?? [],
    systemJobs: options.systemJobs ?? [quoteJob(), otherJob()],
    types: QUOTE_TYPES,
    providers: PROVIDERS,
    runs: options.runs ?? {},
  })
}

test('a non-admin gets the forbidden notice and the section never calls the API', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({
    backend,
    user: { login: 'trader', name: 'Trader', avatar_url: '', role: 'trader' },
  })
  try {
    const text = view.text()
    assert.match(text, /Administrators only/)
    assert.doesNotMatch(text, /New job/)
    assert.doesNotMatch(text, /Загрузка котировок с Bybit/)
    // No scheduler request may leave a non-admin session: every endpoint
    // answers 403 to it, and the UI must not show admin buttons either.
    assert.deepEqual(
      backend.state.requests.filter((item) => item.call !== 'fetchProviderSettings'),
      [],
    )
    assert.equal(view.env.container.querySelectorAll('button').length, 0)
  } finally {
    await view.unmount()
  }
});

test('the quote jobs are grouped and badged apart from the other jobs', async () => {
  const backend = baseBackend({
    systemJobs: [
      quoteJob(),
      quoteJob({ id: 'job-finam', jobType: 'quotes.finam', name: 'Загрузка котировок с Finam' }),
      quoteJob({
        id: 'job-hl',
        jobType: 'quotes.hyperliquid',
        name: 'Загрузка котировок с Hyperliquid',
      }),
      otherJob(),
    ],
  })
  const view = await renderSchedule({ backend })
  try {
    const groups = [...view.doc.querySelectorAll('.jobs-group')]
    assert.equal(groups.length, 2)
    const quoteGroup = groups[0]
    const otherGroup = groups[1]
    const quoteText = quoteGroup.textContent ?? ''
    assert.match(quoteText, /Bybit/)
    assert.match(quoteText, /Finam/)
    assert.match(quoteText, /Hyperliquid/)
    assert.doesNotMatch(quoteText, /Догрузка истории котировок/)
    assert.match(otherGroup.textContent ?? '', /Догрузка истории котировок/)
    // Every quote card carries the provider badge and the quote icon class.
    assert.equal(quoteGroup.querySelectorAll('.job.is-quote').length, 3)
    assert.equal(quoteGroup.querySelectorAll('.job .badge.blue').length, 3)
    assert.equal(view.text().includes('quotes · bybit'), true)
  } finally {
    await view.unmount()
  }
})

test('a job card shows its schedule, enabled state, next run and last run', async () => {
  const backend = baseBackend({
    systemJobs: [
      quoteJob({
        lastRun: runView({ status: 'success', finishedAt: '2026-03-10T01:00:00Z' }),
        nextRunAt: '2026-03-11T01:00:00Z',
      }),
      quoteJob({
        id: 'job-paused',
        jobType: 'quotes.hyperliquid',
        name: 'Загрузка котировок с Hyperliquid',
        enabled: false,
        nextRunAt: null,
      }),
      otherJob(),
    ],
  })
  const view = await renderSchedule({ backend })
  try {
    const text = view.text()
    assert.match(text, /every 1 h/)
    assert.match(text, /Paused/)
    assert.doesNotMatch(text, /depth/)
    assert.match(text, /Depth: 30 d/)
    assert.match(text, /Success/)
    const toggle = view.doc.querySelector('input[type="checkbox"][aria-label*="Bybit"]')
    assert.ok(toggle, 'enabled toggle missing')
    assert.equal(toggle.checked, true)
    const pausedToggle = view.doc.querySelector(
      'input[type="checkbox"][aria-label*="Hyperliquid"]',
    )
    assert.equal(pausedToggle.checked, false)
  } finally {
    await view.unmount()
  }
})

test('disabling a job goes through SetJobEnabled, not an UpdateJob patch', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({ backend })
  try {
    const toggle = view.doc.querySelector('input[type="checkbox"][aria-label*="Bybit"]')
    await view.click(toggle)
    const call = backend.state.requests.find((item) => item.call === 'setJobEnabled')
    assert.deepEqual(call, { call: 'setJobEnabled', id: 'job-bybit', enabled: false })
    assert.equal(
      backend.state.requests.some((item) => item.call === 'updateJob'),
      false,
      'pause must not rewrite the schedule through UpdateJob',
    )
    assert.equal(
      view.doc.querySelector('input[type="checkbox"][aria-label*="Bybit"]').checked,
      false,
    )
    assert.match(view.text(), /Paused/)
  } finally {
    await view.unmount()
  }
})

test('Run Now triggers the job, opens the monitor and shows the queued run', async () => {
  const backend = baseBackend({ runs: { 'job-bybit': [runView({ status: 'pending' })] } })
  const view = await renderSchedule({ backend })
  try {
    const runButtons = [...view.doc.querySelectorAll('.job.is-quote button')].filter(
      (node) => (node.textContent ?? '').trim() === 'Run now',
    )
    assert.ok(runButtons.length > 0, 'run button missing')
    await view.click(runButtons[0])
    const call = backend.state.requests.find((item) => item.call === 'runJobNow')
    assert.deepEqual(call, { call: 'runJobNow', id: 'job-bybit' })
    const history = backend.state.requests.filter((item) => item.call === 'fetchJobRuns')
    assert.ok(history.length > 0, 'the monitor did not reload the history')
    assert.match(view.text(), /Queued/)
    assert.ok(view.toasts.some((item) => item.type === 'info'))
  } finally {
    await view.unmount()
  }
})

test('the monitor lists runs with progress, worker, attempt and counters', async () => {
  const backend = baseBackend({
    runs: {
      'job-bybit': [
        runView({}),
        runView({ id: 'run-0', status: 'success', attempt: 2, finishedAt: '2026-03-10T01:00:00Z' }),
      ],
    },
  })
  const view = await renderSchedule({ backend })
  try {
    const historyButton = [...view.doc.querySelectorAll('.job.is-quote button')].find(
      (node) => (node.textContent ?? '').trim() === 'History',
    )
    await view.click(historyButton)
    const monitor = view.doc.querySelector('.job-monitor')
    assert.ok(monitor, 'monitor did not open')
    const text = monitor.textContent ?? ''
    assert.match(text, /10 of 40 instruments/)
    assert.match(text, /candles: 1234/)
    assert.match(text, /now: BTCUSDT/)
    assert.match(text, /Worker: maintenance-1/)
    assert.match(text, /Attempt: 1/)
    assert.match(text, /Running/)
    assert.match(text, /Success/)
    const bar = monitor.querySelector('[role="progressbar"]')
    assert.equal(bar.getAttribute('aria-valuenow'), '25')
    assert.match(monitor.querySelector('.progress > i').getAttribute('style'), /25%/)
  } finally {
    await view.unmount()
  }
})

test('cancelling an active run calls CancelJobRun with the run id after confirmation', async () => {
  const backend = baseBackend({ runs: { 'job-bybit': [runView({})] } })
  const view = await renderSchedule({ backend })
  try {
    const historyButton = [...view.doc.querySelectorAll('.job.is-quote button')].find(
      (node) => (node.textContent ?? '').trim() === 'History',
    )
    await view.click(historyButton)
    const cancel = [...view.doc.querySelectorAll('.job-monitor button')].find(
      (node) => (node.textContent ?? '').trim() === 'Cancel run',
    )
    assert.ok(cancel, 'cancel button missing for a running run')
    await view.click(cancel)
    assert.equal(view.dialogs.length, 1, 'cancel must ask first')
    const call = backend.state.requests.find((item) => item.call === 'cancelJobRun')
    assert.deepEqual(call, { call: 'cancelJobRun', runId: 'run-1' })
    assert.match(view.doc.querySelector('.job-monitor').textContent, /Cancelled/)
    assert.ok(view.toasts.some((item) => item.title === 'Run cancelled'))
  } finally {
    await view.unmount()
  }
})

test('a cancelled confirmation sends nothing to the backend', async () => {
  const backend = baseBackend({ runs: { 'job-bybit': [runView({})] } })
  const view = await renderSchedule({ backend, confirmAnswer: false })
  try {
    await view.click(
      [...view.doc.querySelectorAll('.job.is-quote button')].find(
        (node) => (node.textContent ?? '').trim() === 'History',
      ),
    )
    await view.click(
      [...view.doc.querySelectorAll('.job-monitor button')].find(
        (node) => (node.textContent ?? '').trim() === 'Cancel run',
      ),
    )
    assert.equal(
      backend.state.requests.some((item) => item.call === 'cancelJobRun'),
      false,
    )
    assert.equal(view.dialogs.length, 1)
  } finally {
    await view.unmount()
  }
})

test('a finished run shows no cancel button', async () => {
  const backend = baseBackend({
    runs: {
      'job-bybit': [runView({ status: 'success', finishedAt: '2026-03-10T02:00:00Z' })],
    },
  })
  const view = await renderSchedule({ backend })
  try {
    await view.click(
      [...view.doc.querySelectorAll('.job.is-quote button')].find(
        (node) => (node.textContent ?? '').trim() === 'History',
      ),
    )
    const buttons = [...view.doc.querySelectorAll('.job-monitor button')].map((node) =>
      (node.textContent ?? '').trim(),
    )
    assert.equal(buttons.includes('Cancel run'), false)
  } finally {
    await view.unmount()
  }
})

test('an errored run renders error_details beside the plain error', async () => {
  const backend = baseBackend({
    runs: {
      'job-bybit': [
        runView({
          status: 'error',
          finishedAt: '2026-03-10T02:00:00Z',
          error: 'загрузчик упал',
          errorDetails: {
            code: 'handler_failed',
            jobType: 'quotes.bybit',
            message: 'провайдер недоступен',
          },
        }),
      ],
    },
  })
  const view = await renderSchedule({ backend })
  try {
    await view.click(
      [...view.doc.querySelectorAll('.job.is-quote button')].find(
        (node) => (node.textContent ?? '').trim() === 'History',
      ),
    )
    const alert = view.doc.querySelector('.job-run-error')
    assert.ok(alert, 'the structured error is not rendered')
    assert.match(alert.textContent, /handler_failed · провайдер недоступен/)
    assert.match(alert.textContent, /загрузчик упал/)
    assert.match(alert.textContent, /Job type: quotes\.bybit/)
  } finally {
    await view.unmount()
  }
})

test('the history filter asks the API for one status', async () => {
  const backend = baseBackend({ runs: { 'job-bybit': [runView({ status: 'success' })] } })
  const view = await renderSchedule({ backend })
  try {
    await view.click(
      [...view.doc.querySelectorAll('.job.is-quote button')].find(
        (node) => (node.textContent ?? '').trim() === 'History',
      ),
    )
    const select = view.doc.querySelector('.job-monitor-filter select')
    await view.type(select, 'error')
    const last = backend.state.requests
      .filter((item) => item.call === 'fetchJobRuns')
      .pop()
    assert.equal(last.query.status, 'error')
    assert.equal(last.query.jobId, 'job-bybit')
  } finally {
    await view.unmount()
  }
})

test('creating a quote schedule posts depth_mode "max" and the chosen interval', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({ backend })
  try {
    await view.click(view.button('New job'))
    let form = view.doc.querySelector('.job-form')
    assert.ok(form, 'the create form did not open')

    await view.type(form.querySelector('#jf-type'), 'quotes.bybit')
    await view.type(form.querySelector('#jf-name'), 'Полная заливка Bybit')

    // depth_mode: max removes the day input and sends the full-backfill mode.
    form = view.doc.querySelector('.job-form')
    const maxButton = [...form.querySelectorAll('.seg button')].find(
      (node) => (node.textContent ?? '').trim() === 'Max',
    )
    await view.click(maxButton)
    form = view.doc.querySelector('.job-form')
    assert.equal(form.querySelector('input[aria-label="Load depth"]'), null)

    // interval schedule with the hour choice.
    const intervalButton = [...form.querySelectorAll('.seg button')].find(
      (node) => (node.textContent ?? '').trim() === 'Interval',
    )
    await view.click(intervalButton)
    form = view.doc.querySelector('.job-form')
    await view.type(form.querySelector('#jf-every'), '7200')

    await view.click(view.button('Create'))
    const call = backend.state.requests.find((item) => item.call === 'createJob')
    assert.ok(call, 'CreateJob was not called')
    assert.equal(call.payload.job_type, 'quotes.bybit')
    assert.equal(call.payload.name, 'Полная заливка Bybit')
    // depth_days stays in the body: the API normalizes it back to the default
    // 30 for depth_mode "max", so dropping it would only change which value
    // the server had to fill in.
    assert.deepEqual(call.payload.params, { depth_mode: 'max', depth_days: 30 })
    assert.equal(call.payload.schedule_kind, 'interval')
    assert.equal(call.payload.interval_seconds, 7200)
    assert.equal(call.payload.enabled, true)
    assert.equal(call.payload.overlap_policy, 'forbid')
    assert.equal(call.payload.misfire_policy, 'skip')
    assert.ok(view.toasts.some((item) => item.title === 'Job created'))
    assert.match(view.text(), /Полная заливка Bybit/)
  } finally {
    await view.unmount()
  }
})

test('creating a days-depth load with symbols sends the list and the depth window', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({ backend })
  try {
    await view.click(view.button('New job'))
    let form = view.doc.querySelector('.job-form')
    await view.type(form.querySelector('#jf-type'), 'quotes.hyperliquid')
    form = view.doc.querySelector('.job-form')
    await view.type(form.querySelector('#jf-name'), 'BTC и ETH')
    await view.type(form.querySelector('#jf-p-symbols'), 'btc, eth, BTC')
    // depth_days shares the "Load depth" control beside the mode switch.
    await view.type(form.querySelector('input[aria-label="Load depth"]'), '7')
    await view.click(view.button('Create'))

    const call = backend.state.requests.find((item) => item.call === 'createJob')
    // The form trims and de-duplicates on the client and leaves the
    // case-fold the contract puts on the server (symbols are upper-cased and
    // de-duplicated again by DecodeQuoteParams), so "BTC" stays as typed.
    assert.deepEqual(call.payload.params, {
      symbols: ['btc', 'eth', 'BTC'],
      depth_mode: 'days',
      depth_days: 7,
    })
    assert.equal(call.payload.schedule_kind, 'cron')
    assert.equal(call.payload.cron_expr, '0 0 3 * * *')
    assert.equal(call.payload.timezone, 'Europe/Moscow')
  } finally {
    await view.unmount()
  }
})

test('a one-off schedule sends run_at instead of a cron expression', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({ backend })
  try {
    await view.click(view.button('New job'))
    const form = view.doc.querySelector('.job-form')
    await view.type(form.querySelector('#jf-type'), 'quotes.finam')
    const onceButton = [...form.querySelectorAll('.seg button')].find(
      (node) => (node.textContent ?? '').trim() === 'Once',
    )
    await view.click(onceButton)
    await view.type(form.querySelector('#jf-at'), '2026-12-01T09:00')
    await view.click(view.button('Create'))

    const call = backend.state.requests.find((item) => item.call === 'createJob')
    assert.equal(call.payload.schedule_kind, 'once')
    // 09:00 in the job's Europe/Moscow zone is 06:00 UTC.
    assert.equal(call.payload.run_at, '2026-12-01T06:00:00.000Z')
    assert.equal(call.payload.cron_expr, undefined)
  } finally {
    await view.unmount()
  }
})

test('editing a custom job sends UpdateJob with the optimistic lock', async () => {
  const custom = quoteJob({
    id: 'job-custom',
    isSystem: false,
    name: 'Моя догрузка',
    scheduleKind: 'cron',
    cronExpr: '0 30 5 * * 1-5',
    intervalSeconds: null,
    timezone: 'Europe/Moscow',
  })
  const backend = baseBackend({ jobs: [custom], systemJobs: [otherJob()] })
  const view = await renderSchedule({ backend })
  try {
    await view.click(view.button('Edit'))
    const form = view.doc.querySelector('.job-form')
    assert.ok(form, 'the edit form did not open')
    await view.type(form.querySelector('#jf-name'), 'Моя догрузка v2')
    await view.click(view.button('Save'))

    const call = backend.state.requests.find((item) => item.call === 'updateJob')
    assert.equal(call.payload.id, 'job-custom')
    assert.equal(call.payload.updated_at, '2026-03-02T00:00:00Z')
    assert.equal(call.payload.name, 'Моя догрузка v2')
    assert.equal(call.payload.schedule_kind, 'cron')
    assert.equal(call.payload.cron_expr, '0 30 5 * * 1-5')
    assert.equal(call.payload.timezone, 'Europe/Moscow')
  } finally {
    await view.unmount()
  }
})

test('a system job offers no edit or delete, but keeps run, history and pause', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({ backend })
  try {
    const card = view.doc.querySelector('.job.is-quote')
    const labels = [...card.querySelectorAll('button')].map((node) =>
      (node.textContent ?? (node.getAttribute('aria-label') ?? '')).trim(),
    )
    assert.ok(labels.includes('Run now'))
    assert.ok(labels.includes('History'))
    assert.equal(labels.includes('Edit'), false)
    assert.equal(labels.includes('Delete'), false)
    assert.ok(card.querySelector('input[type="checkbox"]'), 'pause toggle missing')
  } finally {
    await view.unmount()
  }
})

test('deleting a custom job asks first and then removes the card', async () => {
  const custom = quoteJob({ id: 'job-custom', isSystem: false, name: 'Моя догрузка' })
  const backend = baseBackend({ jobs: [custom], systemJobs: [otherJob()] })
  const view = await renderSchedule({ backend })
  try {
    assert.match(view.text(), /Моя догрузка/)
    await view.click(view.doc.querySelector('button[aria-label="Delete"]'))
    assert.equal(view.dialogs.length, 1)
    const call = backend.state.requests.find((item) => item.call === 'deleteJob')
    assert.deepEqual(call, { call: 'deleteJob', id: 'job-custom' })
    assert.doesNotMatch(view.text(), /Моя догрузка/)
  } finally {
    await view.unmount()
  }
})

test('a failing load renders the API error with a retry button', async () => {
  const backend = baseBackend()
  backend.fetchJobs = async () => {
    throw new Error('HTTP 503')
  }
  const view = await renderSchedule({ backend })
  try {
    assert.match(view.text(), /HTTP 503/)
    assert.ok(view.button('Try again'), 'retry button missing')
  } finally {
    await view.unmount()
  }
})

test('the section never renders the removed read-only admin note to an admin', async () => {
  const backend = baseBackend()
  const view = await renderSchedule({ backend })
  try {
    assert.doesNotMatch(view.text(), /Only an administrator can change jobs/)
  } finally {
    await view.unmount()
  }
})

test('the monitor is not loaded until the admin opens the history', async () => {
  const backend = baseBackend({ runs: { 'job-bybit': [runView()] } })
  const view = await renderSchedule({ backend })
  try {
    assert.equal(
      backend.state.requests.some((item) => item.call === 'fetchJobRuns'),
      false,
    )
    await view.click(
      [...view.doc.querySelectorAll('.job.is-quote button')].find(
        (node) => (node.textContent ?? '').trim() === 'History',
      ),
    )
    assert.equal(
      backend.state.requests.filter((item) => item.call === 'fetchJobRuns').length,
      1,
    )
  } finally {
    await view.unmount()
  }
})

test('the module exposes no stale read-only path for the quote section', () => {
  const { load } = createLoader()
  const schedule = load('settings/schedule.ts')
  assert.equal(schedule.canManageJob({ isSystem: true }), false)
  assert.equal(schedule.canManageJob({ isSystem: false }), true)
})
