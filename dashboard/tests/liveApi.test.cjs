const assert = require('node:assert/strict')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')

/**
 * Records every request the live API layer makes. Axios itself is replaced, so
 * these tests pin the URL, the HTTP method and the exact JSON body of the five
 * live-control endpoints of backend/internal/backend/server/server.go.
 */
function recorder() {
  const calls = []
  const replies = new Map()
  const client = {
    async get(url, config) {
      calls.push({ method: 'get', url, config })
      return reply(url)
    },
    async post(url, body, config) {
      calls.push({ method: 'post', url, body, config })
      return reply(url)
    },
  }
  function reply(url) {
    if (!replies.has(url)) throw new Error(`unexpected request to ${url}`)
    const factory = replies.get(url)
    const value = typeof factory === 'function' ? factory() : factory
    if (value instanceof Error) throw value
    return { data: value }
  }
  return {
    client,
    calls,
    on(url, value) {
      replies.set(url, value)
      return this
    },
  }
}

function loadApi() {
  const fake = recorder()
  const { load } = createLoader()
  const api = load('api/live.ts', { './client': { apiClient: fake.client } })
  return { api, fake }
}

function card(overrides = {}) {
  return {
    id: 's1',
    name: 'Waves',
    instruments: [{ symbol: 'BTC', timeframe: '5min' }],
    status: 'running',
    heartbeat_at: null,
    error: null,
    requires_manual: false,
    pnl_history: [],
    execution_mode: 'confirm',
    timeframe: '5min',
    ...overrides,
  }
}

test('StartLiveStrategy posts snake_case fields and omits the optional ones', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/StartLiveStrategy', card({ id: 's-new' }))

  const started = await api.startLiveStrategy({
    versionHash: 'abc123',
    instruments: [{ symbol: 'BTC', exchange: 'CRYPTO' }, { symbol: 'SBER' }],
    executionMode: 'autopilot',
    timeframe: 'M5',
    accountId: 'acc-1',
    name: 'Waves live',
  })

  assert.equal(fake.calls.length, 1)
  const [call] = fake.calls
  assert.equal(call.method, 'post')
  assert.equal(call.url, '/api/StartLiveStrategy')
  assert.deepEqual(call.body, {
    version_hash: 'abc123',
    instruments: [{ symbol: 'BTC', exchange: 'CRYPTO' }, { symbol: 'SBER' }],
    execution_mode: 'autopilot',
    timeframe: 'M5',
    account_id: 'acc-1',
    name: 'Waves live',
  })
  assert.equal(started.id, 's-new')

  // Backend defaults (timeframe 5min, mode confirm, no account) come from the
  // server, so the dashboard sends only what the operator picked.
  await api.startLiveStrategy({ versionHash: 'abc123', instruments: [{ symbol: 'BTC' }] })
  assert.deepEqual(fake.calls[1].body, {
    version_hash: 'abc123',
    instruments: [{ symbol: 'BTC' }],
  })
})

test('StopLiveStrategy and UpdateLiveStrategyMode post to their own routes', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/StopLiveStrategy', card({ status: 'stopped' }))
  fake.on('/api/UpdateLiveStrategyMode', card({ execution_mode: 'notify_only' }))

  const stopped = await api.stopLiveStrategy('s1')
  assert.equal(stopped.status, 'stopped')
  assert.deepEqual(fake.calls[0], {
    method: 'post',
    url: '/api/StopLiveStrategy',
    body: { strategy_id: 's1' },
    config: undefined,
  })

  const updated = await api.updateLiveStrategyMode('s1', 'notify_only')
  assert.equal(updated.execution_mode, 'notify_only')
  assert.deepEqual(fake.calls[1], {
    method: 'post',
    url: '/api/UpdateLiveStrategyMode',
    body: { strategy_id: 's1', execution_mode: 'notify_only' },
    config: undefined,
  })
})

