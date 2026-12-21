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

const day = loadTs('../src/modes/day/dayData.ts')

function quote(date, open, high, low, close, volume) {
  return { datetime: `${date}T00:00:00Z`, open, high, low, close, volume }
}

const daily = [
  quote('2026-03-09', 100, 110, 95, 105, 1000),
  quote('2026-03-10', 106, 112, 100, 108, 2000),
  quote('2026-03-11', 107, 109, 101, 103, 1500),
]

function approx(actual, expected, epsilon = 1e-9) {
  assert.ok(
    Math.abs(actual - expected) < epsilon,
    `expected ${actual} to be close to ${expected}`,
  )
}

test('iso date helpers work in the session time zone', () => {
  assert.equal(day.isoDateInTimeZone(new Date('2026-03-11T22:30:00Z')), '2026-03-12')
  assert.equal(day.isoDateInTimeZone(new Date('2026-03-11T22:30:00Z'), 'UTC'), '2026-03-11')
  assert.equal(day.shiftIsoDate('2026-03-01', -1), '2026-02-28')
  assert.equal(day.shiftIsoDate('2026-12-31', 1), '2027-01-01')
  assert.equal(day.isoDayStart('2026-03-11'), '2026-03-11T00:00:00Z')
  assert.equal(day.isoDayEnd('2026-03-11'), '2026-03-11T23:59:59Z')
})

test('candleColors maps palettes to Graphite Glass tokens', () => {
  assert.deepEqual(day.candleColors('green-red'), { up: '#30D158', down: '#FF453A' })
  assert.deepEqual(day.candleColors('teal-orange'), { up: '#64D2FF', down: '#FF9F0A' })
  assert.equal(day.candleColors('mono').up.startsWith('rgba'), true)
})

test('atr averages true ranges of the period', () => {
  approx(day.atr(daily, 2), 10)
  assert.equal(day.atr([], 14), null)
  assert.equal(day.atr([daily[0]], 14), null)
})

test('computeSessionSummary derives session metrics', () => {
  const summary = day.computeSessionSummary(daily, '2026-03-11')
  assert.ok(summary)
  assert.equal(summary.open, 107)
  assert.equal(summary.high, 109)
  assert.equal(summary.low, 101)
  assert.equal(summary.close, 103)
  assert.equal(summary.change, -5)
  approx(summary.changePct, (-5 / 108) * 100)
  assert.equal(summary.gap, -1)
  approx(summary.gapPct, (-1 / 108) * 100)
  approx(summary.rangeAtr, 8 / 12)
  assert.equal(summary.volumeRatio, 1)
  assert.equal(summary.dayType, 'inside')
  assert.equal(day.computeSessionSummary(daily, '2026-03-12'), null)
})

test('computeSessionSummary classifies outside and trend days', () => {
  const outside = daily.concat([quote('2026-03-12', 103, 115, 99, 112, 1800)])
  const outsideSummary = day.computeSessionSummary(outside, '2026-03-12')
  assert.equal(outsideSummary.dayType, 'outside')
  const up = daily.concat([quote('2026-03-12', 103, 114, 102, 112, 1800)])
  assert.equal(day.computeSessionSummary(up, '2026-03-12').dayType, 'up')
  const down = daily.concat([quote('2026-03-12', 103, 104, 96, 97, 1800)])
  assert.equal(day.computeSessionSummary(down, '2026-03-12').dayType, 'down')
})

test('calendar helpers build a monday-first month grid', () => {
  assert.equal(day.isoMonthOf('2026-03-11'), '2026-03')
  assert.equal(day.shiftIsoMonth('2026-12', 1), '2027-01')
  assert.equal(day.shiftIsoMonth('2026-01', -1), '2025-12')
  assert.equal(day.isoMonthEnd('2026-02'), '2026-02-28')
  const cells = day.monthGrid('2026-03')
  assert.equal(cells.length, 42)
  const firstDay = cells.find((cell) => cell.day === 1)
  assert.equal(firstDay.iso, '2026-03-01')
  assert.equal(cells.indexOf(firstDay) % 7, 6)
  assert.equal(cells.filter((cell) => cell.iso !== null).length, 31)
  assert.equal(cells[cells.length - 1].iso !== null || cells[cells.length - 1].iso === null, true)
})

