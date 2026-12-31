const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, relativePath), 'utf8')
}

const batch = createLoader().load('modes/backtest/batchResult.ts')

function signal(overrides) {
  return {
    id: 's',
    ordinal: 1,
    symbol: '',
    time: '2026-03-02T10:00:00Z',
    side: 'sell',
    action: 'close',
    qty: 1,
    price: 101,
    positionSide: 'flat',
    positionQty: 0,
    avgPrice: 0,
    stopLoss: null,
    takeProfit: null,
    commission: 0.04,
    realizedPnl: 10,
    realizedPnlPct: 1,
    reason: '',
    ...overrides,
  }
}

function equityPoint(datetime, value, buyHold = value) {
  return { datetime, equity: value, buyHoldEquity: buyHold, drawdownPct: null }
}

function entry(symbol, overrides = {}) {
  const signals = overrides.signals ?? []
  const equity = overrides.equity ?? []
  const kpis = overrides.kpis ?? {}
  const status = overrides.status ?? 'done'
  return {
    run: {
      runId: overrides.runId ?? `run-${symbol}`,
      batchId: 'batch-1',
      batchOrdinal: overrides.batchOrdinal ?? 0,
      strategyId: 's1',
      strategyName: 'Waves',
      versionHash: 'a'.repeat(64),
      symbol,
      exchange: overrides.exchange ?? 'MOEX',
      dateFrom: '2026-01-01',
      dateTo: '2026-03-01',
      status,
      netProfitPct: kpis.RETURN_PCT ?? null,
      tradeCount: signals.length,
      createdAt: '2026-03-01T10:00:00Z',
      startedAt: null,
      finishedAt: null,
    },
    result:
      overrides.result === null
        ? null
        : {
            run: { runId: overrides.runId ?? `run-${symbol}`, symbol },
            kpis,
            equity,
            signals,
            markers: [],
            markersTruncated: false,
            eventsPage: { items: [], total: 0, limit: 100, nextCursor: null },
            monthlyReturns: [],
            pnlHistogram: [],
          },
    error: overrides.error ?? null,
  }
}

test('batchSignals tags every signal with its run and instrument', () => {
  const entries = [
    entry('SBER', { runId: 'r1', signals: [signal({ ordinal: 1 }), signal({ ordinal: 2 })] }),
    entry('GAZP', { runId: 'r2', signals: [signal({ ordinal: 1, symbol: 'GAZP' })] }),
    entry('LKOH', { runId: 'r3', signals: [signal({ ordinal: 1 })], result: null, status: 'running' }),
  ]
  const signals = batch.batchSignals(entries)
  assert.equal(signals.length, 3)
  assert.deepEqual(signals.map((item) => item.key), ['r1:1', 'r1:2', 'r2:1'])
  assert.deepEqual(signals.map((item) => item.symbol), ['SBER', 'SBER', 'GAZP'])
  assert.deepEqual(signals.map((item) => item.exchange), ['MOEX', 'MOEX', 'MOEX'])
  assert.equal(signals[2].runId, 'r2')
})

test('batchSymbols lists every instrument of the batch, sorted', () => {
  const entries = [entry('SBER'), entry('GAZP', { result: null, status: 'running' }), entry('AFLT')]
  assert.deepEqual(batch.batchSymbols(entries), ['AFLT', 'GAZP', 'SBER'])
  assert.deepEqual(batch.batchSymbols([]), [])
})

