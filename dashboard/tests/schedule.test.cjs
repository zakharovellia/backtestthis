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

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, relativePath), 'utf8')
}

const schedule = loadTs('../src/settings/schedule.ts')

const types = [
  {
    type: 'quotes.daily_load',
    title: 'Ночная загрузка котировок',
    description: 'Загрузка истории.',
    paramsSchemaFields: [
      { key: 'providers', kind: 'string_array', required: false },
      { key: 'symbols', kind: 'string_array', required: false },
    ],
    defaultParams: {},
    minIntervalSeconds: 3600,
    timeoutSeconds: 1800,
    maxAttempts: 3,
  },
  {
    type: 'quotes.reconcile',
    title: 'Сверка и догрузка котировок',
    description: 'Сверка котировок.',
    paramsSchemaFields: [],
    defaultParams: {},
    minIntervalSeconds: 3600,
    timeoutSeconds: 300,
    maxAttempts: 1,
  },
]

const job = {
  id: 'job-1',
  systemKey: 'quotes.daily_load',
  isSystem: true,
  owner: null,
  name: 'Ночная загрузка',
  description: '',
  jobType: 'quotes.daily_load',
  params: { providers: ['finam'], symbols: ['SBER'] },
  scheduleKind: 'cron',
  cronExpr: '0 30 5 * * 1-5',
  timezone: 'Europe/Moscow',
  intervalSeconds: null,
  runAt: null,
  enabled: true,
  overlapPolicy: 'forbid',
  misfirePolicy: 'skip',
  timeoutSeconds: 1800,
  maxAttempts: 3,
  nextRunAt: '2026-11-18T02:30:00Z',
  lastRunAt: null,
  lastRun: null,
  createdAt: null,
  updatedAt: '2026-11-17T10:00:00Z',
}

const t = (key, vars) => {
  const values = { ...vars }
  return String(key).replace(/\{(\w+)\}/g, (_, name) => String(values[name] ?? `{${name}}`))
}

test('zonedLocalToIso and isoToZonedLocal round-trip Moscow time', () => {
  assert.equal(
    schedule.zonedLocalToIso('2026-11-18T03:00', 'Europe/Moscow'),
    '2026-11-18T00:00:00.000Z',
  )
  assert.equal(
    schedule.isoToZonedLocal('2026-11-18T00:00:00Z', 'Europe/Moscow'),
    '2026-11-18T03:00',
  )
  assert.equal(schedule.zonedLocalToIso('2026-07-01T03:00', 'UTC'), '2026-07-01T03:00:00.000Z')
  assert.equal(schedule.zonedLocalToIso('not a date', 'UTC'), null)
  assert.equal(schedule.isoToZonedLocal(null, 'UTC'), '')
})

test('instantInZone renders the instant in the job timezone', () => {
  assert.ok(
    schedule
      .instantInZone('2026-11-18T00:00:00Z', 'ru', 'Europe/Moscow')
      .includes('03:00'),
  )
  assert.equal(schedule.instantInZone(null, 'ru', 'Europe/Moscow'), '—')
})

test('buildCronExpr covers daily, weekdays and selected days', () => {
  assert.equal(
    schedule.buildCronExpr({ time: '05:30', dayMode: 'daily', customDays: [] }),
    '0 30 5 * * *',
  )
  assert.equal(
    schedule.buildCronExpr({ time: '05:30', dayMode: 'weekdays', customDays: [] }),
    '0 30 5 * * 1-5',
  )
  assert.equal(
    schedule.buildCronExpr({ time: '23:05', dayMode: 'custom', customDays: [5, 1] }),
    '0 5 23 * * 1,5',
  )
  assert.equal(
    schedule.buildCronExpr({ time: '23:05', dayMode: 'custom', customDays: [] }),
    '0 5 23 * * 1-5',
  )
})

test('cronFields and cronDayMode parse back what buildCronExpr wrote', () => {
  assert.deepEqual(schedule.cronFields('0 30 5 * * 1-5'), { minute: 30, hour: 5, dow: '1-5' })
  assert.equal(schedule.cronFields('garbage'), null)
  assert.deepEqual(schedule.cronDayMode('1-5'), { mode: 'weekdays', customDays: [] })
  assert.deepEqual(schedule.cronDayMode('*'), { mode: 'daily', customDays: [] })
  assert.deepEqual(schedule.cronDayMode('6,0'), { mode: 'custom', customDays: [6, 0] })
})