test('TelegramLink posts an empty body and reads code, deep link and TTL', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/TelegramLink', {
    code: 'deadbeef',
    deep_link: 'https://t.me/bt_bot?start=deadbeef',
    expires_in: 600,
  })

  const link = await api.requestTelegramLink()
  assert.deepEqual(link, {
    code: 'deadbeef',
    deep_link: 'https://t.me/bt_bot?start=deadbeef',
    expires_in: 600,
  })
  assert.deepEqual(fake.calls[0], {
    method: 'post',
    url: '/api/TelegramLink',
    body: {},
    config: undefined,
  })

  // A body without a usable link must fail loudly: showing an empty code would
  // tell the operator the bot is configured when it is not.
  fake.on('/api/TelegramLink', { code: '', deep_link: '' })
  await assert.rejects(() => api.requestTelegramLink())
})

test('ConfirmLiveSignal posts the signal id and the action, and reads no body back', async () => {
  const { api, fake } = loadApi()
  fake.on('/api/ConfirmLiveSignal', undefined)

  assert.equal(await api.confirmLiveSignal('sig-1', 'confirm'), undefined)
  assert.deepEqual(fake.calls[0], {
    method: 'post',
    url: '/api/ConfirmLiveSignal',
    body: { signal_id: 'sig-1', action: 'confirm' },
    config: undefined,
  })

  fake.on('/api/ConfirmLiveSignal', undefined)
  await api.confirmLiveSignal('sig-2', 'skip')
  assert.deepEqual(fake.calls[1].body, { signal_id: 'sig-2', action: 'skip' })
})

test('parseExecutionMode accepts only the three modes the backend stores', () => {
  const { load } = createLoader()
  const api = load('api/live.ts', { './client': { apiClient: {} } })
  assert.deepEqual(api.EXECUTION_MODES, ['confirm', 'autopilot', 'notify_only'])
  assert.equal(api.parseExecutionMode('autopilot'), 'autopilot')
  assert.equal(api.parseExecutionMode('notify_only'), 'notify_only')
  assert.equal(api.parseExecutionMode('confirm'), 'confirm')
  assert.equal(api.parseExecutionMode(undefined), 'confirm')
  assert.equal(api.parseExecutionMode('bogus'), 'confirm')
})

test('readExecutionMode answers null for a card that omits the mode', () => {
  // A control card may omit execution_mode. parseExecutionMode would call that
  // "confirm", which is a mode the operator never picked, so the reader keeps
  // the difference and answers null.
  const { load } = createLoader()
  const api = load('api/live.ts', { './client': { apiClient: {} } })
  assert.equal(api.readExecutionMode('confirm'), 'confirm')
  assert.equal(api.readExecutionMode('autopilot'), 'autopilot')
  assert.equal(api.readExecutionMode('notify_only'), 'notify_only')
  for (const missing of [undefined, null, '', 'bogus', 0, {}, []]) {
    assert.equal(api.readExecutionMode(missing), null)
  }
})

test('the five live-control routes match the backend router exactly', () => {
  // Guards the pair of files that have to agree: the client is the only place
  // the dashboard names these routes, and server.go is where they exist.
  const fs = require('node:fs')
  const path = require('node:path')
  const clientSource = fs.readFileSync(
    path.resolve(__dirname, '../src/api/live.ts'),
    'utf8',
  )
  const serverSource = fs.readFileSync(
    path.resolve(__dirname, '../../backend/internal/backend/server/server.go'),
    'utf8',
  )
  for (const route of [
    'StartLiveStrategy',
    'StopLiveStrategy',
    'UpdateLiveStrategyMode',
    'TelegramLink',
    'ConfirmLiveSignal',
  ]) {
    assert.match(
      clientSource,
      new RegExp(`'/api/${route}'`),
      `${route} is missing from the dashboard client`,
    )
    assert.match(
      serverSource,
      new RegExp(`MethodPost, Pattern: "/api/${route}"`),
      `${route} is not a POST route in the backend router`,
    )
  }
})