test('batchSummary aggregates returns, closing signals, win rate and profit factor', () => {
  const entries = [
    entry('SBER', {
      kpis: { NET_PROFIT: 5000, RETURN_PCT: 5 },
      signals: [
        signal({ ordinal: 1, side: 'buy', action: 'open', realizedPnl: 0 }),
        signal({ ordinal: 2, side: 'sell', action: 'close', realizedPnl: 100 }),
        signal({ ordinal: 3, side: 'buy', action: 'close', realizedPnl: -50 }),
      ],
    }),
    entry('GAZP', {
      kpis: { NET_PROFIT: -2000, RETURN_PCT: -2 },
      signals: [
        signal({ ordinal: 1, side: 'sell', action: 'reduce', realizedPnl: -200 }),
        signal({ ordinal: 2, side: 'sell', action: 'close', realizedPnl: 0 }),
      ],
    }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.instrumentCount, 2)
  assert.equal(summary.doneCount, 2)
  assert.equal(summary.totalPnl, 3000)
  assert.equal(summary.totalReturnPct, 3)
  assert.equal(summary.avgReturnPct, 1.5)
  assert.equal(summary.totalSignals, 5)
  assert.equal(summary.closedCount, 4)
  // Решённых закрывающих сигналов три (нулевой и open не в счёте), прибыльный один.
  assert.equal(summary.winRate, (1 / 3) * 100)
  assert.equal(summary.profitFactor, 100 / 250)
  assert.equal(summary.buyCount, 2)
  assert.equal(summary.sellCount, 3)
  assert.equal(summary.bestSymbol, 'SBER')
  assert.equal(summary.bestReturnPct, 5)
  assert.equal(summary.worstSymbol, 'GAZP')
  assert.equal(summary.worstReturnPct, -2)
})

test('batchSummary stays consistent for a single instrument', () => {
  const entries = [
    entry('SBER', {
      kpis: { NET_PROFIT: 1000, RETURN_PCT: 10 },
      signals: [signal({ side: 'sell', action: 'close', realizedPnl: 1000 })],
    }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.instrumentCount, 1)
  assert.equal(summary.totalReturnPct, 10)
  assert.equal(summary.avgReturnPct, 10)
  assert.equal(summary.totalPnl, 1000)
  assert.equal(summary.winRate, 100)
  assert.equal(summary.sellCount, 1)
  assert.equal(summary.buyCount, 0)
  assert.equal(summary.bestSymbol, 'SBER')
  assert.equal(summary.worstSymbol, 'SBER')
})

test('batchSummary handles a batch with zero signals', () => {
  const entries = [
    entry('SBER', { kpis: { NET_PROFIT: 0, RETURN_PCT: 0 } }),
    entry('GAZP', { kpis: { NET_PROFIT: 0, RETURN_PCT: 0 } }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.totalSignals, 0)
  assert.equal(summary.winRate, null)
  assert.equal(summary.profitFactor, null)
  assert.equal(summary.avgReturnPct, 0)
  assert.equal(summary.totalPnl, 0)
  assert.equal(summary.buyCount, 0)
})

test('batchSummary counts pending and failed runs but never mixes them into metrics', () => {
  const entries = [
    entry('SBER', { kpis: { NET_PROFIT: 100, RETURN_PCT: 1 }, signals: [signal()] }),
    entry('GAZP', { result: null, status: 'running', kpis: {} }),
    entry('LKOH', { result: null, status: 'error', kpis: {} }),
    entry('AFLT', { result: null, status: 'cancelled', kpis: {} }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.instrumentCount, 4)
  assert.equal(summary.doneCount, 1)
  assert.equal(summary.pendingCount, 1)
  assert.equal(summary.failedCount, 2)
  assert.equal(summary.totalSignals, 1)
  assert.equal(summary.totalPnl, 100)
  assert.equal(summary.avgReturnPct, 1)
})

test('batchSummary counts finished runs separately from loaded results', () => {
  const entries = [
    entry('SBER', { kpis: { NET_PROFIT: 100, RETURN_PCT: 1 }, signals: [signal()] }),
    entry('GAZP', { kpis: { NET_PROFIT: 200, RETURN_PCT: 2 }, signals: [signal()] }),
  ]
  const summary = batch.batchSummary([entries[0], { ...entries[1], result: null }])
  assert.equal(summary.doneCount, 2)
  assert.equal(summary.totalSignals, 1)
  assert.equal(summary.totalPnl, 100)
})

test('batchSummary reports nulls before any result is loaded', () => {
  const summary = batch.batchSummary([
    entry('SBER', { result: null, status: 'running' }),
    entry('GAZP', { result: null, status: 'pending' }),
  ])
  assert.equal(summary.doneCount, 0)
  assert.equal(summary.totalPnl, null)
  assert.equal(summary.avgReturnPct, null)
  assert.equal(summary.totalSignals, null)
  assert.equal(summary.winRate, null)
  assert.equal(summary.profitFactor, null)
  assert.equal(summary.bestSymbol, null)
  assert.equal(summary.worstSymbol, null)
})

test('batchSummary takes portfolio drawdown from the average equity curve', () => {
  const entries = [
    entry('SBER', {
      kpis: { NET_PROFIT: 10, RETURN_PCT: 10, MAX_DRAWDOWN_PCT: 40 },
      equity: [equityPoint('2026-01-01T00:00:00Z', 100), equityPoint('2026-02-01T00:00:00Z', 110)],
    }),
    entry('GAZP', {
      kpis: { NET_PROFIT: -10, RETURN_PCT: -10, MAX_DRAWDOWN_PCT: 5 },
      equity: [equityPoint('2026-01-01T00:00:00Z', 100), equityPoint('2026-02-01T00:00:00Z', 90)],
    }),
  ]
  const curve = batch.aggregateEquity(entries)
  const summary = batch.batchSummary(entries, curve)
  assert.equal(summary.maxDrawdownPct, 0)
  assert.equal(summary.instrumentCount, 2)
  assert.equal(batch.batchSummary(entries).maxDrawdownPct, null)
})

test('aggregateEquity rebases each instrument and averages overlapping points', () => {
  const entries = [
    entry('SBER', {
      equity: [
        equityPoint('2026-01-01T00:00:00Z', 1000, 1000),
        equityPoint('2026-01-02T00:00:00Z', 1100, 1050),
        equityPoint('2026-01-03T00:00:00Z', 1200, 1100),
      ],
    }),
    entry('GAZP', {
      equity: [
        equityPoint('2026-01-01T00:00:00Z', 500, 500),
        equityPoint('2026-01-02T00:00:00Z', 450, 490),
        equityPoint('2026-01-03T00:00:00Z', 550, 510),
      ],
    }),
  ]
  const curve = batch.aggregateEquity(entries)
  assert.deepEqual(
    curve.map((point) => point.datetime),
    ['2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', '2026-01-03T00:00:00Z'],
  )
  assert.deepEqual(
    curve.map((point) => point.equity),
    [100, 100, 115],
  )
  assert.deepEqual(
    curve.map((point) => point.buyHoldEquity),
    [100, 101.5, 106],
  )
  assert.deepEqual(
    curve.map((point) => point.drawdownPct),
    [0, 0, 0],
  )
})

test('aggregateEquity ignores instruments that have not started yet', () => {
  const entries = [
    entry('SBER', {
      equity: [
        equityPoint('2026-01-01T00:00:00Z', 100),
        equityPoint('2026-01-03T00:00:00Z', 120),
      ],
    }),
    entry('GAZP', {
      equity: [
        equityPoint('2026-01-03T00:00:00Z', 200),
        equityPoint('2026-01-04T00:00:00Z', 220),
      ],
    }),
  ]
  const curve = batch.aggregateEquity(entries)
  assert.deepEqual(
    curve.map((point) => [point.datetime, point.equity]),
    [
      ['2026-01-01T00:00:00Z', 100],
      ['2026-01-03T00:00:00Z', 110],
      ['2026-01-04T00:00:00Z', 115],
    ],
  )
})

test('aggregateEquity returns nothing without usable equity', () => {
  assert.deepEqual(batch.aggregateEquity([]), [])
  assert.deepEqual(batch.aggregateEquity([entry('SBER')]), [])
  assert.deepEqual(
    batch.aggregateEquity([entry('SBER', { equity: [equityPoint('2026-01-01T00:00:00Z', 0)] })]),
    [],
  )
})

test('aggregateEquity downsamples long curves but keeps the last point', () => {
  const long = []
  for (let index = 0; index < 40; index += 1) {
    long.push(equityPoint(`2026-01-01T00:${String(index).padStart(2, '0')}:00Z`, 100 + index))
  }
  const curve = batch.aggregateEquity([entry('SBER', { equity: long })], 10)
  assert.ok(curve.length <= 11, `expected downsampled curve, got ${curve.length}`)
  assert.equal(curve[curve.length - 1].datetime, '2026-01-01T00:39:00Z')
})

test('filterBatchSignals narrows by symbol, side, result and query', () => {
  const signals = batch.batchSignals([
    entry('SBER', {
      runId: 'r1',
      signals: [
        signal({ ordinal: 1, realizedPnl: 100, side: 'buy', reason: 'take profit' }),
        signal({ ordinal: 2, realizedPnl: -40, side: 'sell', reason: 'stop loss' }),
      ],
    }),
    entry('GAZP', {
      runId: 'r2',
      signals: [signal({ ordinal: 1, realizedPnl: 30, symbol: 'GAZP', time: '2026-04-01T10:00:00Z' })],
    }),
  ])

  const all = batch.EMPTY_BATCH_FILTER
  assert.equal(batch.filterBatchSignals(signals, all).length, 3)
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, symbol: 'GAZP' }).map((item) => item.key),
    ['r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, side: 'sell' }).map((item) => item.key),
    ['r1:2', 'r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, result: 'win' }).map((item) => item.key),
    ['r1:1', 'r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, result: 'loss' }).map((item) => item.key),
    ['r1:2'],
  )
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, query: '  STOP ' }).map((item) => item.key),
    ['r1:2'],
  )
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, query: 'gazp' }).map((item) => item.key),
    ['r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchSignals(signals, { ...all, symbol: 'SBER', side: 'sell', result: 'win' }),
    [],
  )
})

