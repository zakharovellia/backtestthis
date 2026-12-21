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

const sse = loadTs('../src/api/sse.ts')
const live = loadTs('../src/modes/day/liveData.ts')

function bar(datetime, open, high, low, close, volume) {
  return { datetime, open, high, low, close, volume }
}

function eventPayload(overrides = {}) {
  return JSON.stringify({
    symbol: 'BTC',
    interval: '1min',
    bar: bar('2026-11-15T15:53:00Z', 100, 101, 99, 100.5, 4),
    updated_at: '2026-11-15T15:53:20Z',
    closed: false,
    ...overrides,
  })
}

test('parses sse frames split across chunks', () => {
  const parser = sse.createSseParser()
  assert.deepEqual(parser.push('event: bar\ndata: {"a":1}\n'), [])
  assert.deepEqual(parser.push('\nevent: heartbeat\ndata: {}\n\n'), [
    { event: 'bar', data: '{"a":1}' },
    { event: 'heartbeat', data: '{}' },
  ])
})

test('keeps framing of crlf, comments and multiline data', () => {
  const parser = sse.createSseParser()
  const messages = parser.push(': ping\r\nevent: bar\r\ndata: one\r\ndata: two\r\n\r\n')
  assert.deepEqual(messages, [{ event: 'bar', data: 'one\ntwo' }])
})

test('ignores frames without data', () => {
  const parser = sse.createSseParser()
  assert.deepEqual(parser.push(': keep-alive\n\n'), [])
})

test('reads the bar event of the contract', () => {
  const parsed = sse.parseLiveBar(eventPayload())
  assert.equal(parsed.symbol, 'BTC')
  assert.equal(parsed.interval, '1min')
  assert.equal(parsed.closed, false)
  assert.equal(parsed.updated_at, '2026-11-15T15:53:20Z')
  assert.equal(parsed.bar.datetime, '2026-11-15T15:53:00Z')
  assert.equal(parsed.bar.close, 100.5)
})

test('rejects a bar event with a broken payload', () => {
  assert.equal(sse.parseLiveBar('not json'), null)
  assert.equal(sse.parseLiveBar('[]'), null)
  assert.equal(sse.parseLiveBar(eventPayload({ symbol: 7 })), null)
  assert.equal(sse.parseLiveBar(eventPayload({ closed: 'yes' })), null)
  assert.equal(
    sse.parseLiveBar(eventPayload({ bar: bar('2026-11-15T15:53:00Z', 1, 2, 0.5, null, 4) })),
    null,
  )
})

test('classifies revoked sessions apart from missing streams', () => {
  assert.equal(sse.classifyLiveFailure(new sse.LiveStreamError(401, 'gone')), 'unauthorized')
  assert.equal(sse.classifyLiveFailure(new sse.LiveStreamError(403, 'denied')), 'unauthorized')
  assert.equal(sse.classifyLiveFailure(new sse.LiveStreamError(503, 'redis')), 'unavailable')
  assert.equal(sse.classifyLiveFailure(new TypeError('offline')), 'unavailable')
  assert.equal(sse.classifyLiveFailure(null), 'unavailable')
})

test('merges live bars into the history without duplicates', () => {
  const history = [
    bar('2026-11-15T15:51:00Z', 1, 2, 0.5, 1.5, 10),
    bar('2026-11-15T15:52:00Z', 2, 3, 1.5, 2.5, 20),
  ]
  assert.equal(live.mergeLiveBars(history, []), history)

  const merged = live.mergeLiveBars(history, [
    bar('2026-11-15T15:52:00Z', 2, 3.5, 1.5, 3, 25),
    bar('2026-11-15T15:53:00Z', 3, 4, 2.5, 3.5, 30),
  ])
  assert.equal(merged.length, 3)
  assert.deepEqual(
    merged.map((entry) => entry.datetime),
    ['2026-11-15T15:51:00Z', '2026-11-15T15:52:00Z', '2026-11-15T15:53:00Z'],
  )
  assert.equal(merged[1].close, 3)
  assert.equal(merged[1].volume, 25)
  assert.equal(merged[2].close, 3.5)
})

