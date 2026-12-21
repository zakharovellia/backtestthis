const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, relativePath), 'utf8')
}

const batch = createLoader().load('modes/backtest/batchResult.ts')

function trade(overrides) {
  return {
    id: 't',
    ordinal: 1,
    symbol: '',
    side: 'long',
    qty: 1,
    entryTime: '2026-03-02T10:00:00Z',
    entryPrice: 100,
    entryReason: '',
    exitTime: '2026-03-02T12:00:00Z',
    exitPrice: 101,
    exitReason: '',
    pnlAbs: 10,
    pnlPct: 1,
    bars: 2,
    maePct: null,
    mfePct: null,
    ...overrides,
  }
}

function equityPoint(datetime, value, buyHold = value) {
  return { datetime, equity: value, buyHoldEquity: buyHold, drawdownPct: null }
}

function entry(symbol, overrides = {}) {
  const trades = overrides.trades ?? []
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
      timeframe: 'H1',
      dateFrom: '2026-01-01',
      dateTo: '2026-03-01',
      status,
      netProfitPct: kpis.RETURN_PCT ?? null,
      tradeCount: trades.length,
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
            trades,
            waveSegments: [],
            waveSegmentsTruncated: false,
            markers: [],
            markersTruncated: false,
            eventsPage: { items: [], total: 0, limit: 100, nextCursor: null },
            monthlyReturns: [],
            pnlHistogram: [],
          },
    error: overrides.error ?? null,
  }
}

test('batchTrades tags every trade with its run and instrument', () => {
  const entries = [
    entry('SBER', { runId: 'r1', trades: [trade({ ordinal: 1 }), trade({ ordinal: 2 })] }),
    entry('GAZP', { runId: 'r2', trades: [trade({ ordinal: 1, symbol: 'GAZP' })] }),
    entry('LKOH', { runId: 'r3', trades: [trade({ ordinal: 1 })], result: null, status: 'running' }),
  ]
  const trades = batch.batchTrades(entries)
  assert.equal(trades.length, 3)
  assert.deepEqual(trades.map((item) => item.key), ['r1:1', 'r1:2', 'r2:1'])
  // Символ подставляется из прогона, если движок его не проставил.
  assert.deepEqual(trades.map((item) => item.symbol), ['SBER', 'SBER', 'GAZP'])
  assert.deepEqual(trades.map((item) => item.exchange), ['MOEX', 'MOEX', 'MOEX'])
  assert.equal(trades[0].timeframe, 'H1')
  assert.equal(trades[2].runId, 'r2')
})

test('batchSymbols lists every instrument of the batch, sorted', () => {
  const entries = [entry('SBER'), entry('GAZP', { result: null, status: 'running' }), entry('AFLT')]
  assert.deepEqual(batch.batchSymbols(entries), ['AFLT', 'GAZP', 'SBER'])
  assert.deepEqual(batch.batchSymbols([]), [])
})

