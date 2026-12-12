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

const forms = loadTs('../src/settings/providerForms.ts')

const spec = {
  code: 'finam',
  name: 'Finam',
  quoteProbeSupported: true,
  tradingAuthSupported: true,
  instrumentsCount: 0,
  lastCheck: null,
  fields: [
    {
      key: 'token',
      kind: 'secret',
      required: true,
      labelKey: 'prov.field.token',
      placeholder: null,
    },
    {
      key: 'account',
      kind: 'text',
      required: true,
      labelKey: 'prov.field.account',
      placeholder: '1234567',
    },
    {
      key: 'network',
      kind: 'select',
      required: false,
      labelKey: 'prov.field.network',
      placeholder: null,
      options: [
        { value: 'mainnet', labelKey: null },
        { value: 'testnet', labelKey: null },
      ],
    },
  ],
}

const connection = {
  id: 'c1',
  provider: 'finam',
  owner: null,
  label: 'Platform',
  isActive: true,
  settings: {},
  secrets: [],
  createdAt: null,
  updatedAt: null,
}

function draft(settings, secrets) {
  return { label: 'Finam', settings, secrets }
}

test('normalizeProviderSettings reads the field map and drops unknown kinds', () => {
  const parsed = forms.normalizeProviderSettings({
    providers: [
      {
        code: 'finam',
        name: 'Finam',
        quote_probe_supported: true,
        trading_auth_supported: true,
        instruments_count: 12300,
        last_check: { ok: true, latency_ms: 84, checked_at: '2026-11-17T09:00:00Z' },
        instrument_exchanges: ['MOEX', '', '  ', 42],
        fields: [
          {
            key: 'token',
            kind: 'secret',
            required: true,
            label_key: 'prov.field.token',
            placeholder: 'fnm_…',
          },
          { key: 'account', kind: 'text', required: true, label_key: 'prov.field.account' },
          {
            key: 'network',
            kind: 'select',
            required: false,
            label_key: 'prov.field.network',
            options: ['mainnet', { value: 'testnet', label_key: 'x.testnet' }],
          },
          { key: 'broken', kind: 'date', required: false, label_key: 'x' },
        ],
      },
      { name: 'no code' },
      null,
    ],
    connections: [
      {
        id: 'c1',
        provider: 'finam',
        owner: null,
        label: 'Platform',
        is_active: true,
        settings: { account: '1234567', retries: 3 },
        secrets: [
          { field_key: 'token', has_value: true, updated_at: '2026-03-01T00:00:00Z' },
        ],
        created_at: '2026-03-01T00:00:00Z',
        updated_at: '2026-03-02T00:00:00Z',
      },
    ],
  })

  assert.equal(parsed.providers.length, 1)
  const provider = parsed.providers[0]
  assert.equal(provider.code, 'finam')
  assert.equal(provider.quoteProbeSupported, true)
  assert.equal(provider.tradingAuthSupported, true)
  assert.equal(provider.instrumentsCount, 12300)
  assert.deepEqual(provider.lastCheck, {
    ok: true,
    latencyMs: 84,
    checkedAt: '2026-11-17T09:00:00Z',
    summary: null,
    error: null,
  })
  assert.deepEqual(provider.instrumentExchanges, ['MOEX'])
  assert.deepEqual(
    provider.fields.map((field) => field.kind),
    ['secret', 'text', 'select'],
  )
  assert.equal(provider.fields[0].labelKey, 'prov.field.token')
  assert.equal(provider.fields[0].placeholder, 'fnm_…')
  assert.equal('value' in provider.fields[0], false)
  assert.deepEqual(provider.fields[2].options, [
    { value: 'mainnet', labelKey: null },
    { value: 'testnet', labelKey: 'x.testnet' },
  ])

  assert.equal(parsed.connections.length, 1)
  const saved = parsed.connections[0]
  assert.equal(saved.owner, null)
  assert.equal(saved.isActive, true)
  assert.deepEqual(saved.settings, { account: '1234567', retries: '3' })
  assert.deepEqual(saved.secrets, [
    {
      fieldKey: 'token',
      hasValue: true,
      updatedAt: '2026-03-01T00:00:00Z',
    },
  ])
})

test('normalizers reject bodies without the required identifiers', () => {
  assert.deepEqual(forms.normalizeProviderSettings(null), {
    providers: [],
    connections: [],
  })
  assert.deepEqual(forms.normalizeProviderSettings('nope'), {
    providers: [],
    connections: [],
  })
  assert.equal(forms.normalizeProviderConnection({ provider: 'finam' }), null)
  assert.deepEqual(forms.normalizeProviderAccounts({ accounts: 'nope' }), [])
})

