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

const graph = loadTs('../src/modes/day/graphIndicators.ts')

const rsi = {
  code: 'rsi',
  kind: 'system',
  name: 'RSI',
  description: '',
  output_type: 'line',
  scale: 'separate',
  outputs: [{ key: 'value', name: 'RSI' }],
  parameters: [
    { name: 'period', type: 'int', default: 14, min: 1, max: 100 },
    { name: 'source', type: 'source', default: 'close', enum: ['close', 'open'] },
  ],
  min_bars: 15,
  is_published: true,
  version: null,
}

const macd = {
  code: 'macd',
  kind: 'system',
  name: 'MACD',
  description: '',
  output_type: 'histogram',
  scale: 'separate',
  outputs: [
    { key: 'macd', name: 'MACD' },
    { key: 'signal', name: 'Signal' },
    { key: 'histogram', name: 'Histogram' },
  ],
  parameters: [],
  min_bars: 34,
  is_published: true,
  version: null,
}

test('defaultParams copies declared defaults', () => {
  assert.deepEqual(graph.defaultParams(rsi), { period: 14, source: 'close' })
})

test('addIndicator keeps one entry per instance and removeIndicator drops it', () => {
  const first = graph.addIndicator([], rsi)
  assert.equal(first.length, 1)
  assert.equal(first[0].instanceId, 'rsi')
  assert.equal(first[0].visible, true)
  const second = graph.addIndicator(first, rsi)
  assert.equal(second.length, 2)
  assert.equal(second[1].instanceId, 'rsi-2')
  assert.deepEqual(graph.removeIndicator(second, 'rsi'), [second[1]])
})

test('two instances of one code render as separate series', () => {
  const ema = { ...rsi, code: 'ema', name: 'EMA', scale: 'price' }
  let list = graph.addIndicator([], ema)
  list = graph.addIndicator(list, ema)
  assert.deepEqual(list.map((entry) => entry.instanceId), ['ema', 'ema-2'])
  const results = [
    {
      instance_id: 'ema',
      code: 'ema',
      kind: 'system',
      output_type: 'line',
      scale: 'price',
      outputs: ['value'],
      params: {},
      points: [{ datetime: '2026-03-11T00:00:00Z', values: { value: 1 } }],
    },
    {
      instance_id: 'ema-2',
      code: 'ema',
      kind: 'system',
      output_type: 'line',
      scale: 'price',
      outputs: ['value'],
      params: {},
      points: [{ datetime: '2026-03-11T00:00:00Z', values: { value: 2 } }],
    },
  ]
  const renders = graph.mergeSeries(list, [ema], results)
  assert.equal(renders.length, 2)
  assert.equal(renders[0].lines[0].points[0].value, 1)
  assert.equal(renders[1].lines[0].points[0].value, 2)
})

test('setIndicatorParam clamps types and enum', () => {
  const list = graph.addIndicator([], rsi)
  const clamped = graph.setIndicatorParam(list, rsi, 'rsi', 'period', 0)
  assert.equal(clamped[0].params.period, 1)
  const rounded = graph.setIndicatorParam(list, rsi, 'rsi', 'period', '21.6')
  assert.equal(rounded[0].params.period, 22)
  const badSource = graph.setIndicatorParam(list, rsi, 'rsi', 'source', 'median')
  assert.equal(badSource[0].params.source, 'close')
  const goodSource = graph.setIndicatorParam(list, rsi, 'rsi', 'source', 'open')
  assert.equal(goodSource[0].params.source, 'open')
})

test('filter and group definitions', () => {
  const user = { ...rsi, code: 'krechetov', kind: 'user', name: 'Waves' }
  const filtered = graph.filterDefinitions([rsi, user], 'wave')
  assert.deepEqual(filtered.map((item) => item.code), ['krechetov'])
  const groups = graph.groupDefinitions([rsi, user])
  assert.deepEqual(groups.system.map((item) => item.code), ['rsi'])
  assert.deepEqual(groups.user.map((item) => item.code), ['krechetov'])
})

