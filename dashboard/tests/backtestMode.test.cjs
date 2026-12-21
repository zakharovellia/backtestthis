// BacktestMode loads a finished run through two requests: the report from
// FetchBacktestResult and the candles from FetchQuotes. FetchQuotes answers
// 422 above its 10 000-bar limit, and that must not hide the report, so the
// run below is a two-month M1 backtest whose candle request is refused.
const assert = require('node:assert/strict')
const test = require('node:test')
const React = require('react')
const { createLoader, mount } = require('./support/tsx.cjs')

function runDetail(overrides = {}) {
  return {
    runId: 'r1',
    batchId: null,
    batchOrdinal: 0,
    strategyId: null,
    strategyName: 'Krechetov Waves',
    versionHash: 'a'.repeat(64),
    symbol: 'BTC',
    exchange: 'HYPERLIQUID',
    timeframe: 'M1',
    dateFrom: '2026-01-01',
    dateTo: '2026-03-01',
    status: 'done',
    netProfitPct: 12.5,
    tradeCount: 1,
    createdAt: '2026-03-01T10:00:00Z',
    startedAt: '2026-03-01T10:00:01Z',
    finishedAt: '2026-03-01T10:00:09Z',
    ...overrides,
  }
}

function resultPayload(overrides = {}) {
  return {
    run: runDetail(),
    kpis: { NET_PROFIT: 12500, TRADE_COUNT: 1 },
    equity: [{ datetime: '2026-01-01T00:00:00Z', equity: 100000 }],
    trades: [],
    wave_segments: [],
    wave_segments_truncated: false,
    markers: [],
    markers_truncated: false,
    events_page: { items: [], total: 0, limit: 100, next_cursor: null },
    monthly_returns: [],
    pnl_histogram: [],
    ...overrides,
  }
}

function refused(error) {
  // The shape axios gives a 422 answer: a status and the API's `detail`.
  return {
    isAxiosError: true,
    message: 'Request failed with status code 422',
    response: { status: 422, data: { detail: error } },
  }
}

