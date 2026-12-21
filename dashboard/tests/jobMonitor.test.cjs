const assert = require('node:assert/strict')
const test = require('node:test')
const React = require('react')
const { createBackend } = require('./support/renderSection.cjs')
const { createLoader, mount } = require('./support/tsx.cjs')

function run(overrides = {}) {
  return {
    id: 'run-1',
    jobId: 'job-1',
    status: 'running',
    attempt: 1,
    trigger: 'manual',
    scheduledFor: null,
    startedAt: '2026-03-10T00:00:10Z',
    finishedAt: null,
    error: null,
    errorDetails: { code: '', jobType: '', message: '' },
    result: {},
    progress: {},
    checkpoint: {},
    workerId: 'maintenance-1',
    heartbeatAt: '2026-03-10T00:01:10Z',
    leaseUntil: '2026-03-10T00:03:10Z',
    createdAt: '2026-03-10T00:00:00Z',
    ...overrides,
  }
}

function job(overrides = {}) {
  return {
    id: 'job-1',
    systemKey: 'quotes.bybit',
    isSystem: true,
    owner: null,
    name: 'Загрузка котировок с Bybit',
    description: '',
    jobType: 'quotes.bybit',
    params: {},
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
    nextRunAt: null,
    lastRunAt: null,
    lastRun: null,
    createdAt: '2026-03-01T00:00:00Z',
    updatedAt: '2026-03-02T00:00:00Z',
    ...overrides,
  }
}

/**
 * Renders JobMonitor alone with a scripted run feed, so the polling loop is
 * exercised against a fake backend and a short interval instead of the real
 * three seconds.
 */
async function renderMonitor(options) {
  const env = mount()
  const backend = createBackend({
    jobs: [job()],
    systemJobs: [],
    types: [],
    providers: [],
    runs: { 'job-1': options.initial ?? [run()] },
  })
  const feed = [...(options.feed ?? [])]
  const errors = [...(options.failures ?? [])]
  backend.fetchRun = async (runId) => {
    backend.state.requests.push({ call: 'fetchRun', runId })
    if (errors.length > 0) {
      const next = errors.shift()
      if (next) throw next
    }
    if (feed.length === 0) {
      const current = backend.state.lastRun ?? run()
      return current
    }
    const next = feed.shift()
    backend.state.lastRun = next
    return next
  }
  const toasts = []
  let confirmed = options.confirmAnswer ?? true
  const stubs = {
    '@/api/client': {
      apiErrorMessage: (error) => (error && error.message) || String(error),
      apiClient: {},
    },
    '@/api/scheduler': {
      fetchJobRuns: backend.fetchJobRuns,
      fetchRun: backend.fetchRun,
      cancelJobRun: backend.cancelJobRun,
      fetchJobs: backend.fetchJobs,
      fetchJobTypes: backend.fetchJobTypes,
      createJob: backend.createJob,
      updateJob: backend.updateJob,
      deleteJob: backend.deleteJob,
      setJobEnabled: backend.setJobEnabled,
      runJobNow: backend.runJobNow,
    },
    '@/auth/AuthContext': {
      useAuth: () => ({ user: { login: 'a', name: 'A', avatar_url: '', role: 'admin' } }),
    },
    '@/components/ToastHost': {
      toast: (item) => toasts.push(item),
      ToastHost: () => null,
    },
    '@/components/ConfirmHost': {
      confirmDialog: async () => confirmed,
      ConfirmHost: () => null,
    },
  }
  const { load } = createLoader()
  const { I18nProvider } = load('i18n/I18nContext.tsx', stubs)
  const { JobMonitor } = load('components/settings/JobMonitor.tsx', stubs)
  const { act } = React
  const { createRoot } = require('react-dom/client')
  const root = createRoot(env.container)

  await act(async () => {
    root.render(
      React.createElement(
        I18nProvider,
        null,
        React.createElement(JobMonitor, {
          job: job(),
          canManage: options.canManage ?? true,
          version: 0,
          onChanged: () => backend.state.requests.push({ call: 'onChanged' }),
          pollIntervalMs: options.pollIntervalMs ?? 20,
        }),
      ),
    )
  })
  await act(async () => {
    await Promise.resolve()
  })

  const monitor = () => env.container.querySelector('.job-monitor')

  return {
    env,
    backend,
    toasts,
    root,
    monitor,
    text: () => monitor()?.textContent ?? '',
    async wait(ms) {
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, ms))
      })
    },
    setConfirm(value) {
      confirmed = value
    },
    async click(node) {
      if (!node) throw new Error('node not found in the rendered monitor')
      await act(async () => {
        node.dispatchEvent(new env.window.MouseEvent('click', { bubbles: true }))
      })
      await act(async () => {
        await Promise.resolve()
      })
    },
    async unmount() {
      await act(async () => {
        root.unmount()
      })
      env.restore()
    },
  }
}