test('mergeSeries maps outputs and skips warmup nulls', () => {
  const selections = [
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true },
    { instanceId: 'macd', code: 'macd', params: {}, visible: true },
  ]
  const results = [
    {
      instance_id: 'rsi',
      code: 'rsi',
      kind: 'system',
      output_type: 'line',
      scale: 'separate',
      outputs: ['value'],
      params: {},
      points: [
        { datetime: '2026-03-11T00:00:00Z', values: { value: null } },
        { datetime: '2026-03-12T00:00:00Z', values: { value: 55.5 } },
      ],
    },
    {
      instance_id: 'macd',
      code: 'macd',
      kind: 'system',
      output_type: 'histogram',
      scale: 'separate',
      outputs: ['macd', 'signal', 'histogram'],
      params: {},
      points: [
        { datetime: '2026-03-12T00:00:00Z', values: { macd: 1, signal: 0.5, histogram: 0.5 } },
      ],
    },
  ]
  const renders = graph.mergeSeries(selections, [rsi, macd], results)
  assert.equal(renders.length, 2)
  assert.equal(renders[0].lines.length, 1)
  assert.deepEqual(renders[0].lines[0].points, [
    { datetime: '2026-03-12T00:00:00Z', value: 55.5 },
  ])
  assert.equal(renders[1].histogram.key, 'histogram')
  assert.deepEqual(renders[1].lines.map((line) => line.key), ['macd', 'signal'])
})

test('mergeSeries drops selections without a result', () => {
  const selections = [{ instanceId: 'rsi', code: 'rsi', params: {}, visible: true }]
  assert.deepEqual(graph.mergeSeries(selections, [rsi], []), [])
})

test('setIndicatorVisible toggles only the matching instance', () => {
  const list = [
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true },
    { instanceId: 'rsi-2', code: 'rsi', params: {}, visible: true },
  ]
  const next = graph.setIndicatorVisible(list, 'rsi-2', false)
  assert.equal(next[0].visible, true)
  assert.equal(next[1].visible, false)
  assert.notEqual(next, list)
})

test('coerceParam falls back to defaults on empty input', () => {
  const period = { name: 'period', type: 'int', default: 14, min: 1, max: 100 }
  assert.equal(graph.coerceParam(period, ''), 14)
  assert.equal(graph.coerceParam(period, null), 14)
  assert.equal(graph.coerceParam(period, undefined), 14)
  assert.equal(graph.coerceParam(period, '7'), 7)
  assert.equal(graph.coerceParam(period, '0'), 1)
})

test('mergeSeries normalizes points: drops non-finite, sorts, dedupes', () => {
  const result = {
    instance_id: 'rsi',
    code: 'rsi',
    status: 'ok',
    points: [
      { datetime: '2026-01-02T00:00:00Z', values: { value: 2 } },
      { datetime: '2026-01-01T00:00:00Z', values: { value: 1 } },
      { datetime: '2026-01-03T00:00:00Z', values: { value: Number.NaN } },
      { datetime: '2026-01-02T00:00:00Z', values: { value: 20 } },
      { datetime: '2026-01-04T00:00:00Z', values: { value: Number.POSITIVE_INFINITY } },
    ],
  }
  const renders = graph.mergeSeries(
    [{ instanceId: 'rsi', code: 'rsi', params: {}, visible: true }],
    [rsi],
    [result],
  )
  assert.equal(renders.length, 1)
  assert.deepEqual(renders[0].lines[0].points, [
    { datetime: '2026-01-01T00:00:00Z', value: 1 },
    { datetime: '2026-01-02T00:00:00Z', value: 20 },
  ])
})

test('paneAssignments maps overlays to 0 and oscillators to their own panes', () => {
  const line = (key) => ({ key, label: key, color: '#fff', points: [] })
  const renders = [
    { instanceId: 'sma', scale: 'price', lines: [line('value')], histogram: null },
    { instanceId: 'rsi', scale: 'separate', lines: [line('value')], histogram: null },
    { instanceId: 'macd', scale: 'separate', lines: [line('macd')], histogram: line('histogram') },
    { instanceId: 'ema', scale: 'price', lines: [line('value')], histogram: null },
    // сегментный индикатор: линий нет, панель не создаётся, волны — на ценовой
    { instanceId: 'waves', scale: 'separate', lines: [], histogram: null },
  ]
  const map = graph.paneAssignments(renders)
  assert.equal(map.get('sma'), 0)
  assert.equal(map.get('ema'), 0)
  assert.equal(map.get('rsi'), 1)
  assert.equal(map.get('macd'), 2)
  assert.equal(map.get('waves'), 0)
  assert.equal(graph.paneAssignments([]).size, 0)
})

