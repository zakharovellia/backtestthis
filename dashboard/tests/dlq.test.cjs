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

const stubPath = path.resolve(__dirname, 'dlq.client.stub.cjs')
const originalResolve = Module._resolveFilename
Module._resolveFilename = function (request, parent, isMain, options) {
  if (request === './client' && parent && parent.filename.endsWith('src/api/dlq.ts')) {
    return stubPath
  }
  return originalResolve.call(this, request, parent, isMain, options)
}

const dlq = loadTs('../src/api/dlq.ts')

function message(overrides) {
  return {
    id: 1,
    collected_at: '2026-03-11T20:50:00Z',
    dead_at: null,
    dlq: 'alerts_dlq',
    source_queue: 'alerts_queue',
    exchange: 'amq.direct',
    routing_key: 'alerts',
    content_type: 'application/json',
    app_id: 'backend',
    message_id: 'm-1',
    error: 'boom',
    reason: 'rejected',
    deaths: 1,
    payload_bytes: 42,
    payload_preview: '{"kind":"alert"}',
    message_kind: 'alert',
    state: 'new',
    requeued_at: null,
    requeue_error: null,
    archived_at: null,
    ...overrides,
  }
}

function page(messages, overrides = {}) {
  return {
    messages,
    has_more: false,
    counts: { new: messages.length, requeued: 0, archived: 0 },
    routes: [{ dlq: 'alerts_dlq', source_queue: 'alerts_queue', new_count: messages.length }],
    retention_days: 30,
    ...overrides,
  }
}

test('mergeDlqPage starts a fresh list from the first page', () => {
  const merged = dlq.mergeDlqPage(null, page([message({ id: 2 }), message({ id: 1 })]))
  assert.deepEqual(
    merged.messages.map((item) => item.id),
    [2, 1],
  )
  assert.equal(merged.has_more, false)
  assert.equal(merged.retention_days, 30)
  assert.deepEqual(merged.routes, [{ dlq: 'alerts_dlq', source_queue: 'alerts_queue', new_count: 2 }])
})

test('mergeDlqPage appends a page, dedupes by id and takes counts/routes from the page', () => {
  const first = dlq.mergeDlqPage(null, page([message({ id: 5 }), message({ id: 4 })]))
  const merged = dlq.mergeDlqPage(first, page([message({ id: 4 }), message({ id: 3 })], {
    has_more: true,
    counts: { new: 9, requeued: 1, archived: 2 },
    routes: [{ dlq: 'alerts_dlq', source_queue: 'alerts_queue', new_count: 9 }],
    retention_days: 7,
  }))
  assert.deepEqual(
    merged.messages.map((item) => item.id),
    [5, 4, 3],
  )
  assert.equal(merged.has_more, true)
  assert.deepEqual(merged.counts, { new: 9, requeued: 1, archived: 2 })
  assert.deepEqual(merged.routes, [{ dlq: 'alerts_dlq', source_queue: 'alerts_queue', new_count: 9 }])
  assert.equal(merged.retention_days, 7)
})

test('mergeDlqPage keeps the current list when the page is empty', () => {
  const first = dlq.mergeDlqPage(null, page([message({ id: 1 })]))
  const merged = dlq.mergeDlqPage(first, page([], { has_more: false }))
  assert.deepEqual(
    merged.messages.map((item) => item.id),
    [1],
  )
})

test('formatDlqBytes reports human-readable sizes', () => {
  assert.equal(dlq.formatDlqBytes(0), '0 B')
  assert.equal(dlq.formatDlqBytes(512), '512 B')
  assert.equal(dlq.formatDlqBytes(2048), '2.0 KB')
  assert.equal(dlq.formatDlqBytes(1536 * 1024), '1.5 MB')
  assert.equal(dlq.formatDlqBytes(-1), '—')
  assert.equal(dlq.formatDlqBytes(Number.NaN), '—')
})

test('dlqReason prefers the error and falls back to the death reason', () => {
  assert.equal(dlq.dlqReason(message({ error: 'delivery failed' })), 'delivery failed')
  assert.equal(dlq.dlqReason(message({ error: null })), 'rejected')
  assert.equal(dlq.dlqReason(message({ error: '  ', reason: 'expired' })), 'expired')
  assert.equal(dlq.dlqReason(message({ error: null, reason: null })), '')
})

test('dlqPayloadExcerpt folds whitespace into a single line', () => {
  assert.equal(
    dlq.dlqPayloadExcerpt(message({ payload_preview: '{\n  "kind": "alert",\n  "id": 1\n}' })),
    '{ "kind": "alert", "id": 1 }',
  )
})

test('prettyDlqPayload formats JSON and keeps non-JSON payloads intact', () => {
  assert.equal(dlq.prettyDlqPayload('{"kind":"alert"}'), '{\n  "kind": "alert"\n}')
  assert.equal(dlq.prettyDlqPayload('not a json'), 'not a json')
})

test('sortDlqMessages orders fresh messages first and falls back to id', () => {
  const sorted = dlq.sortDlqMessages([
    message({ id: 1, collected_at: '2026-03-11T20:50:00Z' }),
    message({ id: 3, collected_at: '2026-03-11T20:52:00Z' }),
    message({ id: 2, collected_at: '2026-03-11T20:50:00Z' }),
    message({ id: 4, collected_at: 'not a date' }),
  ])
  assert.deepEqual(
    sorted.map((item) => item.id),
    [3, 2, 1, 4],
  )
})