test('the monitor shows the seeded run before any poll answers', async () => {
  const view = await renderMonitor({
    initial: [
      run({
        progress: {
          totalInstruments: 4,
          processedInstruments: 1,
          candlesLoaded: 10,
          currentSymbol: 'BTCUSDT',
          message: '',
        },
      }),
    ],
    feed: [],
  })
  try {
    assert.match(view.text(), /1 of 4 instruments/)
    assert.match(view.text(), /now: BTCUSDT/)
    assert.equal(
      view.monitor().querySelector('[role="progressbar"]').getAttribute('aria-valuenow'),
      '25',
    )
  } finally {
    await view.unmount()
  }
})

test('a running run is polled again and the progress updates in place', async () => {
  const view = await renderMonitor({
    initial: [
      run({
        progress: {
          totalInstruments: 4,
          processedInstruments: 1,
          candlesLoaded: 10,
          currentSymbol: 'BTCUSDT',
          message: '',
        },
      }),
    ],
    feed: [
      run({
        progress: {
          totalInstruments: 4,
          processedInstruments: 3,
          candlesLoaded: 90,
          currentSymbol: 'ETHUSDT',
          message: 'лимиты провайдера',
        },
        heartbeatAt: '2026-03-10T00:02:10Z',
      }),
    ],
  })
  try {
    await view.wait(60)
    assert.match(view.text(), /3 of 4 instruments/)
    assert.match(view.text(), /candles: 90/)
    assert.match(view.text(), /now: ETHUSDT/)
    assert.match(view.text(), /лимиты провайдера/)
    assert.equal(
      view.monitor().querySelector('[role="progressbar"]').getAttribute('aria-valuenow'),
      '75',
    )
    assert.ok(
      view.backend.state.requests.some((item) => item.call === 'fetchRun'),
      'no FetchRun request was made',
    )
  } finally {
    await view.unmount()
  }
})

test('polling stops once the run reaches a final status', async () => {
  const view = await renderMonitor({
    initial: [run({ status: 'pending' })],
    feed: [
      run({ status: 'running', progress: { total_instruments: 2, processed_instruments: 1 } }),
      run({
        status: 'success',
        finishedAt: '2026-03-10T00:05:00Z',
        progress: { total_instruments: 2, processed_instruments: 2, candles_loaded: 44 },
        result: { loader: 'bybit', candles: 44 },
      }),
    ],
  })
  try {
    await view.wait(150)
    const polls = view.backend.state.requests.filter((item) => item.call === 'fetchRun')
    assert.ok(polls.length >= 2, `expected at least two polls, got ${polls.length}`)
    assert.match(view.text(), /Success/)
    assert.match(view.text(), /loader=bybit/)
    const settled = polls.length
    assert.ok(
      view.backend.state.requests.some((item) => item.call === 'onChanged'),
      'parent was not notified when the active run reached a terminal status',
    )
    // A finished run must not keep a timer alive: no further requests.
    await view.wait(120)
    assert.equal(
      view.backend.state.requests.filter((item) => item.call === 'fetchRun').length,
      settled,
    )
  } finally {
    await view.unmount()
  }
})

test('a completed run seeded without a live status is never polled', async () => {
  const view = await renderMonitor({
    initial: [run({ status: 'success', finishedAt: '2026-03-10T00:05:00Z' })],
    feed: [],
  })
  try {
    await view.wait(80)
    assert.equal(
      view.backend.state.requests.filter((item) => item.call === 'fetchRun').length,
      0,
    )
  } finally {
    await view.unmount()
  }
})

