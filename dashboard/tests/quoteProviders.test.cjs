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

const quote = loadTs('../src/settings/quoteProviders.ts')

function spec(code, name) {
  return {
    code,
    name: name ?? code,
    quoteProbeSupported: true,
    tradingAuthSupported: false,
    serviceConnectionRequired: code === 'finam',
    fields: [],
    instrumentExchanges: [],
    quoteLoad: true,
    instrumentsCount: 0,
    lastCheck: null,
  }
}

test('sortQuoteProviders pins the five platform sources and appends the rest alphabetically', () => {
  const sorted = quote.sortQuoteProviders([
    spec('tradingview', 'TradingView'),
    spec('acme', 'Acme'),
    spec('bybit', 'Bybit'),
    spec('t-invest', 'T-Invest'),
    spec('finam', 'Finam'),
    spec('hyperliquid', 'Hyperliquid'),
    spec('zeta', 'Zeta'),
  ])
  assert.deepEqual(
    sorted.map((item) => item.code),
    ['finam', 't-invest', 'hyperliquid', 'bybit', 'tradingview', 'acme', 'zeta'],
  )
})

test('quoteProviderMeta carries the channel, target and ok detail of every source', () => {
  assert.deepEqual(quote.quoteProviderMeta('finam'), {
    channel: 'set.pr.channel.finam',
    target: 'api.finam.ru/v1/sessions',
    okDetail: 'set.pr.detail.finam',
  })
  assert.deepEqual(quote.quoteProviderMeta('t-invest'), {
    channel: 'set.pr.channel.t-invest',
    target: 'invest-public-api.tbank.ru/rest',
    okDetail: 'set.pr.detail.t-invest',
  })
  assert.equal(quote.quoteProviderMeta('bybit').target, 'api.bybit.com/v5/market/kline')
  assert.equal(
    quote.quoteProviderMeta('tradingview').target,
    'data.tradingview.com/socket.io/websocket',
  )
  assert.equal(quote.quoteProviderMeta('acme'), null)
})

test('quoteProbeStatus follows testing, token and last check', () => {
  const ok = { ok: true, latencyMs: 84, checkedAt: '2026-11-17T09:00:00Z', summary: 'ok', error: null }
  const bad = { ok: false, latencyMs: null, checkedAt: '2026-11-17T09:00:00Z', summary: null, error: '401' }

  assert.equal(
    quote.quoteProbeStatus({ testing: true, tokenRequired: false, hasToken: true, lastCheck: ok }),
    'testing',
  )
  assert.equal(
    quote.quoteProbeStatus({ testing: false, tokenRequired: true, hasToken: false, lastCheck: ok }),
    'no-token',
  )
  assert.equal(
    quote.quoteProbeStatus({ testing: false, tokenRequired: true, hasToken: true, lastCheck: null }),
    'idle',
  )
  assert.equal(
    quote.quoteProbeStatus({ testing: false, tokenRequired: true, hasToken: true, lastCheck: ok }),
    'ok',
  )
  assert.equal(
    quote.quoteProbeStatus({ testing: false, tokenRequired: false, hasToken: false, lastCheck: bad }),
    'error',
  )
})

test('checkAgoText renders the relative age of a stored check', () => {
  const twoMinutesAgo = new Date(Date.now() - 120_000).toISOString()
  assert.equal(quote.checkAgoText(twoMinutesAgo, 'en-US'), '2 minutes ago')
  assert.equal(quote.checkAgoText(null, 'en-US'), '—')
  assert.equal(quote.checkAgoText('nope', 'en-US'), '—')
})

test('countNoun and quoteCountText pick the right form for the provider', () => {
  assert.equal(quote.countNoun('finam', 12300, 'ru'), 'тикеров')
  assert.equal(quote.countNoun('finam', 1, 'ru'), 'тикер')
  assert.equal(quote.countNoun('finam', 3, 'ru'), 'тикера')
  assert.equal(quote.countNoun('hyperliquid', 532, 'ru'), 'перпа')
  assert.equal(quote.countNoun('bybit', 20, 'ru'), 'перпов')
  assert.equal(quote.countNoun('bybit', 11, 'ru'), 'перпов')
  assert.equal(quote.countNoun('tradingview', 5, 'ru'), null)

  const ru = quote.quoteCountText('finam', 12300, 'ru')
  assert.ok(ru.endsWith(' тикеров'), ru)
  assert.ok(ru.replace(/\u00a0|\u202f/g, ' ').startsWith('12 300'), ru)
  assert.equal(quote.quoteCountText('bybit', 20, 'en'), '20 perps')
})
