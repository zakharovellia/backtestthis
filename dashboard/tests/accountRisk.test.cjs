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

const risk = loadTs('../src/settings/accountRisk.ts')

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
    riskPct: 1.5,
    maxDailyLossPct: 5,
    maxPositions: 3,
    ...overrides,
  }
}

test('accountRiskRows is empty without accounts, so the section shows no controls', () => {
  assert.deepEqual(risk.accountRiskRows([]), [])
})

test('accountRiskRows carries the risk values that come from the account', () => {
  const rows = risk.accountRiskRows([account({})])
  assert.deepEqual(rows, [
    {
      account: account({}),
      risk: { riskPct: 1.5, maxDailyLossPct: 5, maxPositions: 3 },
    },
  ])
})

test('accountRisk clamps values and keeps cleared limits null', () => {
  assert.deepEqual(
    risk.accountRisk(account({ riskPct: 9, maxDailyLossPct: null, maxPositions: null })),
    { riskPct: 5, maxDailyLossPct: null, maxPositions: null },
  )
  assert.deepEqual(
    risk.accountRisk(account({ riskPct: 0.04, maxDailyLossPct: 0, maxPositions: 0 })),
    { riskPct: 0.1, maxDailyLossPct: 0.5, maxPositions: 1 },
  )
})

test('applyRiskPatch changes only the patched fields and can clear limits', () => {
  const base = { riskPct: 1, maxDailyLossPct: 3, maxPositions: 5 }
  assert.deepEqual(risk.applyRiskPatch(base, { riskPct: 0.04 }), {
    riskPct: 0.1,
    maxDailyLossPct: 3,
    maxPositions: 5,
  })
  assert.deepEqual(risk.applyRiskPatch(base, { maxDailyLossPct: null }), {
    riskPct: 1,
    maxDailyLossPct: null,
    maxPositions: 5,
  })
  assert.deepEqual(risk.applyRiskPatch(base, { maxPositions: null }), {
    riskPct: 1,
    maxDailyLossPct: 3,
    maxPositions: null,
  })
  assert.deepEqual(risk.applyRiskPatch(base, { maxPositions: 99 }), {
    riskPct: 1,
    maxDailyLossPct: 3,
    maxPositions: 30,
  })
  assert.deepEqual(risk.applyRiskPatch(base, {}), base)
  assert.equal(risk.sameAccountRisk(base, risk.applyRiskPatch(base, {})), true)
})

test('riskPayload sends only the fields present in the patch', () => {
  assert.deepEqual(risk.riskPayload({}), {})
  assert.deepEqual(risk.riskPayload({ riskPct: 2 }), { risk_pct: 2 })
  assert.deepEqual(risk.riskPayload({ maxDailyLossPct: null }), {
    max_daily_loss_pct: null,
  })
  assert.deepEqual(risk.riskPayload({ maxPositions: 4 }), { max_positions: 4 })
  assert.deepEqual(
    risk.riskPayload({ riskPct: 99, maxDailyLossPct: 2.3, maxPositions: 99 }),
    { risk_pct: 5, max_daily_loss_pct: 2.5, max_positions: 30 },
  )
})

test('persistAccountRisk keeps the server value on success', async () => {
  const previous = { riskPct: 1, maxDailyLossPct: null, maxPositions: null }
  let received = null
  const outcome = await risk.persistAccountRisk({
    previous,
    input: { id: 'a1', risk_pct: 2 },
    save: async (input) => {
      received = input
      return account({ riskPct: 2 })
    },
    describeError: () => 'unreachable',
  })
  assert.deepEqual(received, { id: 'a1', risk_pct: 2 })
  assert.equal(outcome.status, 'saved')
  assert.deepEqual(outcome.risk, { riskPct: 2, maxDailyLossPct: 5, maxPositions: 3 })
})

test('persistAccountRisk rolls back to the previous value on failure', async () => {
  const previous = { riskPct: 1, maxDailyLossPct: 3, maxPositions: 5 }
  const outcome = await risk.persistAccountRisk({
    previous,
    input: { id: 'a1', risk_pct: 2 },
    save: async () => {
      throw new Error('boom')
    },
    describeError: (error) => error.message,
  })
  assert.equal(outcome.status, 'failed')
  assert.deepEqual(outcome.risk, previous)
  assert.equal(outcome.message, 'boom')
})

test('menuRisk shows the account risk and no synthetic value without accounts', () => {
  assert.equal(risk.menuRisk([]), null)
  assert.deepEqual(
    risk.menuRisk([account({ provider: 'hyperliquid', label: 'Perps', riskPct: 0.5 })]),
    { provider: 'hyperliquid', label: 'Perps', riskPct: 0.5 },
  )
  assert.deepEqual(risk.menuRisk([account({ riskPct: 7 })]).riskPct, 5)
})