test('draftFromJob restores time, weekday mode and params', () => {
  const draft = schedule.draftFromJob(job, types)
  assert.equal(draft.kind, 'cron')
  assert.equal(draft.time, '05:30')
  assert.equal(draft.dayMode, 'weekdays')
  assert.equal(draft.timezone, 'Europe/Moscow')
  assert.deepEqual(draft.params, { providers: ['finam'], symbols: ['SBER'] })
  assert.equal(draft.overlap, 'forbid')
  assert.equal(draft.misfire, 'skip')

  const onceJob = { ...job, scheduleKind: 'once', cronExpr: null, runAt: '2026-12-01T09:00:00Z' }
  const onceDraft = schedule.draftFromJob(onceJob, types)
  assert.equal(onceDraft.kind, 'once')
  assert.equal(onceDraft.runAtLocal, '2026-12-01T12:00')
})

test('draftFromJob falls back to the known timezone for legacy rows', () => {
  const draft = schedule.draftFromJob({ ...job, timezone: 'Asia/Tokyo' }, types)
  assert.equal(draft.timezone, 'Europe/Moscow')
})

// Живые выражения системных заданий (t_d309986e): `*/30 7-23` и диапазон дней
// `TUE-SAT` упрощённая модель формы не выражает, поэтому системные задания в UI
// редактировать нельзя — форма не должна открываться на правку.
const LIVE_SYSTEM_CRONS = [
  '0 */30 7-23 * * MON-FRI',
  '0 30 0 * * TUE-SAT',
  '0 0 3 * * *',
  '0 30 4 * * *',
]

test('canManageJob keeps system jobs read-only for the editor', () => {
  assert.equal(schedule.canManageJob({ isSystem: true }), false)
  assert.equal(schedule.canManageJob({ isSystem: false }), true)
})

test('live system cron expressions never round-trip through the editor form', () => {
  for (const cronExpr of LIVE_SYSTEM_CRONS) {
    const live = { ...job, cronExpr }
    const rebuilt = schedule.schedulePayload(schedule.draftFromJob(live, types)).cron_expr
    // Инвариант: либо редактор закрыт для задания, либо форма собирает ровно то же выражение.
    assert.ok(
      !schedule.canManageJob(live) || rebuilt === cronExpr,
      `editor rebuilds ${cronExpr} as ${rebuilt}`,
    )
  }
})

test('the form model cannot express the live MOEX freshness schedules', () => {
  const session = { ...job, cronExpr: '0 */30 7-23 * * MON-FRI' }
  assert.equal(
    schedule.schedulePayload(schedule.draftFromJob(session, types)).cron_expr,
    '0 0 3 * * *',
  )
  const afterClose = { ...job, cronExpr: '0 30 0 * * TUE-SAT' }
  assert.equal(
    schedule.schedulePayload(schedule.draftFromJob(afterClose, types)).cron_expr,
    '0 30 0 * * *',
  )
  // Простые ежедневные выражения модель выражает точно — у пользовательских заданий round-trip цел.
  for (const cronExpr of ['0 0 3 * * *', '0 30 4 * * *']) {
    const live = { ...job, cronExpr }
    assert.equal(
      schedule.schedulePayload(schedule.draftFromJob(live, types)).cron_expr,
      cronExpr,
    )
  }
})

test('the schedule section gates edit, delete and the form opener behind canManageJob', () => {
  const source = readSource('../src/components/settings/ScheduleSection.tsx')
  const gates = source.match(/canManageJob\(job\)/g) ?? []
  assert.equal(gates.length, 3, `expected 3 canManageJob(job) checks, got ${gates.length}`)
  // Форму правки открывает только startEdit — прямого setForm(draftFromJob(...)) в onClick нет.
  assert.doesNotMatch(source, /onClick=\{\(\) => setForm\(draftFromJob\(job, types\)\)\}/)
  assert.match(source, /onClick=\{\(\) => startEdit\(job\)\}/)
})

test('schedulePayload converts every kind to the API shape', () => {
  const base = schedule.draftFromJob(job, types)
  assert.deepEqual(schedule.schedulePayload(base), {
    schedule_kind: 'cron',
    cron_expr: '0 30 5 * * 1-5',
    timezone: 'Europe/Moscow',
  })
  assert.deepEqual(
    schedule.schedulePayload({ ...base, kind: 'interval', intervalSeconds: 7200 }),
    { schedule_kind: 'interval', interval_seconds: 7200 },
  )
  assert.deepEqual(
    schedule.schedulePayload({
      ...base,
      kind: 'once',
      timezone: 'Europe/Moscow',
      runAtLocal: '2026-12-01T12:00',
    }),
    { schedule_kind: 'once', run_at: '2026-12-01T09:00:00.000Z', timezone: 'Europe/Moscow' },
  )
})