test('normalizeProviderAccounts and normalizeProviderTest read the wire shape', () => {
  const accounts = forms.normalizeProviderAccounts({
    accounts: [
      {
        id: 'a1',
        provider: 'finam',
        connection_id: 'c1',
        owner: 'alice',
        external_account_id: '1234567',
        label: 'Основной',
        currency: 'RUB',
        is_active: false,
        risk_pct: 1.5,
        max_daily_loss_pct: 5,
        max_positions: 3,
      },
      {
        id: 'a2',
        provider: 'hyperliquid',
        external_account_id: '0xabc',
        label: 'Perps',
        currency: 'USDC',
      },
      { external_account_id: 'no-id' },
    ],
  })
  assert.deepEqual(accounts, [
    {
      id: 'a1',
      provider: 'finam',
      connectionId: 'c1',
      owner: 'alice',
      externalAccountId: '1234567',
      label: 'Основной',
      currency: 'RUB',
      isActive: false,
      riskPct: 1.5,
      maxDailyLossPct: 5,
      maxPositions: 3,
    },
    {
      id: 'a2',
      provider: 'hyperliquid',
      connectionId: '',
      owner: null,
      externalAccountId: '0xabc',
      label: 'Perps',
      currency: 'USDC',
      isActive: true,
      riskPct: 1,
      maxDailyLossPct: null,
      maxPositions: null,
    },
  ])

  const result = forms.normalizeProviderTest({
    ok: true,
    latency_ms: 34.6,
    checked_at: '2026-11-17T09:00:00Z',
    summary: 'Ответ /info получен, свеча BTC 1m актуальна',
    accounts: [
      { external_account_id: '1234567', label: 'Основной', currency: 'RUB' },
      { label: 'без идентификатора' },
    ],
  })
  assert.equal(result.ok, true)
  assert.equal(result.latencyMs, 34.6)
  assert.equal(result.checkedAt, '2026-11-17T09:00:00Z')
  assert.equal(result.summary, 'Ответ /info получен, свеча BTC 1m актуальна')
  assert.equal(result.error, null)
  assert.deepEqual(result.accounts, [
    { externalAccountId: '1234567', label: 'Основной', currency: 'RUB' },
  ])

  const failed = forms.normalizeProviderTest({ ok: false, error: 'Провайдер не ответил вовремя' })
  assert.equal(failed.ok, false)
  assert.equal(failed.latencyMs, null)
  assert.equal(failed.checkedAt, null)
  assert.equal(failed.error, 'Провайдер не ответил вовремя')
  assert.deepEqual(failed.accounts, [])
})

test('checkRecordFromTest mirrors the probe result', () => {
  const record = forms.checkRecordFromTest({
    ok: false,
    latencyMs: 5000,
    checkedAt: '2026-11-17T09:00:00Z',
    summary: null,
    error: 'Проверка не завершилась за 5000 мс',
    accounts: [],
  })
  assert.deepEqual(record, {
    ok: false,
    latencyMs: 5000,
    checkedAt: '2026-11-17T09:00:00Z',
    summary: null,
    error: 'Проверка не завершилась за 5000 мс',
  })
})

test('buildQuoteProbePayload sends provider_code and the optional draft token', () => {
  assert.deepEqual(forms.buildQuoteProbePayload('bybit', ''), { provider_code: 'bybit' })
  assert.deepEqual(forms.buildQuoteProbePayload('bybit', '   '), { provider_code: 'bybit' })
  assert.deepEqual(forms.buildQuoteProbePayload('finam', ' tapi_sk_x '), {
    provider_code: 'finam',
    secrets: { token: 'tapi_sk_x' },
  })
})

test('missingRequiredFields honours required fields and saved secrets', () => {
  assert.deepEqual(
    forms
      .missingRequiredFields(spec, draft({}, {}), [])
      .map((field) => field.key),
    ['token', 'account'],
  )
  assert.deepEqual(
    forms
      .missingRequiredFields(spec, draft({ account: '  ' }, { token: '   ' }), [])
      .map((field) => field.key),
    ['token', 'account'],
  )
  assert.deepEqual(
    forms
      .missingRequiredFields(spec, draft({ account: '1234567' }, {}), [
        { fieldKey: 'token', hasValue: true, updatedAt: null },
      ])
      .map((field) => field.key),
    [],
  )
  assert.deepEqual(
    forms
      .missingRequiredFields(spec, draft({ account: '1234567' }, {}), [
        { fieldKey: 'token', hasValue: false, updatedAt: null },
      ])
      .map((field) => field.key),
    ['token'],
  )
})

