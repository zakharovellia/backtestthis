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

const result = loadTs('../src/modes/backtest/backtestResult.ts')
const format = loadTs('../src/modes/backtest/backtestFormat.ts')

const payload = {
  run: {
    run_id: 'r1',
    batch_id: 'b1',
    strategy_name: 'Krechetov Waves',
    version_hash: 'a'.repeat(64),
    symbol: 'BTC',
    exchange: 'HYPERLIQUID',
    date_from: '2026-01-01',
    date_to: '2026-03-01',
    status: 'done',
    net_profit_pct: 12.5,
    trade_count: 3,
    created_at: '2026-03-01T10:00:00Z',
    progress_completed: 500,
    progress_total: 500,
    stage: 'done',
  },
  kpis: {
    NET_PROFIT: 12500,
    RETURN_PCT: 12.5,
    SHARPE: null,
    BOGUS: 'not-a-number',
  },
  equity: [
    { datetime: '2026-01-01T00:00:00Z', equity: 100000, buy_hold_equity: 100000, drawdown_pct: 0 },
    { datetime: '2026-03-01T00:00:00Z', equity: 112500, buy_hold_equity: 105000, drawdown_pct: -3.5 },
  ],
  signals: [
    {
      id: 's1',
      ordinal: 1,
      symbol: 'BTC',
      time: '2026-01-02T00:00:00Z',
      side: 'buy',
      action: 'open',
      qty: 1,
      price: 100,
      position_side: 'long',
      position_qty: 1,
      avg_price: 100,
      stop_loss: 95,
      take_profit: 110,
      commission: 0.04,
      realized_pnl: 0,
      realized_pnl_pct: 0,
      reason: 'entry_break',
    },
    {
      id: 's2',
      ordinal: 2,
      symbol: 'BTC',
      time: '2026-01-03T00:00:00Z',
      side: 'sell',
      action: 'close',
      qty: 1,
      price: 110,
      position_side: 'flat',
      position_qty: 0,
      avg_price: 0,
      stop_loss: null,
      take_profit: null,
      commission: 0.044,
      realized_pnl: 9.916,
      realized_pnl_pct: 9.916,
      reason: 'exit_tp',
    },
  ],
  wave_segments: [
    {
      ordinal: 1,
      side: 'long',
      status: 'armed',
      armed_at: '2026-01-02T00:00:00Z',
      ended_at: '2026-01-03T00:00:00Z',
      p1: { time: '2026-01-01T00:00:00Z', price: 1 },
      n1: { time: '2026-01-01T06:00:00Z', price: 0.5 },
      p2: { time: '2026-01-02T00:00:00Z', price: 1.4 },
      n2: { time: '2026-01-02T12:00:00Z', price: 0.9 },
      wave_end_price: 1.6,
      neck_end_price: 0.95,
      trigger_price: 1.45,
    },
  ],
  wave_segments_truncated: true,
  markers: [
    {
      ordinal: 1,
      time: '2026-01-02T00:00:00Z',
      kind: 'entry_break',
      side: 'long',
      trade_ordinal: 1,
      price: 100,
      stop_loss: 95,
      take_profit: 120,
      qty: 1,
      message: 'breakout',
    },
    {
      ordinal: 2,
      time: '2026-01-02T12:00:00Z',
      kind: 'move_sl_be',
      side: 'long',
      trade_ordinal: 1,
      price: 104,
      stop_loss: 100,
      take_profit: 120,
      qty: 1,
      message: 'be',
    },
  ],
  markers_truncated: false,
  events_page: {
    items: [
      {
        ordinal: 1,
        time: '2026-01-02T00:00:00Z',
        kind: 'entry_break',
        is_marker: true,
        side: 'long',
        trade_ordinal: 1,
        message: 'm',
        price: 100,
        stop_loss: null,
        take_profit: null,
        qty: 1,
        payload: { wave: 1 },
      },
      {
        ordinal: 2,
        time: '2026-01-02T12:00:00Z',
        kind: 'setup_armed',
        is_marker: false,
        side: 'short',
        trade_ordinal: null,
        message: 'armed',
        price: 99,
        stop_loss: null,
        take_profit: null,
        qty: null,
        payload: {},
      },
    ],
    total: 250,
    limit: 100,
    next_cursor: 100,
  },
  monthly_returns: [{ month: '2026-01', return_pct: 5 }],
  pnl_histogram: [{ from_pct: -1, to_pct: 0, count: 2 }],
}