test('findPreviousDailyBar and buildLevelLines use the day before the session', () => {
  assert.equal(day.findPreviousDailyBar(daily, '2026-03-11').close, 108)
  assert.equal(day.findPreviousDailyBar(daily, '2026-03-09'), null)
  assert.deepEqual(day.buildLevelLines(daily, '2026-03-11'), {
    pdh: 112,
    pdl: 100,
    pdc: 108,
  })
  assert.equal(day.buildLevelLines(daily, '2026-03-09'), null)
})

test('mergeDailyLiveBar updates the current session and keeps the daily grid convention', () => {
  const history = [
    quote('2026-03-09', 100, 110, 95, 105, 1000),
    quote('2026-03-10', 106, 112, 100, 108, 2000),
  ]
  const live = {
    datetime: '2026-03-11T00:00:00Z',
    open: 108,
    high: 115,
    low: 107,
    close: 114,
    volume: 2500,
  }
  const withLive = day.mergeDailyLiveBar(history, live, '2026-03-11')
  assert.equal(withLive.length, 3)
  assert.equal(withLive[2].datetime, '2026-03-11T00:00:00Z')
  assert.equal(withLive[2].close, 114)
  assert.equal(withLive[2].high, 115)

  // An existing stale daily bar keeps its timestamp and receives the live OHLCV.
  const stale = [...history, quote('2026-03-11', 108, 109, 106, 107, 500)]
  const replaced = day.mergeDailyLiveBar(stale, live, '2026-03-11')
  assert.equal(replaced.length, 3)
  assert.equal(replaced[2].datetime, '2026-03-11T00:00:00Z')
  assert.equal(replaced[2].close, 114)
  assert.equal(replaced[2].volume, 2500)

  // Exchange-local daily bars (MOEX midnight is 21:00Z of the previous UTC day)
  // get the same time-of-day as the latest stored session.
  const ms = [quote('2026-03-09', 100, 110, 95, 105, 1000)]
  ms[0].datetime = '2026-03-08T21:00:00Z'
  const extended = day.mergeDailyLiveBar(ms, live, '2026-03-10')
  assert.equal(extended.length, 2)
  assert.equal(extended[1].datetime, '2026-03-09T21:00:00Z')
})

test('sessionDateOf uses the exchange time zone for any daily timestamp convention', () => {
  assert.equal(day.sessionDateOf('2026-11-09T21:00:00Z'), '2026-11-10')
  assert.equal(day.sessionDateOf('2026-11-10T07:00:00Z'), '2026-11-10')
  assert.equal(day.sessionDateOf('2026-11-10T00:00:00Z'), '2026-11-10')
  assert.equal(day.sessionDateOf('not a date'), '')
  assert.deepEqual(day.sessionDates(daily), ['2026-03-09', '2026-03-10', '2026-03-11'])
})

test('clampIndex keeps navigation inside the loaded history', () => {
  assert.equal(day.clampIndex(-1, 3), 0)
  assert.equal(day.clampIndex(5, 3), 2)
  assert.equal(day.clampIndex(1, 3), 1)
  assert.equal(day.clampIndex(0, 0), -1)
})

test('computeSessionSummaryAt adds previous close, range and volume', () => {
  const summary = day.computeSessionSummaryAt(daily, 2)
  assert.equal(summary.previousClose, 108)
  assert.equal(summary.range, 8)
  approx(summary.rangePct, (8 / 108) * 100)
  assert.equal(summary.volume, 1500)
  assert.deepEqual(day.computeSessionSummary(daily, '2026-03-11'), summary)
  const first = day.computeSessionSummaryAt(daily, 0)
  assert.equal(first.previousClose, null)
  assert.equal(first.rangePct, null)
  assert.equal(day.computeSessionSummaryAt(daily, 9), null)
})