test('sortBatchSignals orders by symbol, time, qty, price and pnl in both directions', () => {
  const signals = batch.batchSignals([
    entry('SBER', {
      runId: 'r1',
      signals: [
        signal({ ordinal: 1, time: '2026-03-02T10:00:00Z', qty: 4, price: 200, realizedPnl: 50, realizedPnlPct: 2 }),
        signal({ ordinal: 2, time: '2026-03-01T10:00:00Z', qty: 8, price: 150, realizedPnl: -50, realizedPnlPct: -1 }),
      ],
    }),
    entry('GAZP', {
      runId: 'r2',
      signals: [
        signal({ ordinal: 1, symbol: 'GAZP', time: '2026-02-01T10:00:00Z', qty: 1, price: 100, realizedPnl: 10, realizedPnlPct: 0.5 }),
      ],
    }),
  ])
  const ids = (list) => list.map((item) => item.key)

  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'time', 'asc')), ['r2:1', 'r1:2', 'r1:1'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'time', 'desc')), ['r1:1', 'r1:2', 'r2:1'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'realizedPnl', 'asc')), ['r1:2', 'r2:1', 'r1:1'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'realizedPnlPct', 'desc')), ['r1:1', 'r2:1', 'r1:2'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'qty', 'asc')), ['r2:1', 'r1:1', 'r1:2'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'price', 'desc')), ['r1:1', 'r1:2', 'r2:1'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'symbol', 'asc')), ['r2:1', 'r1:2', 'r1:1'])
  assert.deepEqual(ids(batch.sortBatchSignals(signals, 'symbol', 'desc')), ['r1:2', 'r1:1', 'r2:1'])
  assert.equal(signals[0].key, 'r1:1')
})