test('batchSummary aggregates returns, trades, win rate and profit factor', () => {
  const entries = [
    entry('SBER', {
      kpis: { NET_PROFIT: 5000, RETURN_PCT: 5 },
      trades: [trade({ pnlAbs: 100 }), trade({ pnlAbs: -50, side: 'short' })],
    }),
    entry('GAZP', {
      kpis: { NET_PROFIT: -2000, RETURN_PCT: -2 },
      trades: [trade({ pnlAbs: -200 }), trade({ pnlAbs: 0 })],
    }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.instrumentCount, 2)
  assert.equal(summary.doneCount, 2)
  assert.equal(summary.totalPnl, 3000)
  assert.equal(summary.avgReturnPct, 1.5)
  assert.equal(summary.totalTrades, 4)
  // Решённых сделок три (нулевая не в счёте), прибыльных одна.
  assert.equal(summary.winRate, (1 / 3) * 100)
  assert.equal(summary.profitFactor, 100 / 250)
  assert.equal(summary.longCount, 3)
  assert.equal(summary.shortCount, 1)
  assert.equal(summary.bestSymbol, 'SBER')
  assert.equal(summary.bestReturnPct, 5)
  assert.equal(summary.worstSymbol, 'GAZP')
  assert.equal(summary.worstReturnPct, -2)
})

test('batchSummary stays consistent for a single instrument', () => {
  const entries = [
    entry('SBER', {
      kpis: { NET_PROFIT: 1000, RETURN_PCT: 10 },
      trades: [trade({ pnlAbs: 1000 })],
    }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.instrumentCount, 1)
  assert.equal(summary.avgReturnPct, 10)
  assert.equal(summary.totalPnl, 1000)
  assert.equal(summary.winRate, 100)
  assert.equal(summary.longCount, 1)
  assert.equal(summary.shortCount, 0)
  assert.equal(summary.bestSymbol, 'SBER')
  assert.equal(summary.worstSymbol, 'SBER')
})

test('batchSummary handles a batch with zero trades', () => {
  const entries = [
    entry('SBER', { kpis: { NET_PROFIT: 0, RETURN_PCT: 0 } }),
    entry('GAZP', { kpis: { NET_PROFIT: 0, RETURN_PCT: 0 } }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.totalTrades, 0)
  assert.equal(summary.winRate, null)
  assert.equal(summary.profitFactor, null)
  assert.equal(summary.avgReturnPct, 0)
  assert.equal(summary.totalPnl, 0)
  assert.equal(summary.longCount, 0)
})

test('batchSummary counts pending and failed runs but never mixes them into metrics', () => {
  const entries = [
    entry('SBER', { kpis: { NET_PROFIT: 100, RETURN_PCT: 1 }, trades: [trade()] }),
    entry('GAZP', { result: null, status: 'running', kpis: {} }),
    entry('LKOH', { result: null, status: 'error', kpis: {} }),
    entry('AFLT', { result: null, status: 'cancelled', kpis: {} }),
  ]
  const summary = batch.batchSummary(entries)
  assert.equal(summary.instrumentCount, 4)
  assert.equal(summary.doneCount, 1)
  assert.equal(summary.pendingCount, 1)
  assert.equal(summary.failedCount, 2)
  assert.equal(summary.totalTrades, 1)
  assert.equal(summary.totalPnl, 100)
  assert.equal(summary.avgReturnPct, 1)
})

test('batchSummary counts finished runs separately from loaded results', () => {
  // Экран сводки грузит результаты порциями, но «готово» — это про статус прогона.
  const entries = [
    entry('SBER', { kpis: { NET_PROFIT: 100, RETURN_PCT: 1 }, trades: [trade()] }),
    entry('GAZP', { kpis: { NET_PROFIT: 200, RETURN_PCT: 2 }, trades: [trade()] }),
  ]
  const summary = batch.batchSummary([entries[0], { ...entries[1], result: null }])
  assert.equal(summary.doneCount, 2)
  assert.equal(summary.totalTrades, 1)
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
  assert.equal(summary.totalTrades, null)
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
  // Средняя кривая: 100 → 100, просадки нет, хотя у SBER она 40%.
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
  // 100 → 100 → 115: пик 115 в конце, просадки нет.
  assert.deepEqual(
    curve.map((point) => point.drawdownPct),
    [0, 0, 0],
  )
})

test('aggregateEquity reports a drawdown of the averaged curve', () => {
  const entries = [
    entry('SBER', {
      equity: [
        equityPoint('2026-01-01T00:00:00Z', 100),
        equityPoint('2026-01-02T00:00:00Z', 120),
        equityPoint('2026-01-03T00:00:00Z', 90),
      ],
    }),
    entry('GAZP', {
      equity: [
        equityPoint('2026-01-01T00:00:00Z', 100),
        equityPoint('2026-01-02T00:00:00Z', 80),
        equityPoint('2026-01-03T00:00:00Z', 110),
      ],
    }),
  ]
  const curve = batch.aggregateEquity(entries)
  // Средняя: 100 → 100 → 100.
  assert.deepEqual(
    curve.map((point) => point.equity),
    [100, 100, 100],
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
  // Нулевой стартовый капитал нормировать нельзя.
  assert.deepEqual(
    batch.aggregateEquity([entry('SBER', { equity: [equityPoint('2026-01-01T00:00:00Z', 0)] })]),
    [],
  )
})

test('aggregateEquity downsamples long curves but keeps the last point', () => {
  const equity = []
  for (let index = 0; index < 100; index += 1) {
    const day = String(index + 1).padStart(2, '0')
    equity.push(equityPoint(`2026-01-${day <= '31' ? day : '31'}T00:00:00Z`, 100 + index))
  }
  const long = []
  for (let index = 0; index < 40; index += 1) {
    long.push(equityPoint(`2026-01-01T00:${String(index).padStart(2, '0')}:00Z`, 100 + index))
  }
  const curve = batch.aggregateEquity([entry('SBER', { equity: long })], 10)
  assert.ok(curve.length <= 11, `expected downsampled curve, got ${curve.length}`)
  assert.equal(curve[curve.length - 1].datetime, '2026-01-01T00:39:00Z')
})

test('filterBatchTrades narrows by symbol, side, result and query', () => {
  const trades = batch.batchTrades([
    entry('SBER', {
      runId: 'r1',
      trades: [
        trade({ ordinal: 1, pnlAbs: 100, side: 'long', exitReason: 'take profit' }),
        trade({ ordinal: 2, pnlAbs: -40, side: 'short', exitReason: 'stop loss' }),
      ],
    }),
    entry('GAZP', {
      runId: 'r2',
      trades: [trade({ ordinal: 1, pnlAbs: 30, symbol: 'GAZP', entryTime: '2026-04-01T10:00:00Z' })],
    }),
  ])

  const all = batch.EMPTY_BATCH_FILTER
  assert.equal(batch.filterBatchTrades(trades, all).length, 3)
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, symbol: 'GAZP' }).map((item) => item.key),
    ['r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, side: 'short' }).map((item) => item.key),
    ['r1:2'],
  )
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, result: 'win' }).map((item) => item.key),
    ['r1:1', 'r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, result: 'loss' }).map((item) => item.key),
    ['r1:2'],
  )
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, query: '  STOP ' }).map((item) => item.key),
    ['r1:2'],
  )
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, query: 'gazp' }).map((item) => item.key),
    ['r2:1'],
  )
  assert.deepEqual(
    batch.filterBatchTrades(trades, { ...all, symbol: 'SBER', side: 'short', result: 'win' }),
    [],
  )
})