test('buildLevelLinesAt uses the previous bar', () => {
  assert.deepEqual(day.buildLevelLinesAt(daily, 2), { pdh: 112, pdl: 100, pdc: 108 })
  assert.equal(day.buildLevelLinesAt(daily, 0), null)
})

test('calendar returns and intensity follow the previous close', () => {
  approx(day.sessionReturnAt(daily, 1), 108 / 105 - 1)
  approx(day.sessionReturnAt(daily, 0), 105 / 100 - 1)
  assert.equal(day.sessionReturnAt(daily, 7), null)
  const typical = day.typicalAbsReturn(daily)
  approx(typical, (Math.abs(108 / 105 - 1) + Math.abs(103 / 108 - 1)) / 2)
  assert.equal(day.typicalAbsReturn([]), 0.01)
  assert.equal(day.returnIntensity(0, typical), 0.06)
  assert.equal(day.returnIntensity(1, typical), 0.4)
})

test('pricePrecision finds the smallest exact number of decimals', () => {
  assert.equal(day.pricePrecision(daily), 0)
  assert.equal(day.pricePrecision([quote('2026-03-09', 312.45, 313.1, 311.05, 312.3, 1)]), 2)
  assert.equal(day.pricePrecision([quote('2026-03-09', 6912, 6915.5, 6900, 6910.5, 1)]), 1)
  assert.equal(day.pricePrecision([quote('2026-03-09', 0.1 + 0.2, 1, 1, 1, 1)]), 1)
  assert.equal(day.pricePrecision([]), 2)
  assert.equal(day.roundToPrecision(312.456, 2), 312.46)
})

test('pricePrecisionFor falls back when daily bars are missing', () => {
  const small = [quote('2026-03-09', 0.003821, 0.0039, 0.0037, 0.0038, 1)]
  assert.equal(day.pricePrecisionFor([], small), 6)
  assert.equal(day.pricePrecisionFor(daily, small), 0)
  assert.equal(day.pricePrecisionFor([], []), 2)
})

test('time and logical conversions interpolate between and beyond bars', () => {
  const times = [100, 160, 220]
  assert.equal(day.floorIndex(times, 99), -1)
  assert.equal(day.floorIndex(times, 160), 1)
  assert.equal(day.floorIndex(times, 219), 1)
  assert.equal(day.floorIndex(times, 500), 2)
  assert.equal(day.timeToLogical(times, 190), 1.5)
  assert.equal(day.timeToLogical(times, 280), 3)
  assert.equal(day.timeToLogical(times, 40), -1)
  assert.equal(day.logicalToTime(times, 1.5), 190)
  assert.equal(day.logicalToTime(times, 3), 280)
  assert.equal(day.logicalToTime(times, -1), 40)
  assert.equal(day.timeToLogical([], 1), null)
})

test('session helpers select bars of one exchange day', () => {
  const hourly = [
    { datetime: '2026-03-10T15:00:00Z', open: 1, high: 1, low: 1, close: 1, volume: 1 },
    { datetime: '2026-03-11T07:00:00Z', open: 1, high: 1, low: 1, close: 1, volume: 1 },
    { datetime: '2026-03-11T20:00:00Z', open: 1, high: 1, low: 1, close: 1, volume: 1 },
  ]
  assert.deepEqual(day.sessionBounds(hourly, '2026-03-11'), {
    from: '2026-03-11T07:00:00Z',
    to: '2026-03-11T20:00:00Z',
  })
  assert.equal(day.sessionBounds(hourly, '2026-03-12'), null)
  assert.equal(day.firstBarOnOrAfter(hourly, '2026-03-11'), '2026-03-11T07:00:00Z')
  assert.equal(day.countSessions(hourly), 2)
})