test('buildParams drops empty lists and keeps typed values', () => {
  const daily = types[0]
  const params = schedule.buildParams(daily, {
    providers: ['finam', 'bybit'],
    symbols: [],
  })
  assert.deepEqual(params, { providers: ['finam', 'bybit'] })

  const generic = {
    type: 'generic',
    title: 'g',
    description: 'g',
    paramsSchemaFields: [
      { key: 'retries', kind: 'int', required: false },
      { key: 'note', kind: 'string', required: false },
      { key: 'dry', kind: 'bool', required: false },
    ],
    defaultParams: {},
    minIntervalSeconds: 60,
    timeoutSeconds: 60,
    maxAttempts: 1,
  }
  assert.deepEqual(
    schedule.buildParams(generic, { retries: '3', note: ' test ', dry: 'true' }),
    { retries: 3, note: 'test', dry: true },
  )
})

test('draftParams seeds defaults for every schema field', () => {
  assert.deepEqual(schedule.draftParams(types[0], { providers: ['finam'] }), {
    providers: ['finam'],
    symbols: [],
  })
  assert.deepEqual(schedule.draftParams(types[1], {}), {})
  assert.deepEqual(schedule.draftParams(undefined, { providers: ['finam'] }), {})
})

test('paramsSummary names providers and falls back to "all"', () => {
  const names = (code) => ({ finam: 'Finam', bybit: 'Bybit' })[code] ?? code
  assert.equal(
    schedule.paramsSummary(job, types[0], names, t),
    'Finam · SBER',
  )
  assert.equal(
    schedule.paramsSummary({ params: {} }, types[0], names, t),
    'set.sch.providersAll · set.sch.symbolsAll',
  )
  assert.equal(schedule.paramsSummary({ params: {} }, types[1], names, t), 'set.sch.paramsAll')
})

test('scheduleText and nextRunText describe the configured plan', () => {
  assert.equal(schedule.scheduleText(job, t, 'ru'), 'set.sch.mode.weekdays')
  const once = {
    ...job,
    scheduleKind: 'once',
    cronExpr: null,
    runAt: '2026-12-01T09:00:00Z',
    nextRunAt: null,
  }
  assert.equal(schedule.scheduleText(once, t, 'ru'), 'set.sch.mode.once')
  assert.equal(schedule.nextRunText(once, t, 'ru'), 'set.sch.onceDone')
  assert.equal(schedule.nextRunText({ ...job, enabled: false }, t, 'ru'), 'set.sch.paused')
  assert.equal(schedule.nextRunText({ ...job, nextRunAt: null }, t, 'ru'), 'set.sch.nextNone')
})

test('lastRunText picks the most specific timestamp and status', () => {
  const run = {
    id: 'run-1',
    jobId: 'job-1',
    status: 'error',
    attempt: 1,
    trigger: 'manual',
    scheduledFor: null,
    startedAt: '2026-11-18T00:00:00Z',
    finishedAt: '2026-11-18T00:01:00Z',
    error: 'boom',
    result: {},
    createdAt: '2026-11-18T00:00:00Z',
  }
  assert.match(schedule.lastRunText(run, t, 'ru', 'Europe/Moscow'), /03:01/)
  assert.match(schedule.lastRunText(run, t, 'ru', 'Europe/Moscow'), /set\.sch\.st\.error/)
  assert.equal(schedule.lastRunText(null, t, 'ru', 'Europe/Moscow'), 'set.sch.never')
  assert.equal(schedule.runDetail(run), 'boom')
  assert.equal(schedule.runDetail({ ...run, error: null, result: { summary: 'ok' } }), 'ok')
})

test('splitList trims, drops blanks and dedupes', () => {
  assert.deepEqual(schedule.splitList(' SBER, GAZP\nSBER ,, '), ['SBER', 'GAZP'])
})

test('intervalOptions respects the type minimum and keeps the current value', () => {
  assert.deepEqual(schedule.intervalOptions(3600, 3600), [3600, 7200, 14400, 21600, 43200, 86400])
  assert.deepEqual(schedule.intervalOptions(3600, 5400), [3600, 5400, 7200, 14400, 21600, 43200, 86400])
})

