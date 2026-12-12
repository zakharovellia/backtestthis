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

const accounts = loadTs('../src/settings/accounts.ts')

const conn = {
  finam: { ok: true, at: null },
  hyperliquid: { ok: false, at: null },
}

function account(overrides) {
  return {
    id: 'a1',
    provider: 'finam',
    connectionId: 'c1',
    owner: null,
    externalAccountId: '1234567',
    label: 'Основной',
    currency: 'RUB',
    isActive: true,
    ...overrides,
  }
}

test('an empty account list maps to an empty view list', () => {
  assert.deepEqual(accounts.toAccountViews([], conn), [])
})

test('the accounts view separates loading, error and the honest empty state', () => {
  const empty = accounts.accountsView({ accounts: [], loading: false, error: null }, conn)
  assert.deepEqual(empty, { status: 'ready', views: [] })

  const loading = accounts.accountsView({ accounts: [], loading: true, error: null }, conn)
  assert.deepEqual(loading, { status: 'loading' })

  const failed = accounts.accountsView(
    { accounts: [], loading: false, error: 'HTTP 500' },
    conn,
  )
  assert.deepEqual(failed, { status: 'error', message: 'HTTP 500' })

  assert.notDeepEqual(failed, empty)
  assert.notDeepEqual(loading, empty)
  assert.notDeepEqual(failed, loading)
})

test('an error wins over a stale account list', () => {
  const failed = accounts.accountsView(
    { accounts: [account({})], loading: false, error: 'timeout' },
    conn,
  )
  assert.deepEqual(failed, { status: 'error', message: 'timeout' })
})

test('accounts map to provider, label, currency, external id and activity', () => {
  const views = accounts.toAccountViews(
    [
      account({}),
      account({
        id: 'a2',
        provider: 'hyperliquid',
        externalAccountId: '0xabc',
        label: 'Perps',
        currency: 'USDC',
        isActive: false,
      }),
    ],
    conn,
  )

  assert.deepEqual(views, [
    {
      id: 'a1',
      provider: 'finam',
      label: 'Основной',
      currency: 'RUB',
      externalAccountId: '1234567',
      active: true,
      exchange: 'finam',
      connected: true,
    },
    {
      id: 'a2',
      provider: 'hyperliquid',
      label: 'Perps',
      currency: 'USDC',
      externalAccountId: '0xabc',
      active: false,
      exchange: 'hyperliquid',
      connected: false,
    },
  ])
})

test('an unknown provider has no exchange or connection indicator', () => {
  const view = accounts.toAccountView(account({ provider: 'bybit' }), conn)
  assert.equal(view.exchange, null)
  assert.equal(view.connected, null)
  assert.equal(accounts.providerInitial('bybit'), 'B')
})

test('the account view carries no money fields', () => {
  const [view] = accounts.toAccountViews([account({})], conn)
  const keys = Object.keys(view).sort()
  assert.deepEqual(keys, [
    'active',
    'connected',
    'currency',
    'exchange',
    'externalAccountId',
    'id',
    'label',
    'provider',
  ])
  for (const key of keys) {
    assert.doesNotMatch(key, /money|balance|equity|pnl|amount/i)
  }
  for (const value of Object.values(view)) {
    assert.notEqual(typeof value, 'number')
  }
})
