const assert = require('node:assert/strict')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')

function loadControl() {
  const { load } = createLoader()
  return load('modes/live/liveControl.ts', {})
}

test('parseLiveAccount reads the account.Summary FetchLiveState pre-marshals', () => {
  const control = loadControl()
  const account = control.parseLiveAccount({
    account_id: 'acc-1',
    provider: 'finam',
    label: 'Основной',
    currency: 'RUB',
    equity: 125000.5,
    day_pnl: -1250.25,
    open_pnl: 300,
    margin_pct: 12.5,
    equity_history: [],
  })
  assert.equal(account.accountId, 'acc-1')
  assert.equal(account.provider, 'finam')
  assert.equal(account.label, 'Основной')
  assert.equal(account.currency, 'RUB')
  assert.equal(account.equity, 125000.5)
  assert.equal(account.dayPnl, -1250.25)

  // Numeric columns can arrive as decimal strings, and both shapes must parse.
  const strings = control.parseLiveAccount({ account_id: 'a', equity: '10.5', day_pnl: '-2' })
  assert.equal(strings.equity, 10.5)
  assert.equal(strings.dayPnl, -2)

  // null and a broken card both yield null so the KPI cards fall back to a dash
  // instead of rendering NaN.
  assert.equal(control.parseLiveAccount(null), null)
  assert.equal(control.parseLiveAccount({}), null)
  assert.equal(control.parseLiveAccount('nope'), null)
  assert.equal(control.parseLiveAccount([]), null)
  assert.equal(control.parseLiveAccount({ account_id: 'a', equity: 'wat' }).equity, null)
  assert.equal(control.parseLiveAccount({ account_id: 'a', day_pnl: null }).dayPnl, null)
})

test('formatMoney puts the account currency after the number and dashes a null', () => {
  const control = loadControl()
  assert.equal(control.formatMoney(125000.5, 'en', 'RUB'), '125,000.50 RUB')
  assert.equal(control.formatMoney(125000.5, 'en', ''), '125,000.50')
  assert.equal(control.formatMoney(0, 'en', 'USD'), '0.00 USD')
  assert.equal(control.formatMoney(null, 'en', 'RUB'), '—')
  assert.equal(control.formatMoney(Number.NaN, 'en', 'RUB'), '—')
})

test('formatSignedMoney keeps the sign so Day PnL shows the direction', () => {
  const control = loadControl()
  assert.equal(control.formatSignedMoney(-1250.25, 'en', 'RUB'), '-1,250.25 RUB')
  assert.equal(control.formatSignedMoney(1250.25, 'en', 'RUB'), '+1,250.25 RUB')
  assert.equal(control.formatSignedMoney(0, 'en', 'RUB'), '0.00 RUB')
  assert.equal(control.formatSignedMoney(null, 'en', 'RUB'), '—')
})