test('applies an out of order snapshot without moving the series back', () => {
  const merged = live.mergeLiveBars(
    [bar('2026-11-15T15:53:00Z', 1, 2, 0.5, 1.5, 10)],
    [bar('2026-11-15T15:52:00Z', 1, 1.5, 0.5, 1.2, 8)],
  )
  assert.deepEqual(
    merged.map((entry) => entry.datetime),
    ['2026-11-15T15:52:00Z', '2026-11-15T15:53:00Z'],
  )
})

test('aggregates minutes into the utc bucket of the segment', () => {
  const minutes = [
    bar('2026-11-15T15:50:00Z', 10, 11, 9.5, 10.5, 2),
    bar('2026-11-15T15:51:00Z', 10.5, 12, 10, 11.5, 3),
    bar('2026-11-15T15:54:00Z', 11.5, 13, 11, 12.5, 5),
    bar('2026-11-15T16:00:00Z', 12.5, 12.8, 12, 12.6, 7),
  ]
  const five = live.aggregateMinutes(minutes, 300)
  assert.equal(five.length, 2)
  assert.deepEqual(five[0], bar('2026-11-15T15:50:00Z', 10, 13, 9.5, 12.5, 10))
  assert.deepEqual(five[1], bar('2026-11-15T16:00:00Z', 12.5, 12.8, 12, 12.6, 7))

  const fifteen = live.aggregateMinutes(minutes, 900)
  assert.deepEqual(fifteen, [bar('2026-11-15T15:45:00Z', 10, 13, 9.5, 12.5, 10),
    bar('2026-11-15T16:00:00Z', 12.5, 12.8, 12, 12.6, 7)])
})

test('aggregates minutes into hourly and daily buckets for the higher panes', () => {
  const minutes = [
    bar('2026-11-15T15:50:00Z', 10, 11, 9.5, 10.5, 2),
    bar('2026-11-15T15:59:00Z', 10.5, 12, 10, 11.5, 3),
    bar('2026-11-15T16:01:00Z', 11.5, 13, 11, 12.5, 5),
  ]
  const hourly = live.aggregateMinutes(minutes, 3600)
  assert.equal(hourly.length, 2)
  assert.deepEqual(hourly[0], bar('2026-11-15T15:00:00Z', 10, 12, 9.5, 11.5, 5))
  assert.deepEqual(hourly[1], bar('2026-11-15T16:00:00Z', 11.5, 13, 11, 12.5, 5))
  const daily = live.aggregateMinutes(minutes, 86400)
  assert.deepEqual(daily, [bar('2026-11-15T00:00:00Z', 10, 13, 9.5, 12.5, 10)])
})

test('keeps the minute series untouched for the minute segment', () => {
  const minutes = [bar('2026-11-15T15:50:00Z', 10, 11, 9.5, 10.5, 2)]
  assert.equal(live.aggregateMinutes(minutes, 60), minutes)
})

test('detects a gap between the newest bar and the next minute', () => {
  assert.equal(live.isMinuteGap(null, '2026-11-15T15:53:00Z'), false)
  assert.equal(
    live.isMinuteGap('2026-11-15T15:52:00Z', '2026-11-15T15:53:00Z'),
    false,
  )
  assert.equal(live.isMinuteGap('2026-11-15T15:52:00Z', '2026-11-15T15:56:00Z'), true)
  assert.equal(live.isMinuteGap('2026-11-15T15:53:00Z', '2026-11-15T15:53:00Z'), false)
})

test('mergeLiveBars deduplicates by numeric epoch seconds and drops invalid timestamps', () => {
  const history = [
    bar('2026-11-15T15:52:00Z', 2, 3, 1.5, 2.5, 20),
    bar('not-a-timestamp', 1, 1, 1, 1, 1),
  ]
  const merged = live.mergeLiveBars(history, [
    bar('2026-11-15T18:52:00+03:00', 2, 3.5, 1.5, 3, 25),
    bar('2026-11-15T15:51:00.000Z', 1, 2, 0.5, 1.5, 10),
    bar('bad', 9, 9, 9, 9, 9),
  ])
  assert.equal(merged.length, 2)
  assert.equal(merged[0].datetime, '2026-11-15T15:51:00.000Z')
  assert.equal(merged[1].close, 3)
  assert.equal(merged[1].volume, 25)
})