async function renderRun(options) {
  const env = mount()
  env.window.history.replaceState(null, '', '/?run=r1')
  // jsdom has no ResizeObserver; the log panel and the charts observe their box.
  const previousObserver = globalThis.ResizeObserver
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  const quoteCalls = []
  const eventCalls = []
  const { load } = createLoader()
  const { translate } = load('i18n/translations.ts')
  // The real API module parses the payload; the stub answers with the same
  // parsed shape so the component sees what FetchBacktestResult returns.
  const { parseBacktestResult } = load('modes/backtest/backtestResult.ts')
  const stubs = {
    '@/api/client': {
      apiErrorMessage: (error) => {
        const detail = error?.response?.data?.detail
        if (typeof detail === 'string' && detail) return detail
        if (error?.response?.status) return `HTTP ${error.response.status}`
        return error instanceof Error ? error.message : String(error)
      },
      apiClient: {},
    },
    '@/api/backtest': {
      fetchBacktestRun: async () => runDetail(options.run ?? {}),
      fetchBacktestResult: async () => {
        if (options.result === 'reject') throw new Error(options.resultError ?? 'result failed')
        return parseBacktestResult(resultPayload({ run: runDetail(options.run ?? {}) }))
      },
      fetchBacktestRuns: async () => [],
      fetchBacktestEvents: async (params) => {
        eventCalls.push(params)
        return { items: [], total: 0, limit: 100, nextCursor: null }
      },
      startBacktest: async () => {
        throw new Error('not used')
      },
      cancelBacktest: async () => {},
      deleteBacktestRun: async () => {},
    },
    '@/api/quotes': {
      fetchQuotes: async (...args) => {
        quoteCalls.push(args)
        if (options.quotes === 'reject') throw refused(options.quoteError ?? 'Слишком большой диапазон')
        return options.candles ?? []
      },
      fetchLastQuote: async () => null,
    },
    '@/api/strategies': {
      fetchStrategies: async () => [],
      fetchStrategyVersions: async () => [],
      fetchStrategyVersion: async () => null,
      fetchStrategyIndicators: async () => [],
      updateStrategy: async () => ({}),
      deleteStrategy: async () => {},
      cancelStrategyGeneration: async () => {},
      deleteStrategyGeneration: async () => {},
    },
    '@/api/symbols': { fetchSymbols: async () => [] },
    '@/api/templates': { fetchInstrumentTemplates: async () => [] },
    '@/api/indicators': {
      fetchIndicatorDefinitions: async () => [],
      fetchIndicatorSeries: async () => ({ indicators: [] }),
    },
    // lightweight-charts ships as ESM only, and jsdom has no canvas: the
    // charts are not what this test is about.
    './BacktestCharts': {
      EquityChart: () => null,
      MonthlyHeatmap: () => null,
      PnlHistogram: () => null,
      WaveChart: () => null,
    },
    '@/modes/day/PriceChart': { PriceChart: () => null },
    '@/auth/AuthContext': {
      useAuth: () => ({ user: { login: 'a', name: 'A', avatar_url: '', role: 'admin' } }),
    },
    '@/settings/SettingsContext': {
      useSettings: () => ({ settings: options.settings, update: () => {} }),
    },
    '@/settings/AccountsContext': { useAccounts: () => ({ accounts: [], loading: false }) },
    '@/components/ToastHost': { toast: () => {}, ToastHost: () => null },
    '@/components/ConfirmHost': { confirmDialog: async () => true, ConfirmHost: () => null },
  }
  stubs['@/i18n/I18nContext'] = {
    useI18n: () => ({
      locale: 'en',
      setLocale: () => {},
      locales: ['ru', 'en', 'zh'],
      t: (key, vars) => translate('en', key, vars),
    }),
  }
  const { BacktestMode } = load('modes/backtest/BacktestMode.tsx', stubs)
  const { act } = React
  const { createRoot } = require('react-dom/client')
  const root = createRoot(env.container)
  // The run is opened from `?run=r1` and settles over a few promise turns:
  // the summary, then the report, then the candles.
  const flush = async () => {
    for (let i = 0; i < 8; i += 1) {
      await act(async () => {
        await Promise.resolve()
      })
    }
  }
  await act(async () => {
    root.render(React.createElement(BacktestMode, { refreshSignal: 0 }))
  })
  await flush()
  return {
    env,
    quoteCalls,
    eventCalls,
    text: () => env.container.textContent ?? '',
    results: () => env.container.querySelector('.bt-results'),
    errors: () => [...env.container.querySelectorAll('.bt-error')].map((n) => n.textContent),
    async unmount() {
      await act(async () => {
        root.unmount()
      })
      if (previousObserver === undefined) delete globalThis.ResizeObserver
      else globalThis.ResizeObserver = previousObserver
      env.restore()
    },
  }
}

const settings = {
  chartStyle: 'candles',
  candlePalette: 'green-red',
  volume: true,
  grid: false,
  crosshair: false,
  timezone: 'utc',
  defaultSymbol: '',
  showInactiveSymbols: false,
  apiUrl: '',
  confirmClose: true,
  liveRefresh: 1,
  sounds: false,
  density: 'normal',
  conn: { finam: { ok: false, at: null }, hyperliquid: { ok: false, at: null } },
  riskToBacktest: false,
  motion: true,
  graphIndicators: [],
}

test('a 422 from FetchQuotes still renders the finished run', async () => {
  const view = await renderRun({ settings, quotes: 'reject' })
  try {
    assert.ok(view.results(), 'the results dashboard did not render')
    const text = view.text()
    assert.match(text, /Krechetov Waves/)
    assert.match(text, /Net profit/)
    // The candle failure is a notice on the chart card, not a run error.
    assert.match(text, /Candles unavailable: Слишком большой диапазон/)
    assert.match(text, /The run report is shown in full/)
    assert.deepEqual(view.errors(), [], 'the candle failure was reported as a run error')
    assert.match(text, /M1/)
    assert.match(text, /12,500/, 'the net profit KPI is missing')
  } finally {
    await view.unmount()
  }
})