test('mergeSeries passes segments through and skips lines for segments output', () => {
  const waves = {
    ...rsi,
    code: 'waves',
    name: 'Waves',
    output_type: 'segments',
    scale: 'separate',
    outputs: [{ key: 'value', name: 'value' }],
  }
  const result = {
    instance_id: 'waves',
    code: 'waves',
    kind: 'user',
    output_type: 'segments',
    scale: 'separate',
    outputs: ['value'],
    params: {},
    points: [],
    segments: [
      {
        ordinal: 0,
        side: 'short',
        status: 'armed',
        armed_at: '2026-01-01T00:00:00Z',
        ended_at: '2026-01-02T00:00:00Z',
        p1: { time: '2026-01-01T00:00:00Z', price: 10 },
        n1: { time: '2026-01-01T01:00:00Z', price: 9 },
        p2: { time: '2026-01-01T02:00:00Z', price: 10.5 },
        n2: { time: '2026-01-01T03:00:00Z', price: 9.5 },
        wave_end_price: 10.2,
        neck_end_price: 9.6,
        trigger_price: null,
        invalidation_reason: null,
      },
    ],
  }
  const renders = graph.mergeSeries(
    [{ instanceId: 'waves', code: 'waves', params: {}, visible: true }],
    [waves],
    [result],
  )
  assert.equal(renders.length, 1)
  assert.equal(renders[0].lines.length, 0)
  assert.equal(renders[0].histogram, null)
  assert.equal(renders[0].segments.length, 1)
  assert.equal(renders[0].segments[0].side, 'short')
})

test('oscillatorPaneHeight stays within a sane band', () => {
  assert.equal(graph.oscillatorPaneHeight(0, 1), 0)
  assert.equal(graph.oscillatorPaneHeight(300, 0), 0)
  assert.equal(graph.oscillatorPaneHeight(260, 1), 57)
  assert.equal(graph.oscillatorPaneHeight(900, 1), 140)
  assert.equal(graph.oscillatorPaneHeight(120, 3), 56)
  assert.equal(graph.oscillatorPaneHeight(400, 6), 56)
})

test('clampSeriesFrom limits the window to 365 days', () => {
  const to = '2026-11-15T00:00:00.000Z'
  const long = '2021-11-15T00:00:00.000Z'
  const clamped = graph.clampSeriesFrom(long, to)
  assert.equal(Date.parse(to) - Date.parse(clamped), 365 * 24 * 60 * 60 * 1000)
  const short = '2026-11-01T00:00:00.000Z'
  assert.equal(graph.clampSeriesFrom(short, to), short)
})

function renderFor(instanceId, code, points, options = {}) {
  const definition = options.definition ?? { ...rsi, code, name: code, scale: 'price' }
  const result = {
    instance_id: instanceId,
    code,
    kind: 'system',
    output_type: 'line',
    scale: 'price',
    outputs: ['value'],
    params: {},
    points: points.map(([datetime, value]) => ({ datetime, values: { value } })),
  }
  return graph.mergeSeries(
    [
      {
        instanceId,
        code,
        params: options.params ?? {},
        visible: true,
        timeframe: options.timeframe ?? 'auto',
      },
    ],
    [definition],
    [result],
  )[0]
}