test('parseBacktestResult normalizes the snake_case payload', () => {
  const parsed = result.parseBacktestResult(payload)
  assert.equal(parsed.run.runId, 'r1')
  assert.equal(parsed.run.status, 'done')
  assert.equal(parsed.run.dateFrom, '2026-01-01')
  assert.equal(parsed.kpis.NET_PROFIT, 12500)
  assert.equal(parsed.kpis.SHARPE, null)
  assert.equal(parsed.kpis.BOGUS, null)
  assert.equal(parsed.equity.length, 2)
  assert.equal(parsed.equity[1].buyHoldEquity, 105000)
  assert.equal(parsed.signals.length, 2)
  assert.equal(parsed.signals[0].action, 'open')
  assert.equal(parsed.signals[0].reason, 'entry_break')
  assert.equal(parsed.signals[1].action, 'close')
  assert.equal(parsed.signals[1].realizedPnl, 9.916)
  assert.equal(parsed.waveSegments[0].p2.price, 1.4)
  assert.equal(parsed.waveSegments[0].waveEndPrice, 1.6)
  assert.equal(parsed.waveSegmentsTruncated, true)
  assert.equal(parsed.markers[1].kind, 'move_sl_be')
  assert.equal(parsed.markersTruncated, false)
  assert.equal(parsed.eventsPage.total, 250)
  assert.equal(parsed.eventsPage.nextCursor, 100)
  assert.equal(parsed.eventsPage.items[1].kind, 'setup_armed')
  assert.equal(parsed.monthlyReturns[0].returnPct, 5)
  assert.equal(parsed.pnlHistogram[0].count, 2)
})

test('parseBacktestResult accepts kpi lists and empty payloads honestly', () => {
  const list = result.parseBacktestResult({ kpis: [{ code: 'SHARPE', value: 1.4 }] })
  assert.equal(list.kpis.SHARPE, 1.4)
  const empty = result.parseBacktestResult(null)
  assert.deepEqual(empty.signals, [])
  assert.deepEqual(empty.waveSegments, [])
  assert.deepEqual(empty.markers, [])
  assert.equal(empty.eventsPage.nextCursor, null)
  assert.equal(empty.eventsPage.total, 0)
})

test('parseBacktestStatus maps known states and falls back honestly', () => {
  assert.equal(result.parseBacktestStatus('running'), 'running')
  assert.equal(result.parseBacktestStatus('cancelled'), 'cancelled')
  assert.equal(result.parseBacktestStatus(undefined), 'pending')
  assert.equal(result.parseBacktestStatus('weird'), 'error')
})

test('runIsTerminal and progressPercent report status and progress', () => {
  assert.equal(result.runIsTerminal('done'), true)
  assert.equal(result.runIsTerminal('running'), false)
  assert.equal(result.runInProgress('pending'), true)
  assert.equal(result.progressPercent({ progressCompleted: 25, progressTotal: 100 }), 25)
  assert.equal(result.progressPercent({ progressCompleted: 1, progressTotal: 0 }), null)
})

test('waveLines builds the zigzag, wave, neck and trigger lines', () => {
  const seg = result.parseBacktestResult(payload).waveSegments[0]
  const lines = result.waveLines(seg)
  assert.equal(lines.zigzag.length, 4)
  assert.equal(lines.zigzag[0].price, 1)
  assert.equal(lines.wave.length, 2)
  assert.equal(lines.wave[1].price, 1.6)
  assert.equal(lines.wave[1].time, '2026-01-03T00:00:00Z')
  assert.equal(lines.neck[1].price, 0.95)
  assert.equal(lines.trigger.length, 2)
  assert.equal(lines.trigger[0].price, 1.45)
})

test('mergeEventsPage dedupes by ordinal and advances the cursor', () => {
  const first = result.parseEventsPage(payload.events_page)
  const second = result.parseEventsPage({
    items: [
      { ordinal: 2, time: '2026-01-02T12:00:00Z', kind: 'setup_armed', side: 'short', message: 'dup' },
      { ordinal: 3, time: '2026-01-03T00:00:00Z', kind: 'exit_tp', side: 'long', message: 'tp' },
    ],
    total: 250,
    limit: 100,
    next_cursor: 200,
  })
  const merged = result.mergeEventsPage(first, second)
  assert.equal(merged.items.length, 3)
  assert.equal(merged.items[2].ordinal, 3)
  assert.equal(merged.nextCursor, 200)
  assert.equal(merged.total, 250)
})