test('the candle request asks for a window the API accepts', async () => {
  const view = await renderRun({ settings, quotes: 'reject' })
  try {
    assert.equal(view.quoteCalls.length, 1)
    const [symbol, from, to, interval, exchange] = view.quoteCalls[0]
    assert.equal(symbol, 'BTC')
    assert.equal(interval, '1min')
    assert.equal(exchange, 'HYPERLIQUID')
    // A two-month M1 range is 84 000 bars: clipped to the newest 10 000.
    assert.ok(Date.parse(from) > Date.parse('2026-01-01T00:00:00Z'), `from was ${from}`)
    assert.equal(to, '2026-03-01T23:59:59Z')
    const bars = Math.floor((Date.parse(to) - Date.parse(from)) / 60000) + 1
    assert.ok(bars <= 10000, `requested ${bars} bars`)
    assert.ok(!from.includes('T00:00:00ZT00:00:00Z'), `doubled timestamp: ${from}`)
  } finally {
    await view.unmount()
  }
})

test('candles that load keep the report and show no notice', async () => {
  const view = await renderRun({
    settings,
    quotes: 'resolve',
    run: { dateFrom: '2026-02-28', dateTo: '2026-03-01' },
    candles: [{ datetime: '2026-02-28T00:00:00Z', open: 1, high: 2, low: 0.5, close: 1.5, volume: 10 }],
  })
  try {
    assert.ok(view.results())
    assert.ok(!view.text().includes('Candles unavailable'))
    assert.ok(!view.text().includes('Candles start at'))
    assert.equal(view.quoteCalls.length, 1)
    assert.deepEqual(
      view.quoteCalls[0].slice(1, 3),
      ['2026-02-28T00:00:00Z', '2026-03-01T23:59:59Z'],
    )
  } finally {
    await view.unmount()
  }
})

test('a clipped window says where the candles start', async () => {
  const view = await renderRun({
    settings,
    quotes: 'resolve',
    candles: [{ datetime: '2026-02-23T01:21:00Z', open: 1, high: 2, low: 0.5, close: 1.5, volume: 10 }],
  })
  try {
    assert.ok(view.results())
    assert.match(view.text(), /Candles start at 2026-02-23 01:21/)
    assert.match(view.text(), /10000-bar limit/)
    assert.deepEqual(view.errors(), [])
  } finally {
    await view.unmount()
  }
})

test('an ISO dateFrom is sent unchanged instead of doubled with T00:00:00Z', async () => {
  const view = await renderRun({
    settings,
    quotes: 'resolve',
    run: { dateFrom: '2026-01-02T09:30:00Z', dateTo: '2026-01-03T17:45:00Z' },
  })
  try {
    assert.equal(view.quoteCalls.length, 1)
    const [, from, to] = view.quoteCalls[0]
    assert.equal(from, '2026-01-02T09:30:00Z')
    assert.equal(to, '2026-01-03T17:45:00Z')
  } finally {
    await view.unmount()
  }
})

test('default event filter does not redundantly refetch events after initial result load', async () => {
  const view = await renderRun({ settings, quotes: 'resolve' })
  try {
    assert.ok(view.results())
    assert.equal(view.eventCalls.length, 0)
  } finally {
    await view.unmount()
  }
})

test('a done run whose result fetch fails shows an error and retry action instead of BacktestProgress', async () => {
  const view = await renderRun({
    settings,
    quotes: 'resolve',
    result: 'reject',
    resultError: 'Result service unavailable',
  })
  try {
    assert.equal(view.results(), null)
    const text = view.text()
    assert.match(text, /Result service unavailable/)
    assert.match(text, /Retry/)
    assert.ok(!text.includes('Run cancelled'))
  } finally {
    await view.unmount()
  }
})