test('sortBatchTrades orders by symbol, times, pnl and bars in both directions', () => {
  const trades = batch.batchTrades([
    entry('SBER', {
      runId: 'r1',
      trades: [
        trade({ ordinal: 1, entryTime: '2026-03-02T10:00:00Z', exitTime: '2026-03-02T12:00:00Z', pnlAbs: 50, pnlPct: 2, bars: 4 }),
        trade({ ordinal: 2, entryTime: '2026-03-01T10:00:00Z', exitTime: '2026-03-03T12:00:00Z', pnlAbs: -50, pnlPct: -1, bars: 8 }),
      ],
    }),
    entry('GAZP', {
      runId: 'r2',
      trades: [
        trade({ ordinal: 1, symbol: 'GAZP', entryTime: '2026-02-01T10:00:00Z', exitTime: '2026-02-01T12:00:00Z', pnlAbs: 10, pnlPct: 0.5, bars: 1 }),
      ],
    }),
  ])
  const ids = (list) => list.map((item) => item.key)

  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'entryTime', 'asc')), ['r2:1', 'r1:2', 'r1:1'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'entryTime', 'desc')), ['r1:1', 'r1:2', 'r2:1'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'exitTime', 'asc')), ['r2:1', 'r1:1', 'r1:2'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'pnlAbs', 'asc')), ['r1:2', 'r2:1', 'r1:1'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'pnlPct', 'desc')), ['r1:1', 'r2:1', 'r1:2'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'bars', 'asc')), ['r2:1', 'r1:1', 'r1:2'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'symbol', 'asc')), ['r2:1', 'r1:2', 'r1:1'])
  assert.deepEqual(ids(batch.sortBatchTrades(trades, 'symbol', 'desc')), ['r1:2', 'r1:1', 'r2:1'])
  // Исходный массив не мутируется.
  assert.equal(trades[0].key, 'r1:1')
})