test('filterEvents keeps every event when filters are empty and narrows by group, side and query', () => {
  const events = result.parseEventsPage(payload.events_page).items
  const all = result.filterEvents(events, { groups: [], side: 'all', query: '' })
  assert.equal(all.length, events.length)
  const entries = result.filterEvents(events, { groups: ['entry'], side: 'all', query: '' })
  assert.deepEqual(
    entries.map((event) => event.kind),
    ['entry_break'],
  )
  const notes = result.filterEvents(events, { groups: ['note'], side: 'all', query: '' })
  assert.deepEqual(
    notes.map((event) => event.kind),
    ['setup_armed'],
  )
  const shorts = result.filterEvents(events, { groups: [], side: 'short', query: '' })
  assert.deepEqual(
    shorts.map((event) => event.ordinal),
    [2],
  )
  const searched = result.filterEvents(events, { groups: [], side: 'all', query: 'armed' })
  assert.deepEqual(
    searched.map((event) => event.ordinal),
    [2],
  )
})

test('eventKindCounts and eventGroup classify every kind', () => {
  const events = result.parseEventsPage(payload.events_page).items
  const counts = result.eventKindCounts(events)
  assert.equal(counts.entry, 1)
  assert.equal(counts.note, 1)
  assert.equal(result.eventGroup('move_sl_be'), 'be')
  assert.equal(result.eventGroup('trail'), 'stop')
  assert.equal(result.eventGroup('exit_timeout'), 'timeout')
  assert.equal(result.eventGroup('exit_sl'), 'exit')
})

test('filterSignals and sortSignals control the signals table', () => {
  const signals = result.parseSignals([
    {
      id: 'a',
      ordinal: 1,
      time: '2026-01-02T00:00:00Z',
      side: 'buy',
      action: 'open',
      qty: 10,
      price: 100,
      position_side: 'long',
      position_qty: 10,
      avg_price: 100,
      realized_pnl: 0,
      realized_pnl_pct: 0,
    },
    {
      id: 'b',
      ordinal: 2,
      time: '2026-01-03T00:00:00Z',
      side: 'sell',
      action: 'close',
      qty: 10,
      price: 110,
      position_side: 'flat',
      position_qty: 0,
      avg_price: 0,
      realized_pnl: 100,
      realized_pnl_pct: 5,
    },
    {
      id: 'c',
      ordinal: 3,
      time: '2026-01-04T00:00:00Z',
      side: 'buy',
      action: 'close',
      qty: 5,
      price: 105,
      position_side: 'flat',
      position_qty: 0,
      avg_price: 0,
      realized_pnl: -30,
      realized_pnl_pct: -3,
    },
  ])
  assert.equal(result.filterSignals(signals, { side: 'buy', result: 'all' }).length, 2)
  assert.equal(result.filterSignals(signals, { side: 'all', result: 'win' }).length, 1)
  assert.equal(result.filterSignals(signals, { side: 'all', result: 'loss' }).length, 1)
  const sorted = result.sortSignals(signals, 'realizedPnlPct', 'desc')
  assert.equal(sorted[0].id, 'b')
})

test('signalsToCsv escapes reasons and keeps the header', () => {
  const signals = result.parseSignals([
    {
      id: 'a',
      ordinal: 1,
      symbol: 'BTC',
      time: '2026-01-02T00:00:00Z',
      side: 'buy',
      action: 'open',
      qty: 1,
      price: 100,
      position_side: 'long',
      position_qty: 1,
      avg_price: 100,
      stop_loss: 95,
      take_profit: 110,
      commission: 0.04,
      realized_pnl: 0,
      realized_pnl_pct: 0,
      reason: 'entry, break',
    },
  ])
  const csv = result.signalsToCsv(signals)
  const lines = csv.split('\n')
  assert.equal(lines[0].split(',').length, 16)
  assert.ok(lines[1].includes('"entry, break"'))
})