test('sortBatchSignals keeps a stable deterministic order for equal values', () => {
  const signals = batch.batchSignals([
    entry('SBER', {
      runId: 'r1',
      signals: [
        signal({ ordinal: 2, realizedPnl: 0, time: '2026-03-02T10:00:00Z' }),
        signal({ ordinal: 1, realizedPnl: 0, time: '2026-03-01T10:00:00Z' }),
      ],
    }),
    entry('GAZP', {
      runId: 'r2',
      signals: [signal({ ordinal: 1, symbol: 'GAZP', realizedPnl: 0, time: '2026-03-01T10:00:00Z' })],
    }),
  ])
  assert.deepEqual(
    batch.sortBatchSignals(signals, 'realizedPnl', 'asc').map((item) => item.key),
    ['r1:1', 'r2:1', 'r1:2'],
  )
  assert.deepEqual(
    batch.sortBatchSignals(signals, 'realizedPnl', 'desc').map((item) => item.key),
    ['r1:1', 'r2:1', 'r1:2'],
  )
})

test('drillWindows frames daily context, hourly context and the signal minutes', () => {
  const windows = batch.drillWindows('2026-03-02T10:00:00Z')
  assert.deepEqual(windows.daily, {
    from: new Date(Date.UTC(2026, 2, 2) - 240 * 86_400_000).toISOString(),
    to: '2026-03-02T23:59:59.000Z',
  })
  assert.deepEqual(windows.hourly, {
    from: new Date(Date.UTC(2026, 2, 2) - 7 * 86_400_000).toISOString(),
    to: '2026-03-02T23:59:59.000Z',
  })
  assert.deepEqual(windows.minute, {
    from: '2026-03-02T09:30:00.000Z',
    to: '2026-03-02T10:30:00.000Z',
  })
  assert.equal(batch.DRILL_INTERVALS.daily, '1D')
  assert.equal(batch.DRILL_INTERVALS.hourly, '1h')
  assert.equal(batch.DRILL_INTERVALS.minute, '1min')
})