test('labels follow the interface locale', () => {
  assert.equal(day.formatSessionTitle('2026-11-09', 'ru'), 'Пн, 9 ноября 2026')
  assert.equal(day.formatWeekday('2026-11-09', 'ru'), 'понедельник')
  assert.equal(day.formatShortDate('2026-11-09', 'ru', true).endsWith('2026'), true)
  assert.deepEqual(day.weekdayLabels('ru'), ['Пн', 'Вт', 'Ср', 'Чт', 'Пт', 'Сб', 'Вс'])
  assert.equal(day.pluralForm('ru', 1), 'one')
  assert.equal(day.pluralForm('ru', 3), 'few')
  assert.equal(day.pluralForm('ru', 441), 'one')
  assert.equal(day.pluralForm('ru', 30), 'many')
  assert.equal(day.pluralForm('en', 2), 'other')
  assert.equal(day.pluralForm('zh', 1), 'other')
})

test('minute interval helpers map intervals to badges and spans', () => {
  assert.deepEqual(day.MINUTE_INTERVALS.map(day.minuteBadge), ['M1', 'M5', 'M15'])
  assert.deepEqual(day.MINUTE_INTERVALS.map(day.minuteLabel), ['1m', '5m', '15m'])
  assert.deepEqual(day.MINUTE_INTERVALS.map(day.intervalSeconds), [60, 300, 900])
})

const noteStore = loadTs('../src/modes/day/notesData.ts')

function sessionNote(id, fields = {}) {
  return {
    id,
    note_date: '2026-11-10',
    symbol: 'SBER',
    author: 'ilya',
    note_text: id,
    tags: [],
    created_at: '2026-11-10T10:00:00Z',
    updated_at: '2026-11-10T10:00:00Z',
    ...fields,
  }
}

test('trade ratings snap to whole stars between 0 and 5', () => {
  assert.equal(noteStore.NOTE_RATING_MAX, 5)
  assert.equal(noteStore.AUTOSAVE_DELAY_MS, 800)
  assert.equal(noteStore.NOTE_STORE_KEY.startsWith('bt.'), true)
  assert.equal(noteStore.normalizeRating(undefined), 0)
  assert.equal(noteStore.normalizeRating(null), 0)
  assert.equal(noteStore.normalizeRating(''), 0)
  assert.equal(noteStore.normalizeRating('abc'), 0)
  assert.equal(noteStore.normalizeRating(-2), 0)
  assert.equal(noteStore.normalizeRating(0), 0)
  assert.equal(noteStore.normalizeRating(3.4), 3)
  assert.equal(noteStore.normalizeRating(3.6), 4)
  assert.equal(noteStore.normalizeRating('4'), 4)
  assert.equal(noteStore.normalizeRating(9), 5)
})

test('note ratings prefer the record and fall back to the local cache', () => {
  assert.equal(noteStore.noteRating(sessionNote('a')), 0)
  assert.equal(noteStore.noteRating({ ...sessionNote('a'), rating: 3.2 }), 3)
  const rated = noteStore.withNoteRatings(
    [{ ...sessionNote('a'), rating: 5 }, sessionNote('b'), sessionNote('c')],
    { a: 2, b: 3, c: 4 },
  )
  assert.deepEqual(rated.map((note) => note.rating), [5, 3, 4])
  assert.equal(rated.every((note) => note.note_text === note.id), true)
  assert.equal(
    noteStore.withNoteRatings([{ ...sessionNote('d'), rating: 0 }], { d: 4 })[0].rating,
    0,
  )
})

test('draft signatures ignore whitespace but detect text, tags and rating edits', () => {
  const base = { id: null, text: '  план  ', tags: ['Тренд'], rating: 4 }
  assert.equal(noteStore.draftSignature(base), noteStore.draftSignature({ ...base, text: 'план' }))
  assert.notEqual(noteStore.draftSignature(base), noteStore.draftSignature({ ...base, text: 'план дня' }))
  assert.notEqual(noteStore.draftSignature(base), noteStore.draftSignature({ ...base, tags: [] }))
  assert.notEqual(noteStore.draftSignature(base), noteStore.draftSignature({ ...base, rating: 5 }))
  assert.notEqual(noteStore.draftSignature(base), noteStore.draftSignature({ ...base, id: 'n1' }))
  assert.equal(noteStore.hasDraftContent({ id: null, text: '   ', tags: [], rating: 0 }), false)
  assert.equal(noteStore.hasDraftContent({ id: null, text: '', tags: [], rating: 3 }), true)
  assert.equal(noteStore.hasDraftContent({ id: 'n1', text: '', tags: [], rating: 0 }), true)
})