test('periodRange supports the rail presets', () => {
  assert.deepEqual(result.periodRange('1m', '2026-06-15'), { from: '2026-05-15', to: '2026-06-15' })
  assert.deepEqual(result.periodRange('3m', '2026-06-15'), { from: '2026-03-15', to: '2026-06-15' })
  assert.deepEqual(result.periodRange('ytd', '2026-06-15'), { from: '2026-01-01', to: '2026-06-15' })
  assert.deepEqual(result.periodRange('all', '2026-06-15'), { from: '2000-01-01', to: '2026-06-15' })
})

test('formatPercent and formatUtcTime keep the sign and the UTC suffix', () => {
  const positive = format.formatPercent(12.5, 'ru', 1)
  assert.ok(positive.includes('12,5'))
  assert.ok(positive.startsWith('+'))
  assert.equal(format.formatPercent(null, 'ru'), '—')
  const stamp = format.formatUtcTime('2026-01-02T03:04:05Z', 'en')
  assert.ok(stamp.endsWith('Z'))
  assert.ok(stamp.includes('2026'))
  assert.equal(format.formatVersionHash('a'.repeat(64)), 'a'.repeat(12))
})

test('waveLines deduplicates repeated timestamps into a strictly increasing series', () => {
  const parsed = result.parseBacktestResult({
    wave_segments: [
      {
        ordinal: 1,
        side: 'long',
        status: 'armed',
        armed_at: '2026-01-02T00:00:00Z',
        ended_at: '2026-01-02T00:00:00Z',
        p1: { time: '2026-01-01T00:00:00Z', price: 1 },
        n1: { time: '2026-01-01T06:00:00Z', price: 0.5 },
        p2: { time: '2026-01-01T00:00:00Z', price: 1.4 },
        n2: { time: '2026-01-01T06:00:00Z', price: 0.9 },
        wave_end_price: 1.6,
        neck_end_price: 0.95,
        trigger_price: 1.45,
      },
    ],
  })
  const lines = result.waveLines(parsed.waveSegments[0])
  const times = lines.zigzag.map((point) => point.time)
  assert.deepEqual(times, ['2026-01-01T00:00:00Z', '2026-01-01T06:00:00Z'])
  assert.equal(lines.zigzag[0].price, 1.4)
  assert.equal(lines.zigzag[1].price, 0.9)
  assert.equal(lines.wave.length, 2)
  assert.equal(lines.wave[1].price, 1.6)
  assert.equal(lines.trigger.length, 1)
})

test('eventKindFilter maps log groups to the event kinds sent to the server', () => {
  assert.deepEqual(result.eventKindFilter([]), [])
  assert.deepEqual(result.eventKindFilter(['stop']), ['trail'])
  assert.deepEqual(result.eventKindFilter(['be']), ['move_sl_be'])
  assert.deepEqual(result.eventKindFilter(['timeout']), ['exit_timeout'])
  assert.deepEqual(result.eventKindFilter(['exit']), [
    'exit_tp',
    'exit_sl',
    'exit_signal',
    'exit_session_end',
    'exit_end_of_test',
  ])
  assert.deepEqual(result.eventKindFilter(['entry']), [
    'trigger_armed',
    'entry_skipped',
    'order_placed',
    'entry_market',
    'entry_break',
    'entry_touch',
  ])
})

test('eventRequestQuery carries the kind and side filters and the cursor', () => {
  const query = result.eventRequestQuery('r1', {
    kinds: ['trail', 'exit_tp'],
    side: 'short',
    cursor: 100,
    limit: 100,
  })
  assert.deepEqual(query[0], ['run_id', 'r1'])
  assert.deepEqual(
    query.filter(([key]) => key === 'kind').map(([, value]) => value),
    ['trail', 'exit_tp'],
  )
  assert.ok(query.some(([key, value]) => key === 'side' && value === 'short'))
  assert.ok(query.some(([key, value]) => key === 'cursor' && value === '100'))
  assert.ok(query.some(([key, value]) => key === 'limit' && value === '100'))

  const unfiltered = result.eventRequestQuery('r1', { kinds: [], limit: 100 })
  assert.ok(!unfiltered.some(([key]) => key === 'kind'))
  assert.ok(!unfiltered.some(([key]) => key === 'side'))
  assert.ok(!unfiltered.some(([key]) => key === 'cursor'))
})

test('resultIsCurrent rejects a stale run that resolved after the next one opened', () => {
  assert.equal(result.resultIsCurrent(2, 2, 'run-b', 'run-b'), true)
  assert.equal(result.resultIsCurrent(1, 2, 'run-a', 'run-b'), false)
  assert.equal(result.resultIsCurrent(2, 2, 'run-a', 'run-b'), false)
  assert.equal(result.resultIsCurrent(2, 2, 'run-b', null), false)
})