const depthType = {
  type: 'quotes.daily_load',
  title: 'Ночная загрузка котировок',
  description: 'Загрузка истории.',
  paramsSchemaFields: [
    { key: 'providers', kind: 'string_array', required: false },
    { key: 'symbols', kind: 'string_array', required: false },
    { key: 'depth_days', kind: 'int', required: false },
    { key: 'depth_mode', kind: 'string', required: false },
  ],
  defaultParams: { depth_days: 3, depth_mode: 'days' },
  minIntervalSeconds: 3600,
  timeoutSeconds: 1800,
  maxAttempts: 3,
}

const depthT = (key, vars) => {
  const values = { ...vars }
  return String(key).replace(/\{(\w+)\}/g, (_, name) => String(values[name] ?? `{${name}}`))
}

test('draftParams seeds the load depth defaults for a new job and a legacy job', () => {
  assert.deepEqual(schedule.draftParams(depthType, {}), {
    providers: [],
    symbols: [],
    depth_days: '3',
    depth_mode: 'days',
  })
  assert.deepEqual(
    schedule.draftParams(depthType, { depth_days: 7, depth_mode: 'max' }),
    { providers: [], symbols: [], depth_days: '7', depth_mode: 'max' },
  )
})

test('buildParams skips an empty int and keeps the typed depth values', () => {
  assert.deepEqual(
    schedule.buildParams(depthType, { depth_days: '   ', depth_mode: 'days' }),
    { depth_mode: 'days' },
  )
  assert.deepEqual(
    schedule.buildParams(depthType, { depth_days: '30', depth_mode: 'max' }),
    { depth_days: 30, depth_mode: 'max' },
  )
})

test('paramsSummary renders the effective load depth', () => {
  assert.equal(
    schedule.paramsSummary({ params: {} }, depthType, () => '', depthT),
    'set.sch.providersAll · set.sch.symbolsAll · set.sch.depth.summaryDays',
  )
  assert.equal(
    schedule.paramsSummary({ params: { depth_days: 7, depth_mode: 'days' } }, depthType, () => '', depthT),
    'set.sch.providersAll · set.sch.symbolsAll · set.sch.depth.summaryDays',
  )
  assert.equal(
    schedule.paramsSummary({ params: { depth_mode: 'max' } }, depthType, () => '', depthT),
    'set.sch.providersAll · set.sch.symbolsAll · set.sch.depth.summaryMax',
  )
})

test('commitDepthDays clamps, defaults empty input to 3 and skips unchanged values', () => {
  assert.equal(schedule.commitDepthDays('10', 3), 10)
  assert.equal(schedule.commitDepthDays('0', 3), 1)
  assert.equal(schedule.commitDepthDays('-5', 3), 1)
  assert.equal(schedule.commitDepthDays('999999', 3), 36500)
  assert.equal(schedule.commitDepthDays('12.7', 3), 12)
  assert.equal(schedule.commitDepthDays('', 9), 3)
  assert.equal(schedule.commitDepthDays('  ', 9), 3)
  assert.equal(schedule.commitDepthDays('', 3), null)
  assert.equal(schedule.commitDepthDays('3', 3), null)
  assert.equal(schedule.commitDepthDays('nope', 3), null)
})

test('clampDepthDays and buildParams clamp out-of-range depth_days and round interval hours', () => {
  assert.equal(schedule.clampDepthDays('0'), 1)
  assert.equal(schedule.clampDepthDays('-5'), 1)
  assert.equal(schedule.clampDepthDays('999999'), 36500)
  assert.equal(schedule.clampDepthDays('12.7'), 12)
  assert.equal(schedule.clampDepthDays(''), 3)
  assert.equal(schedule.clampDepthDays('nope'), 3)

  assert.deepEqual(
    schedule.buildParams(depthType, { depth_days: '999999', depth_mode: 'days' }),
    { depth_days: 36500, depth_mode: 'days' },
  )
  assert.deepEqual(
    schedule.buildParams(depthType, { depth_days: '0', depth_mode: 'days' }),
    { depth_days: 1, depth_mode: 'days' },
  )

  const captureT = (key, vars) => `${key}:${vars?.n ?? ''}`
  assert.equal(
    schedule.scheduleText({ ...job, scheduleKind: 'interval', intervalSeconds: 5900 }, captureT, 'en'),
    'set.sch.mode.hours:1.6',
  )
  assert.equal(
    schedule.scheduleText({ ...job, scheduleKind: 'interval', intervalSeconds: 5400 }, captureT, 'en'),
    'set.sch.mode.hours:1.5',
  )
  assert.equal(
    schedule.scheduleText({ ...job, scheduleKind: 'interval', intervalSeconds: 7200 }, captureT, 'en'),
    'set.sch.mode.hours:2',
  )
})