test('indicator timeframe slots resolve against the third chart interval', () => {
  const auto = { instanceId: 'rsi', code: 'rsi', params: {}, visible: true }
  assert.equal(graph.indicatorTimeframe(auto), 'auto')
  assert.equal(graph.pinnedInterval(auto, '5min'), null)
  assert.equal(graph.pinnedInterval({ ...auto, timeframe: '1D' }, '5min'), '1D')
  assert.equal(graph.pinnedInterval({ ...auto, timeframe: '1h' }, '5min'), '1h')
  assert.equal(graph.pinnedInterval({ ...auto, timeframe: 'third' }, '1min'), '1min')
  assert.equal(graph.pinnedInterval({ ...auto, timeframe: 'third' }, '15min'), '15min')
  assert.deepEqual(
    graph.timeframeOptions('15min').map((option) => [option.slot, option.label]),
    [
      ['auto', ''],
      ['1D', '1D'],
      ['1h', '1H'],
      ['third', '15m'],
    ],
  )
})

test('setIndicatorTimeframe pins a single instance', () => {
  const list = [
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true, timeframe: 'auto' },
    { instanceId: 'ema', code: 'ema', params: {}, visible: true, timeframe: 'auto' },
  ]
  const next = graph.setIndicatorTimeframe(list, 'ema', '1h')
  assert.equal(next[0].timeframe, 'auto')
  assert.equal(next[1].timeframe, '1h')
  assert.notEqual(next, list)
})

test('selectionRequests sends an instance only to its pinned interval', () => {
  const list = [
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true, timeframe: 'auto' },
    { instanceId: 'ema', code: 'ema', params: {}, visible: true, timeframe: '1h' },
    { instanceId: 'macd', code: 'macd', params: {}, visible: true, timeframe: 'third' },
    { instanceId: 'sma', code: 'sma', params: {}, visible: true, timeframe: '1D' },
  ]
  const ids = (interval) =>
    graph.selectionRequests(list, interval, '5min').map((entry) => entry.instance_id)
  assert.deepEqual(ids('1D'), ['rsi', 'sma'])
  assert.deepEqual(ids('1h'), ['rsi', 'ema'])
  assert.deepEqual(ids('5min'), ['rsi', 'macd'])
  assert.deepEqual(
    graph.selectionRequests(list).map((entry) => entry.instance_id),
    ['rsi', 'ema', 'macd', 'sma'],
  )
})

test('stepPoints holds the older timeframe value until its bar closes', () => {
  const points = [
    { datetime: '2026-01-01T00:00:00Z', value: 10 },
    { datetime: '2026-01-02T00:00:00Z', value: 20 },
  ]
  const bars = [
    { datetime: '2026-01-02T00:00:00Z' },
    { datetime: '2026-01-02T01:00:00Z' },
    { datetime: '2026-01-03T00:00:00Z' },
  ]
  assert.deepEqual(graph.stepPoints(points, bars, 86400, 3600), [
    { datetime: '2026-01-02T00:00:00Z', value: 10 },
    { datetime: '2026-01-02T01:00:00Z', value: 10 },
    { datetime: '2026-01-03T00:00:00Z', value: 20 },
  ])
  assert.deepEqual(graph.stepPoints(points, [{ datetime: '2026-01-01T00:30:00Z' }], 86400, 3600), [])
  assert.deepEqual(graph.stepPoints([], bars, 86400, 3600), [])
})

const dailyBars = [{ datetime: '2026-01-01T00:00:00Z' }, { datetime: '2026-01-02T00:00:00Z' }]
const hourlyBars = [{ datetime: '2026-01-02T00:00:00Z' }, { datetime: '2026-01-02T01:00:00Z' }]
const minuteBars = [
  { datetime: '2026-01-02T00:00:00Z' },
  { datetime: '2026-01-02T00:30:00Z' },
  { datetime: '2026-01-02T01:00:00Z' },
]