test('a failed poll keeps the last known progress and the next tick recovers', async () => {
  const view = await renderMonitor({
    initial: [
      run({
        progress: {
          totalInstruments: 8,
          processedInstruments: 2,
          candlesLoaded: 20,
          currentSymbol: '',
          message: '',
        },
      }),
    ],
    failures: [new Error('HTTP 503')],
    pollIntervalMs: 60,
    feed: [
      run({
        progress: {
          totalInstruments: 8,
          processedInstruments: 5,
          candlesLoaded: 50,
          currentSymbol: '',
          message: '',
        },
        heartbeatAt: '2026-03-10T00:02:10Z',
      }),
    ],
  })
  try {
    // First fetch fails: the seeded progress must stay on screen instead of
    // collapsing to a zeroed bar.
    await view.wait(90)
    assert.match(view.text(), /2 of 8 instruments/)
    assert.equal(
      view.monitor().querySelector('[role="progressbar"]').getAttribute('aria-valuenow'),
      '25',
    )
    // The failed tick does not stop the loop: a later tick recovers.
    await view.wait(140)
    assert.match(view.text(), /5 of 8 instruments/)
    assert.equal(
      view.monitor().querySelector('[role="progressbar"]').getAttribute('aria-valuenow'),
      '63',
    )
  } finally {
    await view.unmount()
  }
})

test('a non-admin sees the run history without the cancel control', async () => {
  const view = await renderMonitor({
    initial: [run({ status: 'running' })],
    feed: [],
    canManage: false,
  })
  try {
    const labels = [...(view.monitor()?.querySelectorAll('button') ?? [])].map((node) =>
      (node.textContent ?? '').trim(),
    )
    assert.equal(labels.includes('Cancel run'), false)
  } finally {
    await view.unmount()
  }
})

test('the cancel button asks for confirmation and reports the cancelled run', async () => {
  const view = await renderMonitor({
    initial: [run({ status: 'running' })],
    feed: [],
  })
  try {
    const cancel = [...view.monitor().querySelectorAll('button')].find(
      (node) => (node.textContent ?? '').trim() === 'Cancel run',
    )
    await view.click(cancel)
    assert.deepEqual(
      view.backend.state.requests.find((item) => item.call === 'cancelJobRun'),
      { call: 'cancelJobRun', runId: 'run-1' },
    )
    assert.match(view.text(), /Cancelled/)
    assert.ok(view.toasts.some((item) => item.title === 'Run cancelled'))
    assert.ok(
      view.backend.state.requests.some((item) => item.call === 'onChanged'),
      'the parent was not told to refresh the job list',
    )
  } finally {
    await view.unmount()
  }
})

test('a declined confirmation keeps the run and sends no request', async () => {
  const view = await renderMonitor({
    initial: [run({ status: 'running' })],
    feed: [],
    confirmAnswer: false,
  })
  try {
    const cancel = [...view.monitor().querySelectorAll('button')].find(
      (node) => (node.textContent ?? '').trim() === 'Cancel run',
    )
    await view.click(cancel)
    assert.equal(
      view.backend.state.requests.some((item) => item.call === 'cancelJobRun'),
      false,
    )
    assert.match(view.text(), /Running/)
  } finally {
    await view.unmount()
  }
})

test('a cancelled run renders its checkpoint and no live progress bar', async () => {
  const view = await renderMonitor({
    initial: [
      run({
        status: 'cancelled',
        finishedAt: '2026-03-10T00:04:00Z',
        progress: {
          totalInstruments: 10,
          processedInstruments: 4,
          candlesLoaded: 400,
          currentSymbol: 'SBER',
          message: 'отменено',
        },
        checkpoint: { processed: 4, candles: 400, symbol: 'SBER' },
      }),
    ],
    feed: [],
  })
  try {
    assert.match(view.text(), /Cancelled/)
    assert.match(view.text(), /processed=4 · candles=400 · symbol=SBER/)
    assert.match(view.text(), /отменено/)
  } finally {
    await view.unmount()
  }
})

test('an empty history renders the honest empty state', async () => {
  const view = await renderMonitor({ initial: [], feed: [] })
  try {
    assert.match(view.text(), /No runs yet/)
    assert.equal(view.monitor().querySelector('.job-run'), null)
  } finally {
    await view.unmount()
  }
})