test('sortBatchTrades keeps a stable deterministic order for equal values', () => {
  const trades = batch.batchTrades([
    entry('SBER', {
      runId: 'r1',
      trades: [
        trade({ ordinal: 2, pnlAbs: 0, entryTime: '2026-03-02T10:00:00Z' }),
        trade({ ordinal: 1, pnlAbs: 0, entryTime: '2026-03-01T10:00:00Z' }),
      ],
    }),
    entry('GAZP', {
      runId: 'r2',
      trades: [trade({ ordinal: 1, symbol: 'GAZP', pnlAbs: 0, entryTime: '2026-03-01T10:00:00Z' })],
    }),
  ])
  assert.deepEqual(
    batch.sortBatchTrades(trades, 'pnlAbs', 'asc').map((item) => item.key),
    ['r1:1', 'r2:1', 'r1:2'],
  )
  assert.deepEqual(
    batch.sortBatchTrades(trades, 'pnlAbs', 'desc').map((item) => item.key),
    ['r1:1', 'r2:1', 'r1:2'],
  )
})

test('drillWindows frames daily context, hourly context and the trade minutes', () => {
  const windows = batch.drillWindows('2026-03-02T10:00:00Z', '2026-03-02T12:30:00Z')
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
    to: '2026-03-02T13:00:00.000Z',
  })
  assert.equal(batch.DRILL_INTERVALS.daily, '1D')
  assert.equal(batch.DRILL_INTERVALS.hourly, '1h')
  assert.equal(batch.DRILL_INTERVALS.minute, '1min')
})

test('drillWindows clamps a very long trade to the minute fetch limit', () => {
  const windows = batch.drillWindows('2026-03-02T10:00:00Z', '2026-03-20T10:00:00Z')
  const minuteMs = Date.parse(windows.minute.to) - Date.parse(windows.minute.from)
  assert.ok(minuteMs <= batch.DRILL_MINUTE_MAX_DAYS * 86_400_000)
  // Окно режется от начала (вход − отступ), поэтому конец — 09:30 + 2 дня.
  assert.equal(windows.minute.from, '2026-03-02T09:30:00.000Z')
  assert.equal(windows.minute.to, '2026-03-04T09:30:00.000Z')
  // Дневка всё равно покрывает весь срок сделки.
  assert.equal(windows.daily.to, '2026-03-20T23:59:59.000Z')
})

test('drillWindows rejects a broken entry stamp and normalises a reversed exit', () => {
  assert.equal(batch.drillWindows('', '2026-03-02T12:00:00Z'), null)
  assert.equal(batch.drillWindows('not-a-date', '2026-03-02T12:00:00Z'), null)
  const windows = batch.drillWindows('2026-03-02T10:00:00Z', '2026-03-01T12:00:00Z')
  assert.equal(windows.daily.to, '2026-03-02T23:59:59.000Z')
  assert.equal(windows.minute.to, '2026-03-02T10:30:00.000Z')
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
  // Мусорный лимит не должен ломать пул.
  assert.deepEqual(await batch.mapLimit([1, 2], 0, async (item) => item), [1, 2])
})