test('selectChartRenders hides younger timeframes and steps older ones', () => {
  const autoRsi = { instanceId: 'rsi', code: 'rsi', params: {}, visible: true, timeframe: 'auto' }
  const pinnedEma = { instanceId: 'ema', code: 'ema', params: {}, visible: true, timeframe: '1h' }
  const inputs = [
    { interval: '1D', renders: [renderFor('rsi', 'rsi', [['2026-01-02T00:00:00Z', 50]])] },
    {
      interval: '1h',
      renders: [
        renderFor('rsi', 'rsi', [['2026-01-02T00:00:00Z', 55]]),
        renderFor('ema', 'ema', [
          ['2026-01-02T00:00:00Z', 100],
          ['2026-01-02T01:00:00Z', 101],
        ]),
      ],
    },
    { interval: '1min', renders: [renderFor('rsi', 'rsi', [['2026-01-02T01:00:00Z', 60]])] },
  ]
  const daily = graph.selectChartRenders([autoRsi, pinnedEma], inputs, dailyBars, '1D', '1min')
  assert.deepEqual(
    daily.map((render) => [render.instanceId, render.status, render.timeframe]),
    [
      ['rsi', 'ready', 'auto'],
      ['ema', 'hidden', '1h'],
    ],
  )
  const hourly = graph.selectChartRenders([autoRsi, pinnedEma], inputs, hourlyBars, '1h', '1min')
  assert.deepEqual(
    hourly.map((render) => [render.instanceId, render.status, render.step]),
    [
      ['rsi', 'ready', false],
      ['ema', 'ready', false],
    ],
  )
  const minute = graph.selectChartRenders([autoRsi, pinnedEma], inputs, minuteBars, '1min', '1min')
  assert.equal(minute[1].step, true)
  assert.deepEqual(minute[1].lines[0].points, [
    { datetime: '2026-01-02T01:00:00Z', value: 100 },
  ])
  assert.equal(minute[0].step, false)
})

test('selectChartRenders keeps intraday-only indicators off the daily chart', () => {
  const vwap = {
    instanceId: 'session_vwap',
    code: 'session_vwap',
    params: { anchor: 'session' },
    visible: true,
    timeframe: 'auto',
  }
  const definition = { ...rsi, code: 'session_vwap', name: 'VWAP', scale: 'price' }
  const inputs = [
    {
      interval: '1D',
      renders: [renderFor('session_vwap', 'session_vwap', [['2026-01-02T00:00:00Z', 100]], { definition })],
    },
    {
      interval: '1min',
      renders: [renderFor('session_vwap', 'session_vwap', [['2026-01-02T01:00:00Z', 101]], { definition })],
    },
  ]
  const daily = graph.selectChartRenders([vwap], inputs, dailyBars, '1D', '1min')
  assert.equal(daily[0].status, 'hidden')
  assert.equal(daily[0].reason, 'intraday')
  assert.equal(daily[0].lines.length, 0)
  const minute = graph.selectChartRenders([vwap], inputs, minuteBars, '1min', '1min')
  assert.equal(minute[0].status, 'ready')
  const pinned = graph.selectChartRenders(
    [{ ...vwap, timeframe: '1D' }],
    inputs,
    dailyBars,
    '1D',
    '1min',
  )
  assert.equal(pinned[0].status, 'empty')
  assert.equal(pinned[0].reason, 'intraday')
})

test('indicatorStatuses reports warmup, intraday and missing data', () => {
  const definitions = [
    { ...rsi, code: 'rsi', min_bars: 15 },
    { ...rsi, code: 'ema', name: 'EMA', min_bars: 15 },
    { ...rsi, code: 'session_vwap', name: 'VWAP' },
  ]
  const list = [
    { instanceId: 'ema', code: 'ema', params: { period: 400 }, visible: true, timeframe: '1D' },
    {
      instanceId: 'session_vwap',
      code: 'session_vwap',
      params: { anchor: 'session' },
      visible: true,
      timeframe: '1D',
    },
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true, timeframe: 'auto' },
  ]
  const ready = renderFor('rsi', 'rsi', [['2026-01-02T00:00:00Z', 50]])
  const statuses = graph.indicatorStatuses(list, definitions, [ready], 200, '1min')
  assert.deepEqual(statuses.get('ema'), { state: 'empty', reason: 'warmup', period: 400 })
  assert.deepEqual(statuses.get('session_vwap'), { state: 'empty', reason: 'intraday' })
  assert.deepEqual(statuses.get('rsi'), { state: 'ready', reason: null })
  const withoutPoints = graph.indicatorStatuses(
    [list[2]],
    definitions,
    [renderFor('rsi', 'rsi', [])],
    200,
    '1min',
  )
  assert.deepEqual(withoutPoints.get('rsi'), { state: 'empty', reason: 'nodata' })
})