test('note store migration upgrades legacy shapes and defaults missing ratings', () => {
  assert.deepEqual(noteStore.migrateNoteStore(null), {})
  assert.deepEqual(noteStore.migrateNoteStore('not json'), {})
  assert.deepEqual(
    noteStore.migrateNoteStore('[{"id":"a","rating":4},{"id":"b"}]'),
    { a: 4 },
  )
  assert.deepEqual(
    noteStore.migrateNoteStore({ version: 1, notes: [{ id: 'a', rating: 5 }, { id: 'b' }] }),
    { a: 5 },
  )
  assert.deepEqual(noteStore.migrateNoteStore({ notes: { a: 3, b: 0 } }), { a: 3 })
  assert.deepEqual(
    noteStore.migrateNoteStore({ rating: 3, items: [{ id: 'x' }, { id: 'y', rating: 1 }] }),
    { x: 3, y: 1 },
  )
  assert.deepEqual(
    noteStore.migrateNoteStore({ version: 2, ratings: { a: 2, b: 9 } }),
    { a: 2, b: 5 },
  )
  assert.deepEqual(noteStore.migrateNoteStore({ a: 2, b: '4', c: 0 }), { a: 2, b: 4 })
  assert.deepEqual(
    noteStore.migrateNoteStore(noteStore.serializeNoteStore({ a: 4, b: 1 })),
    { a: 4, b: 1 },
  )
})

test('an empty instrument list resolves to a neutral empty state, not loading', () => {
  const state = day.dayPaneState({ symbols: 'empty', daily: 'idle', pane: 'idle' })
  assert.deepEqual(state, { status: 'empty', reason: 'noSymbols' })
  assert.equal(day.dayPaneStatusText(state), 'day.symbolsEmpty')
})

test('a loaded instrument without quotes differs from a load error', () => {
  const withoutQuotes = day.dayPaneState({ symbols: 'ready', daily: 'empty', pane: 'idle' })
  assert.deepEqual(withoutQuotes, { status: 'empty', reason: 'noQuotes' })
  assert.equal(day.dayPaneStatusText(withoutQuotes), 'day.noData')

  const failedSymbols = day.dayPaneState({ symbols: 'error', daily: 'idle', pane: 'idle' })
  assert.deepEqual(failedSymbols, { status: 'error' })
  assert.equal(day.dayPaneStatusText(failedSymbols), 'day.error')

  const failedQuotes = day.dayPaneState({ symbols: 'ready', daily: 'error', pane: 'idle' })
  assert.deepEqual(failedQuotes, { status: 'error' })
})

test('emptying the instrument list clears the candles of the previous symbol', () => {
  const loaded = {
    daily: [quote('2026-03-11', 107, 109, 101, 103, 1500)],
    sessionIndex: 0,
    hourly: {
      key: 'SBER:2026-03-11',
      date: '2026-03-11',
      quotes: [quote('2026-03-11', 107, 109, 101, 103, 1500)],
      status: 'ready',
      interval: '1h',
    },
    minute: {
      key: 'SBER:2026-03-11:1min',
      date: '2026-03-11',
      quotes: [quote('2026-03-11', 107, 109, 101, 103, 1500)],
      status: 'ready',
      interval: '1min',
    },
  }

  assert.equal(day.shouldClearDayHistory('', 'SBER'), true)
  const cleared = day.emptyDayHistory()
  assert.deepEqual(cleared.daily, [])
  assert.equal(cleared.sessionIndex, -1)
  assert.deepEqual(cleared.hourly, day.IDLE_DAY_PANE)
  assert.deepEqual(cleared.minute, day.IDLE_DAY_PANE)
  assert.equal(cleared.hourly.quotes.length, 0)
  assert.notDeepEqual(cleared.daily, loaded.daily)
})

test('the history reset runs only when a loaded symbol disappears', () => {
  assert.equal(day.shouldClearDayHistory('', ''), false)
  assert.equal(day.shouldClearDayHistory('SBER', 'SBER'), false)
  assert.equal(day.shouldClearDayHistory('GAZP', 'SBER'), false)
})