test('quoteWindowBounds keeps an ISO timestamp and only pads a bare date', () => {
  assert.deepEqual(result.quoteWindowBounds('2026-01-01', '2026-03-01'), {
    from: '2026-01-01T00:00:00Z',
    to: '2026-03-01T23:59:59Z',
  })
  // The run stores its range as a date, but a timestamp must pass untouched:
  // `${from}T00:00:00Z` would build `...ZT00:00:00Z` and FetchQuotes 422s it.
  assert.deepEqual(result.quoteWindowBounds('2026-01-01T09:30:00Z', '2026-03-01T17:45:00Z'), {
    from: '2026-01-01T09:30:00Z',
    to: '2026-03-01T17:45:00Z',
  })
  assert.deepEqual(result.quoteWindowBounds('2026-01-01T09:30:00', '2026-03-01T17:45:00'), {
    from: '2026-01-01T09:30:00',
    to: '2026-03-01T17:45:00',
  })
})

test('boundQuoteWindow keeps a window under the bar limit as requested', () => {
  const window = { from: '2026-01-01T00:00:00Z', to: '2026-01-10T00:00:00Z' }
  assert.deepEqual(result.boundQuoteWindow(window, '1h'), window)
  assert.deepEqual(result.boundQuoteWindow(window, '1D'), window)
  // A window that cannot be parsed is passed through so FetchQuotes explains.
  const broken = { from: 'nope', to: '2026-01-10T00:00:00Z' }
  assert.deepEqual(result.boundQuoteWindow(broken, '1h'), broken)
})

test('boundQuoteWindow clips a wide intraday range to the newest limit bars', () => {
  const window = result.quoteWindowBounds('2026-01-01', '2026-03-01')
  const clipped = result.boundQuoteWindow(window, '1min')
  assert.ok(clipped.from > window.from, 'a 2-month 1min range must be clipped')
  assert.equal(clipped.to, window.to)
  const start = Date.parse(clipped.from)
  const end = Date.parse(clipped.to)
  const bars = Math.floor((end - start) / 60_000) + 1
  assert.ok(bars <= result.QUOTE_BAR_LIMIT, `clipped window holds ${bars} bars`)
  // 2026-03-01T23:59:59Z minus 9999 minutes, snapped forward to the minute grid.
  assert.equal(clipped.from, '2026-02-23T01:21:00Z')
  assert.ok(bars >= result.QUOTE_BAR_LIMIT - 1, `clipped window keeps ${bars} of the last bars`)
  // An explicit limit is honoured too: the last 24 hourly buckets end here,
  // snapped forward to the hour grid.
  const tiny = result.boundQuoteWindow(window, '1h', 24)
  assert.equal(tiny.from, '2026-03-01T01:00:00Z')
  assert.equal(tiny.to, window.to)
  assert.ok(Math.floor((Date.parse(tiny.to) - Date.parse(tiny.from)) / 3_600_000) + 1 <= 24)
})

test('parseMarkerKind and eventGroup support the runtime entry_market marker', () => {
  assert.equal(result.parseMarkerKind('entry_market'), 'entry_market')
  assert.equal(result.eventGroup('entry_market'), 'entry')
  assert.ok(result.MARKER_KINDS.includes('entry_market'))
  assert.ok(result.EVENT_KINDS.includes('entry_market'))
  const parsed = result.parseMarkers([
    {
      ordinal: 1,
      time: '2026-01-02T00:00:00Z',
      kind: 'entry_market',
      side: 'short',
      trade_ordinal: 4,
      price: 101.5,
      qty: 2,
      message: 'market',
    },
  ])
  assert.equal(parsed[0].kind, 'entry_market')
  assert.equal(parsed[0].side, 'short')
  assert.equal(parsed[0].tradeOrdinal, 4)
  const events = result.parseEventsPage({
    items: [
      {
        ordinal: 7,
        time: '2026-01-02T00:00:00Z',
        kind: 'entry_market',
        is_marker: true,
        side: 'long',
        message: 'market',
      },
    ],
  })
  assert.equal(events.items[0].kind, 'entry_market')
  assert.equal(result.eventGroup(events.items[0].kind), 'entry')
  const counts = result.eventKindCounts(events.items)
  assert.equal(counts.entry, 1)
})