test('the batch screen renders the summary, the average equity and the trade table', () => {
  const screen = readSource('../src/modes/backtest/BatchResultsDashboard.tsx')
  assert.match(screen, /batchSummary\(/)
  assert.match(screen, /aggregateEquity\(/)
  assert.match(screen, /EquityChart/)
  assert.match(screen, /filterBatchTrades\(/)
  assert.match(screen, /sortBatchTrades\(/)
  assert.match(screen, /mapLimit\(/)
  assert.match(screen, /fetchBacktestResult\(/)
  assert.match(screen, /setDrill\(trade\)/)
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

test('backtest mode shows the batch screen for multi-instrument runs', () => {
  const mode = readSource('../src/modes/backtest/BacktestMode.tsx')
  assert.match(mode, /const showBatch = batchRuns\.length > 1/)
  assert.match(mode, /<BatchResultsDashboard/)
  assert.match(mode, /fetchBacktestRuns\(\{ batchId, limit: 100 \}\)/)
})

/** Тело эффекта догрузки результатов: от фильтра missing до списка зависимостей. */
function resultFetchEffect(source) {
  const start = source.indexOf('const missing = doneRuns.filter')
  assert.ok(start >= 0, 'expected the result fetch effect')
  const end = source.indexOf('}, [doneRuns, loaded])', start)
  assert.ok(end >= 0, 'expected the fetch effect to depend on doneRuns and loaded')
  return source.slice(start, end)
}

test('the batch screen keeps in-flight results when doneRuns or seed change', () => {
  const screen = readSource('../src/modes/backtest/BatchResultsDashboard.tsx')
  // Отмена привязана к жизни компонента, а не к перезапуску эффекта.
  assert.match(screen, /const mountedRef = useRef\(true\)/)
  assert.match(screen, /mountedRef\.current = false/)
  assert.doesNotMatch(screen, /let cancelled = false/)
  const effect = resultFetchEffect(screen)
  // Результаты и снятие отметок в inFlight не должны зависеть от отмены:
  // иначе прогон навсегда остаётся «в полёте» и спиннер не гаснет.
  assert.doesNotMatch(effect, /cancelled/)
  assert.match(effect, /if \(!mountedRef\.current\) return/)
  assert.match(effect, /setLoaded\(/)
  assert.match(effect, /inFlight\.current\.delete\(run\.runId\)/)
  // Уборки, отменяющей запросы, у эффекта нет.
  assert.doesNotMatch(effect, /return \(\) =>/)
})

test('switching batches remounts the batch screen instead of reusing its state', () => {
  const mode = readSource('../src/modes/backtest/BacktestMode.tsx')
  const start = mode.indexOf('<BatchResultsDashboard')
  assert.ok(start >= 0, 'expected the batch screen in backtest mode')
  const block = mode.slice(start, mode.indexOf('/>', start))
  // Без key React переиспользует инстанс и тянет drill/filter/loaded прошлого батча.
  assert.match(block, /key=\{batchRuns\[0\]\?\.batchId \?\? batchRuns\[0\]\?\.runId \?\? 'batch'\}/)
})

test('the empty trade table says "loading" while results are still on the way', () => {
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

test('sortBatchTrades compares timestamps numerically across timezone offsets', () => {
  const trades = batch.batchTrades([
    entry('SBER', {
      runId: 'r1',
      trades: [
        trade({ ordinal: 1, entryTime: '2026-01-01T11:00:00+03:00' }), // 08:00Z
        trade({ ordinal: 2, entryTime: '2026-01-01T09:00:00Z' }), // 09:00Z
      ],
    }),
  ])
  assert.deepEqual(
    batch.sortBatchTrades(trades, 'entryTime', 'asc').map((item) => item.ordinal),
    [1, 2],
  )
})

test('drillWindows bounds hourly window on multi-year trades to prevent 422', () => {
  const windows = batch.drillWindows('2020-01-01T10:00:00Z', '2026-01-01T10:00:00Z')
  const hourlyBars =
    Math.floor((Date.parse(windows.hourly.to) - Date.parse(windows.hourly.from)) / 3_600_000) + 1
  assert.ok(hourlyBars <= 10000, `hourly window had ${hourlyBars} bars`)
  const dailyBars =
    Math.floor((Date.parse(windows.daily.to) - Date.parse(windows.daily.from)) / 86_400_000) + 1
  assert.ok(dailyBars <= 10000, `daily window had ${dailyBars} bars`)
})