test('drillWindows rejects a broken stamp and clamps a wide explicit endTime', () => {
  assert.equal(batch.drillWindows(''), null)
  assert.equal(batch.drillWindows('not-a-date'), null)
  const windows = batch.drillWindows('2026-03-02T10:00:00Z', '2026-03-20T10:00:00Z')
  const minuteMs = Date.parse(windows.minute.to) - Date.parse(windows.minute.from)
  assert.ok(minuteMs <= batch.DRILL_MINUTE_MAX_DAYS * 86_400_000)
})

test('mapLimit keeps the input order and never exceeds the limit', async () => {
  let active = 0
  let peak = 0
  const items = Array.from({ length: 12 }, (_, index) => index)
  const results = await batch.mapLimit(items, 3, async (item) => {
    active += 1
    peak = Math.max(peak, active)
    await new Promise((resolve) => setTimeout(resolve, 1))
    active -= 1
    return item * 2
  })
  assert.deepEqual(results, items.map((item) => item * 2))
  assert.ok(peak <= 3, `expected at most 3 concurrent tasks, got ${peak}`)
  assert.ok(peak > 1, 'expected the pool to actually run tasks in parallel')
  assert.deepEqual(await batch.mapLimit([], 3, async (item) => item), [])
  assert.deepEqual(await batch.mapLimit([1, 2], 0, async (item) => item), [1, 2])
})