test('signalsToCsv neutralizes formula-leading strings while leaving negative numbers untouched', () => {
  const signals = result.parseSignals([
    {
      id: 'a',
      ordinal: 1,
      symbol: '=BTC',
      time: '2026-01-03T00:00:00Z',
      side: 'sell',
      action: 'close',
      qty: 1,
      price: 90,
      position_side: 'flat',
      position_qty: 0,
      avg_price: 0,
      commission: 0.04,
      realized_pnl: -10,
      realized_pnl_pct: -10,
      reason: '+cmd\r\nline2',
    },
  ])
  const csv = result.signalsToCsv(signals)
  assert.ok(csv.includes("'=BTC"))
  assert.ok(csv.includes(`"'+cmd\r\nline2"`))
  assert.ok(csv.includes(',0.04,-10,-10,'))
})

test('periodRange clamps end-of-month dates cleanly', () => {
  assert.deepEqual(result.periodRange('1m', '2026-03-31'), { from: '2026-02-28', to: '2026-03-31' })
  assert.deepEqual(result.periodRange('1m', '2024-03-31'), { from: '2024-02-29', to: '2024-03-31' })
  assert.deepEqual(result.periodRange('1m', '2026-05-31'), { from: '2026-04-30', to: '2026-05-31' })
})

test('segmentCoversTime and sortSignals compare timestamps numerically', () => {
  const seg = result.parseBacktestResult(payload).waveSegments[0]
  assert.equal(result.segmentCoversTime(seg, '2026-01-02T03:00:00+03:00'), true)
  assert.equal(result.segmentCoversTime(seg, '2026-01-02T02:59:59+03:00'), false)
  const signals = result.parseSignals([
    { id: 'a', ordinal: 1, time: '2026-01-02T04:00:00+03:00', side: 'sell', action: 'close', realized_pnl: 10, realized_pnl_pct: 1 },
    { id: 'b', ordinal: 2, time: '2026-01-02T02:00:00Z', side: 'buy', action: 'open', realized_pnl: 0, realized_pnl_pct: 0 },
  ])
  assert.deepEqual(
    result.sortSignals(signals, 'time', 'asc').map((item) => item.id),
    ['a', 'b'],
  )
  assert.deepEqual(
    result.filterSignals(signals, { side: 'all', result: 'win' }).map((item) => item.id),
    ['a'],
  )
  assert.deepEqual(
    result.filterSignals(signals, { side: 'all', result: 'loss' }).map((item) => item.id),
    [],
  )
})

test('parseWaveSegments accepts numeric Unix timestamps as well as ISO strings', () => {
  const segs = result.parseWaveSegments([
    {
      ordinal: 1,
      side: 'short',
      status: 'triggered',
      armed_at: 1700000000,
      ended_at: 1700003600,
      p1: { ts: 1699990000, price: 100 },
      n1: { ts: 1699993600, price: 95 },
      p2: { ts: 1699997200, price: 104 },
      n2: { ts: 1700000000, price: 98 },
      wave_end_price: 107,
      neck_end_price: 99,
    },
  ])
  assert.equal(segs.length, 1)
  assert.ok(segs[0].p1.time.endsWith('Z'))
  assert.ok(segs[0].endedAt.endsWith('Z'))
  assert.equal(segs[0].waveEndPrice, 107)
})

test('selectBacktestStrategyIndicators omits helper primitives when custom segment indicator exists', () => {
  const defs = [
    { code: 'krechetov_waves', kind: 'user', output_type: 'segments' },
    { code: 'swings', kind: 'system', output_type: 'composite' },
    { code: 'donchian', kind: 'system', output_type: 'band' },
    { code: 'sma', kind: 'system', output_type: 'line' },
  ]
  const strategyInds = [
    { alias: 'kw', indicator: 'krechetov_waves', name: 'krechetov_waves', params: { window: 3 } },
    { alias: 'sw', indicator: 'swings', name: 'swings', params: { window: 3 } },
    { alias: 'dc', indicator: 'donchian', name: 'donchian', params: { period: 60 } },
  ]
  const selected = result.selectBacktestStrategyIndicators(strategyInds, {}, defs)
  assert.deepEqual(
    selected.map((item) => item.code),
    ['krechetov_waves'],
  )
  assert.equal(selected[0].timeframe, '1h')
})