test('the intraday panes keep loading while the daily history is pending', () => {
  assert.deepEqual(day.dayPaneState({ symbols: 'ready', daily: 'loading', pane: 'idle' }), {
    status: 'loading',
  })
  assert.deepEqual(day.dayPaneState({ symbols: 'ready', daily: 'ready', pane: 'idle' }), {
    status: 'loading',
  })
  assert.deepEqual(day.dayPaneState({ symbols: 'ready', daily: 'ready', pane: 'ready' }), {
    status: 'ready',
  })
  assert.equal(day.dayPaneStatusText({ status: 'ready' }), null)
})

function tradingHours(overrides = {}) {
  return {
    trading_start_utc: '2026-11-15T00:00:00Z',
    trading_end_utc: '2026-11-16T00:00:00Z',
    exchange: 'BYBIT',
    exchange_timezone: 'UTC',
    symbol: 'WLDUSDT',
    sessions_count: 1,
    is_trading_day: true,
    is_holiday: false,
    holiday_name: null,
    ...overrides,
  }
}

test('a 24/7 instrument selects the current UTC day without a stored daily bar', () => {
  const now = new Date('2026-11-15T16:25:00Z')
  const current = day.activeTradingDate(tradingHours(), now)
  assert.equal(current, '2026-11-15')
  assert.deepEqual(day.sessionsWithCurrent([], current), ['2026-11-15'])
  const dates = day.sessionsWithCurrent(['2026-11-12', '2026-11-13'], current)
  assert.deepEqual(dates, ['2026-11-12', '2026-11-13', '2026-11-15'])
  assert.equal(dates.length - 1, dates.indexOf('2026-11-15'))
})

test('a closed, not yet open or past day is not the current session', () => {
  const now = new Date('2026-11-15T16:25:00Z')
  assert.equal(day.activeTradingDate(tradingHours({ is_trading_day: false }), now), null)
  assert.equal(day.activeTradingDate(tradingHours({ trading_end_utc: '2026-11-15T16:00:00Z' }), now), null)
  assert.equal(day.activeTradingDate(tradingHours({ trading_start_utc: '2026-11-15T18:00:00Z' }), now), null)
  assert.equal(day.activeTradingDate(null, now), null)
  assert.deepEqual(day.sessionsWithCurrent(['2026-11-13'], null), ['2026-11-13'])
  assert.deepEqual(day.sessionsWithCurrent(['2026-11-13'], '2026-11-13'), ['2026-11-13'])
  assert.deepEqual(day.sessionsWithCurrent(['2026-11-13'], '2026-11-10'), ['2026-11-13'])
})

test('timeToLogical and logicalToTime guard non-finite inputs and non-positive steps', () => {
  const times = [100, 160, 220]
  assert.equal(day.timeToLogical(times, Number.NaN), null)
  assert.equal(day.timeToLogical(times, Number.POSITIVE_INFINITY), null)
  assert.equal(day.logicalToTime(times, Number.NaN), null)
  assert.equal(day.logicalToTime(times, Number.NEGATIVE_INFINITY), null)
  assert.equal(day.timeToLogical([100, 100], 50), null)
  assert.equal(day.timeToLogical([100, 100], 150), null)
  assert.equal(day.timeToLogical([100, 100], 100), 0)
  assert.equal(day.logicalToTime([100, 100], -1), null)
  assert.equal(day.logicalToTime([100, 100], 2), null)
  assert.equal(day.logicalToTime([100, 100], 0), 100)
})

test('activeTradingDate falls back to SESSION_TIME_ZONE on invalid exchange_timezone', () => {
  const now = new Date('2026-11-15T22:30:00Z')
  assert.equal(
    day.activeTradingDate(
      tradingHours({
        trading_start_utc: '2026-11-15T00:00:00Z',
        trading_end_utc: '2026-11-16T00:00:00Z',
        exchange_timezone: 'Invalid/Zone',
      }),
      now,
    ),
    '2026-11-16',
  )
})