test('warmup window follows definition min_bars and numeric params', () => {
  const definitions = [
    { ...rsi, code: 'rsi', min_bars: 15 },
    { ...rsi, code: 'ema', name: 'EMA', min_bars: 20 },
  ]
  const list = [
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true, timeframe: 'auto' },
    { instanceId: 'ema', code: 'ema', params: { period: 200 }, visible: true, timeframe: 'auto' },
  ]
  assert.equal(graph.warmupBars(list[1], definitions[1]), 200)
  assert.equal(graph.warmupSeconds(list, definitions, '1min', '1min'), 200 * 60)
  assert.equal(graph.warmupFrom('2026-01-02T00:00:00Z', 300 * 60), '2026-01-01T19:00:00.000Z')
  assert.equal(graph.warmupFrom('2026-01-02T00:00:00Z', 0), '2026-01-02T00:00:00Z')
})

test('mergeSeries dedupes by epoch second and keeps colors stable across missing results', () => {
  const ema = { ...rsi, code: 'ema', name: 'EMA', scale: 'price' }
  const selections = [
    { instanceId: 'ema', code: 'ema', params: {}, visible: true },
    { instanceId: 'rsi', code: 'rsi', params: {}, visible: true },
  ]
  const rsiResult = {
    instance_id: 'rsi',
    code: 'rsi',
    kind: 'system',
    output_type: 'line',
    scale: 'separate',
    outputs: ['value'],
    params: {},
    points: [
      { datetime: '2026-01-01T00:00:00Z', values: { value: 40 } },
      { datetime: '2026-01-01T03:00:00+03:00', values: { value: 45 } },
      { datetime: 'invalid', values: { value: 50 } },
    ],
  }
  const full = graph.mergeSeries(
    selections,
    [ema, rsi],
    [
      {
        ...rsiResult,
        instance_id: 'ema',
        code: 'ema',
        scale: 'price',
        points: [{ datetime: '2026-01-01T00:00:00Z', values: { value: 100 } }],
      },
      rsiResult,
    ],
  )
  const partial = graph.mergeSeries(selections, [ema, rsi], [rsiResult])
  assert.equal(partial.length, 1)
  assert.equal(partial[0].lines[0].color, full[1].lines[0].color)
  assert.deepEqual(partial[0].lines[0].points, [
    { datetime: '2026-01-01T03:00:00+03:00', value: 45 },
  ])
})

test('selectChartRenders preserves HTF segments when projecting 1h indicator onto 1min bars', () => {
  const seg = {
    ordinal: 1,
    side: 'short',
    status: 'armed',
    armed_at: '2026-01-01T10:00:00Z',
    ended_at: '2026-01-01T12:00:00Z',
    p1: { time: '2026-01-01T08:00:00Z', price: 100 },
    n1: { time: '2026-01-01T09:00:00Z', price: 95 },
    p2: { time: '2026-01-01T10:00:00Z', price: 105 },
    n2: { time: '2026-01-01T11:00:00Z', price: 98 },
    wave_end_price: 108,
    neck_end_price: 97,
    trigger_price: 108,
    invalidation_reason: null,
  }
  const selections = [
    { instanceId: 'kw', code: 'krechetov_waves', params: {}, visible: true, timeframe: '1h' },
  ]
  const inputs = [
    {
      interval: '1h',
      renders: [
        {
          instanceId: 'kw',
          code: 'krechetov_waves',
          label: 'Krechetov Waves',
          scale: 'price',
          outputType: 'segments',
          lines: [],
          histogram: null,
          segments: [seg],
        },
      ],
    },
  ]
  const minuteBars = [
    { datetime: '2026-01-01T11:00:00Z' },
    { datetime: '2026-01-01T11:01:00Z' },
  ]
  const rendered = graph.selectChartRenders(selections, inputs, minuteBars, '1min', '1min')
  assert.equal(rendered.length, 1)
  assert.equal(rendered[0].status, 'ready')
  assert.equal(rendered[0].segments.length, 1)
  assert.equal(rendered[0].segments[0].ordinal, 1)
})