test('backtestRisk follows the account only while the toggle is on', () => {
  assert.equal(risk.backtestRisk([], true, '1'), '1')
  assert.equal(risk.backtestRisk([account({ riskPct: 2 })], true, '1'), '2')
  assert.equal(risk.backtestRisk([account({ riskPct: 2 })], false, '1'), '1')
  assert.equal(risk.backtestRisk([account({ riskPct: 3.4 })], true, '1'), '3.4')
})

test('the backtest toggle stays visible while account controls are hidden', () => {
  assert.deepEqual(risk.accountRiskSection([]), {
    rows: [],
    empty: true,
    toggleVisible: true,
  })
  const withAccounts = risk.accountRiskSection([account({})])
  assert.equal(withAccounts.empty, false)
  assert.equal(withAccounts.rows.length, 1)
  assert.equal(withAccounts.toggleVisible, true)
})

test('the busy flag is tracked per account', () => {
  let saving = {}
  saving = risk.markSaving(saving, 'a1', true)
  saving = risk.markSaving(saving, 'a2', true)
  assert.deepEqual(saving, { a1: true, a2: true })
  saving = risk.markSaving(saving, 'a1', false)
  assert.deepEqual(saving, { a1: false, a2: true })
})

test('a second keyboard-driven save is dropped while one is in flight', async () => {
  const resolvers = []
  const inputs = []
  const writer = risk.createAccountRiskWriter({
    save: (input) =>
      new Promise((resolve) => {
        inputs.push(input)
        resolvers.push(resolve)
      }),
    describeError: () => 'boom',
  })
  const previous = { riskPct: 1, maxDailyLossPct: null, maxPositions: null }
  const target = account({ id: 'a1' })
  const first = writer.save({ account: target, previous, patch: { riskPct: 2 } })
  assert.equal(writer.isPending('a1'), true)
  const duplicate = writer.save({ account: target, previous, patch: { riskPct: 2 } })
  assert.equal(await duplicate, null)
  assert.equal(inputs.length, 1)
  resolvers[0](account({ id: 'a1', riskPct: 2 }))
  const outcome = await first
  assert.equal(outcome.status, 'saved')
  assert.equal(writer.isPending('a1'), false)
})

test('two accounts save independently', async () => {
  const resolvers = new Map()
  const inputs = []
  const writer = risk.createAccountRiskWriter({
    save: (input) =>
      new Promise((resolve) => {
        inputs.push(input.id)
        resolvers.set(input.id, resolve)
      }),
    describeError: () => 'boom',
  })
  const previous = { riskPct: 1, maxDailyLossPct: null, maxPositions: null }
  const first = writer.save({
    account: account({ id: 'a1' }),
    previous,
    patch: { riskPct: 2 },
  })
  const second = writer.save({
    account: account({ id: 'a2' }),
    previous,
    patch: { riskPct: 3 },
  })
  assert.deepEqual(inputs, ['a1', 'a2'])
  assert.equal(writer.isPending('a1'), true)
  assert.equal(writer.isPending('a2'), true)
  resolvers.get('a1')(account({ id: 'a1', riskPct: 2 }))
  await first
  assert.equal(writer.isPending('a1'), false)
  assert.equal(writer.isPending('a2'), true)
  resolvers.get('a2')(account({ id: 'a2', riskPct: 3 }))
  await second
  assert.equal(writer.isPending('a2'), false)
})

test('loss text survives a save of another account and is dropped for its own change', () => {
  const before = {
    a1: { riskPct: 1, maxDailyLossPct: 3, maxPositions: 5 },
    a2: { riskPct: 2, maxDailyLossPct: 4, maxPositions: 6 },
  }
  const text = { a2: '4,5' }
  const savedOther = risk.reconcileLossText({
    text,
    previous: before,
    next: { ...before, a1: { ...before.a1, maxDailyLossPct: 7 } },
    focused: null,
  })
  assert.deepEqual(savedOther, { a2: '4,5' })

  const ownChange = risk.reconcileLossText({
    text,
    previous: before,
    next: { ...before, a2: { ...before.a2, maxDailyLossPct: 9 } },
    focused: null,
  })
  assert.deepEqual(ownChange, {})

  const focused = risk.reconcileLossText({
    text,
    previous: before,
    next: { ...before, a2: { ...before.a2, maxDailyLossPct: 9 } },
    focused: 'a2',
  })
  assert.deepEqual(focused, { a2: '4,5' })
})