test('the batch screen renders the summary, the average equity and the signals table', () => {
  const screen = readSource('../src/modes/backtest/BatchResultsDashboard.tsx')
  assert.match(screen, /filteredBatchSummary\(/)
  assert.match(screen, /filteredEquity\(/)
  assert.match(screen, /EquityChart/)
  assert.match(screen, /filterBatchSignals\(/)
  assert.match(screen, /sortBatchSignals\(/)
  assert.match(screen, /mapLimit\(/)
  assert.match(screen, /fetchBacktestResult\(/)
  assert.match(screen, /setDrill\(sig\)/)
  assert.match(screen, /BatchTradeDrill/)
})

test('the drill-down reuses the day-mode PriceChart layout', () => {
  const drill = readSource('../src/modes/backtest/BatchTradeDrill.tsx')
  assert.match(drill, /from '@\/modes\/day\/PriceChart'/)
  assert.match(drill, /import '@\/modes\/day\/day.css'/)
  assert.match(drill, /className="day-mode bt-drill-charts"/)
  assert.match(drill, /pane: 'D1'/)
  assert.match(drill, /pane: 'H1'/)
  assert.match(drill, /pane: 'M1'/)
  assert.match(drill, /drillWindows\(/)
  assert.match(drill, /DRILL_INTERVALS/)
})

test('backtest mode shows the unified results screen for finished and multi-instrument runs', () => {
  const mode = readSource('../src/modes/backtest/BacktestMode.tsx')
  assert.match(mode, /const showBatch = batchRuns\.length > 1 \|\| Boolean\(activeRun && result\)/)
  assert.match(mode, /<BatchResultsDashboard/)
  assert.match(mode, /fetchBacktestRuns\(\{ batchId, limit: 100 \}\)/)
})

function resultFetchEffect(source) {
  const start = source.indexOf('const missing = doneRuns.filter')
  assert.ok(start >= 0, 'expected the result fetch effect')
  const end = source.indexOf('}, [doneRuns, loaded])', start)
  assert.ok(end >= 0, 'expected the fetch effect to depend on doneRuns and loaded')
  return source.slice(start, end)
}

test('the batch screen keeps in-flight results when doneRuns or seed change', () => {
  const screen = readSource('../src/modes/backtest/BatchResultsDashboard.tsx')
  assert.match(screen, /const mountedRef = useRef\(true\)/)
  assert.match(screen, /mountedRef\.current = false/)
  assert.doesNotMatch(screen, /let cancelled = false/)
  const effect = resultFetchEffect(screen)
  assert.doesNotMatch(effect, /cancelled/)
  assert.match(effect, /if \(!mountedRef\.current\) return/)
  assert.match(effect, /setLoaded\(/)
  assert.match(effect, /inFlight\.current\.delete\(run\.runId\)/)
  assert.doesNotMatch(effect, /return \(\) =>/)
})

test('switching batches remounts the batch screen instead of reusing its state', () => {
  const mode = readSource('../src/modes/backtest/BacktestMode.tsx')
  const start = mode.indexOf('<BatchResultsDashboard')
  assert.ok(start >= 0, 'expected the batch screen in backtest mode')
  const block = mode.slice(start, mode.indexOf('/>', start))
  assert.match(block, /key=\{unifiedRuns\[0\]\?\.batchId \?\? unifiedRuns\[0\]\?\.runId \?\? 'batch'\}/)
})

test('the empty signals table says "loading" while results are still on the way', () => {
  const screen = readSource('../src/modes/backtest/BatchResultsDashboard.tsx')
  const start = screen.indexOf('bt-log-empty')
  assert.ok(start >= 0, 'expected the empty table note')
  const empty = screen.slice(start).replace(/\s+/g, ' ')
  assert.match(
    empty,
    /summary\.pendingCount \|\| loadingResults \? t\('bt\.batch\.loading'\) : t\('bt\.state\.noTrades'\)/,
  )
})

test('aggregateEquity sorts unsorted curves and handles timezone offsets numerically', () => {
  const entries = [
    entry('SBER', {
      equity: [
        equityPoint('2026-01-02T00:00:00Z', 120),
        equityPoint('2026-01-01T03:00:00+03:00', 100),
      ],
    }),
  ]
  const curve = batch.aggregateEquity(entries)
  assert.equal(curve.length, 2)
  assert.equal(curve[0].equity, 100)
  assert.equal(curve[1].equity, 120)
})

test('sortBatchSignals compares timestamps numerically across timezone offsets', () => {
  const signals = batch.batchSignals([
    entry('SBER', {
      runId: 'r1',
      signals: [
        signal({ ordinal: 1, time: '2026-01-01T11:00:00+03:00' }), // 08:00Z
        signal({ ordinal: 2, time: '2026-01-01T09:00:00Z' }), // 09:00Z
      ],
    }),
  ])
  assert.deepEqual(
    batch.sortBatchSignals(signals, 'time', 'asc').map((item) => item.ordinal),
    [1, 2],
  )
})

test('drillWindows bounds hourly window on multi-year intervals to prevent 422', () => {
  const windows = batch.drillWindows('2020-01-01T10:00:00Z', '2026-01-01T10:00:00Z')
  const hourlyBars =
    Math.floor((Date.parse(windows.hourly.to) - Date.parse(windows.hourly.from)) / 3_600_000) + 1
  assert.ok(hourlyBars <= 10000, `hourly window had ${hourlyBars} bars`)
  const dailyBars =
    Math.floor((Date.parse(windows.daily.to) - Date.parse(windows.daily.from)) / 86_400_000) + 1
  assert.ok(dailyBars <= 10000, `daily window had ${dailyBars} bars`)
})

test('filterBatchSignals and filteredBatchSummary recompute KPIs and equity for date and symbol filters', () => {
  const entries = [
    entry('BTCUSDT', {
      runId: 'r1',
      kpis: { NET_PROFIT: 150, RETURN_PCT: 15 },
      equity: [
        equityPoint('2026-10-01T00:00:00Z', 1000),
        equityPoint('2026-10-15T00:00:00Z', 1100),
        equityPoint('2026-10-28T13:00:00Z', 1150),
      ],
      signals: [
        signal({ ordinal: 1, symbol: 'BTCUSDT', time: '2026-10-10T10:00:00Z', action: 'close', side: 'sell', realizedPnl: -50, realizedPnlPct: -5 }),
        signal({ ordinal: 2, symbol: 'BTCUSDT', time: '2026-10-28T13:20:00Z', action: 'close', side: 'buy', realizedPnl: 200, realizedPnlPct: 20 }),
      ],
    }),
    entry('ETHUSDT', {
      runId: 'r2',
      kpis: { NET_PROFIT: -20, RETURN_PCT: -2 },
      equity: [
        equityPoint('2026-10-01T00:00:00Z', 1000),
        equityPoint('2026-10-28T13:00:00Z', 980),
      ],
      signals: [
        signal({ ordinal: 1, symbol: 'ETHUSDT', time: '2026-10-20T10:00:00Z', action: 'close', side: 'sell', realizedPnl: -20, realizedPnlPct: -2 }),
      ],
    }),
  ]
  const all = batch.batchSignals(entries)
  const filter = { ...batch.EMPTY_BATCH_FILTER, symbol: 'BTCUSDT', dateFrom: '2026-10-15', dateTo: '2026-10-31' }
  const visible = batch.filterBatchSignals(all, filter)
  assert.deepEqual(visible.map((s) => s.key), ['r1:2'])

  const eq = batch.filteredEquity(entries, visible, filter)
  assert.equal(eq.length, 2)
  const sum = batch.filteredBatchSummary(entries, visible, eq, filter)
  assert.equal(sum.instrumentCount, 1)
  assert.equal(sum.totalPnl, 200)
  assert.equal(sum.winRate, 100)
  assert.equal(sum.totalSignals, 1)
  assert.equal(sum.bestSymbol, 'BTCUSDT')
})

test('groupRunBatches collapses multi-instrument batches into one topbar option', () => {
  const groups = batch.groupRunBatches([
    { ...entry('BTCUSDT', { runId: 'r1' }).run, batchId: 'b1', tradeCount: 3 },
    { ...entry('ETHUSDT', { runId: 'r2' }).run, batchId: 'b1', tradeCount: 2 },
    { ...entry('SBER', { runId: 'r3' }).run, batchId: null, tradeCount: 4 },
  ])
  assert.equal(groups.length, 2)
  assert.equal(groups[0].symbolCount, 2)
  assert.equal(groups[0].totalTrades, 5)
  assert.equal(groups[1].symbolCount, 1)
  assert.equal(groups[1].lead.symbol, 'SBER')
})