test('normalizeProviderSettings defaults instrument exchanges to an empty list', () => {
  const parsed = forms.normalizeProviderSettings({
    providers: [
      { code: 'tradingview', name: 'TradingView', quote_probe_supported: true, fields: [] },
    ],
  })
  assert.deepEqual(parsed.providers[0].instrumentExchanges, [])
  assert.equal(parsed.providers[0].tradingAuthSupported, false)
  assert.equal(parsed.providers[0].instrumentsCount, 0)
  assert.equal(parsed.providers[0].lastCheck, null)
})

test('normalizeProviderSettings reads service_connection_required and defaults it to true', () => {
  const parsed = forms.normalizeProviderSettings({
    providers: [
      { code: 'finam', quote_probe_supported: true, service_connection_required: false, fields: [] },
      { code: 'hyperliquid', quote_probe_supported: true, fields: [] },
    ],
  })
  assert.equal(parsed.providers[0].serviceConnectionRequired, false)
  assert.equal(parsed.providers[1].serviceConnectionRequired, true)
})

test('buildSavePayload keeps map fields, trims values and omits empty secrets', () => {
  const payload = forms.buildSavePayload({
    spec,
    connection,
    draft: draft(
      { account: ' 1234567 ', network: 'testnet', unknown: 'drop me' },
      { token: ' fnm_token ' },
    ),
  })
  assert.deepEqual(payload, {
    id: 'c1',
    provider: 'finam',
    label: 'Finam',
    is_service: true,
    settings: { account: '1234567', network: 'testnet' },
    secrets: { token: 'fnm_token' },
  })

  const blank = forms.buildSavePayload({
    spec,
    connection,
    draft: { label: '   ', settings: {}, secrets: { token: '' } },
  })
  assert.equal(blank.label, 'Platform')
  assert.deepEqual(blank.secrets, {})

  const personal = forms.buildSavePayload({
    spec,
    connection: { ...connection, owner: 'alice' },
    draft: draft({}, {}),
  })
  assert.equal(personal.is_service, false)
})

test('buildSavePayload without a connection omits id and follows the isService flag', () => {
  assert.deepEqual(forms.blankDraft(spec), { label: 'Finam', settings: {}, secrets: {} })

  const payload = forms.buildSavePayload({
    spec,
    connection: null,
    draft: draft(
      { account: ' 1234567 ', network: 'testnet' },
      { token: ' fnm_token ' },
    ),
  })
  assert.equal('id' in payload, false)
  assert.deepEqual(payload, {
    provider: 'finam',
    label: 'Finam',
    is_service: false,
    settings: { account: '1234567', network: 'testnet' },
    secrets: { token: 'fnm_token' },
  })

  const service = forms.buildSavePayload({
    spec,
    connection: null,
    draft: draft({}, {}),
    isService: true,
  })
  assert.equal(service.is_service, true)

  const fallback = forms.buildSavePayload({
    spec,
    connection: null,
    draft: { label: '   ', settings: {}, secrets: {} },
  })
  assert.equal(fallback.label, 'Finam')

  assert.deepEqual(
    forms.buildTestPayload({
      spec,
      connection: null,
      draft: draft({ account: '1234567' }, {}),
    }),
    { provider: 'finam', settings: { account: '1234567' }, secrets: {} },
  )
})

test('buildSavePayload prefers the connection owner over the isService flag', () => {
  const personal = forms.buildSavePayload({
    spec,
    connection: { ...connection, owner: 'alice' },
    draft: draft({}, {}),
    isService: true,
  })
  assert.equal(personal.is_service, false)

  const service = forms.buildSavePayload({
    spec,
    connection,
    draft: draft({}, {}),
    isService: false,
  })
  assert.equal(service.is_service, true)
})

test('buildTestPayload sends the saved connection unless a fresh secret is typed', () => {
  assert.deepEqual(
    forms.buildTestPayload({
      spec,
      connection,
      draft: draft({ account: '1234567' }, { token: '' }),
    }),
    { id: 'c1' },
  )

  assert.deepEqual(
    forms.buildTestPayload({
      spec,
      connection,
      draft: draft(
        { account: '1234567', network: 'testnet' },
        { token: ' 0xnew ' },
      ),
    }),
    {
      provider: 'finam',
      settings: { account: '1234567', network: 'testnet' },
      secrets: { token: '0xnew' },
    },
  )
})