const assert = require('node:assert/strict')
const test = require('node:test')
const React = require('react')
const { createLoader, mount } = require('./support/tsx.cjs')

function strategy(overrides = {}) {
  return {
    id: 's1',
    name: 'Krechetov Waves',
    instruments: [{ symbol: 'BTC', timeframe: '5min' }],
    status: 'running',
    heartbeat_at: '2026-03-10T00:00:00Z',
    error: null,
    requires_manual: false,
    pnl_history: [],
    ...overrides,
  }
}

function state(overrides = {}) {
  return {
    account: null,
    strategies: [strategy()],
    positions: [],
    updated_at: '2026-03-10T00:00:00Z',
    ...overrides,
  }
}

function accountCard(overrides = {}) {
  return {
    account_id: 'acc-1',
    provider: 'finam',
    label: 'Основной',
    currency: 'RUB',
    equity: 125000.5,
    day_pnl: -1250.25,
    open_pnl: 300,
    margin_pct: 12.5,
    equity_history: [],
    ...overrides,
  }
}

/**
 * Renders LiveMode against a scripted API layer so each control asserts both
 * the request it produced and the markup it re-rendered. The five endpoints
 * under test are the ones the router registers in
 * backend/internal/backend/server/server.go.
 */
async function renderLive(options = {}) {
  const env = mount()
  const requests = []
  const backend = {
    state: options.state ?? state(),
    journal: options.journal ?? { entries: [], total: 0 },
    account: options.account ?? null,
    link: options.link ?? {
      code: 'deadbeef',
      deep_link: 'https://t.me/bt_bot?start=deadbeef',
      expires_in: 600,
    },
    failState: options.failState ?? null,
    failLink: options.failLink ?? null,
    failMode: options.failMode ?? null,
    omitModeOnUpdate: options.omitModeOnUpdate ?? false,
    strategiesList: options.strategiesList ?? [{ id: 'st-1', name: 'Waves' }],
    versionsByStrategy: options.versionsByStrategy ?? null,
    templatesList: options.templatesList ?? [
      { id: 'tpl-1', name: 'Majors', instruments: [{ symbol: 'BTC', exchange: 'CRYPTO' }] },
    ],
    accountsList: options.accountsList ?? [
      {
        id: 'acc-1',
        label: 'Основной',
        provider: 'finam',
        externalAccountId: 'ext-1',
        currency: 'RUB',
      },
    ],
    onStartLiveStrategy: options.onStartLiveStrategy ?? null,
    onSetInstruments: options.onSetInstruments ?? null,
    onFetchJournal: options.onFetchJournal ?? null,
  }
  const api = {
    EXECUTION_MODES: ['confirm', 'autopilot', 'notify_only'],
    readExecutionMode: (value) =>
      value === 'confirm' || value === 'autopilot' || value === 'notify_only' ? value : null,
    parseExecutionMode: (value) =>
      value === 'autopilot' || value === 'notify_only' ? value : 'confirm',
    fetchLiveState: async () => {
      requests.push({ call: 'fetchLiveState' })
      if (backend.failState) throw backend.failState
      return {
        account: backend.account,
        strategies: backend.state.strategies,
        positions: backend.state.positions,
        updated_at: backend.state.updated_at,
      }
    },
    fetchLiveJournal: async (params) => {
      requests.push({ call: 'fetchLiveJournal', params })
      if (backend.onFetchJournal) return backend.onFetchJournal(params)
      return backend.journal
    },
    pauseLiveStrategy: async (id) => {
      requests.push({ call: 'pauseLiveStrategy', id })
      return strategy({ id, status: 'paused' })
    },
    resumeLiveStrategy: async (id) => {
      requests.push({ call: 'resumeLiveStrategy', id })
      return strategy({ id, status: 'running' })
    },
    restartLiveStrategy: async (id) => {
      requests.push({ call: 'restartLiveStrategy', id })
      return strategy({ id })
    },
    stopLiveStrategy: async (id) => {
      requests.push({ call: 'stopLiveStrategy', id })
      // The route answers the liveCard, but the list is re-read from
      // FetchLiveState like every other control, so the row must change there.
      backend.state.strategies = backend.state.strategies.map((item) =>
        item.id === id ? { ...item, status: 'stopped' } : item,
      )
      return strategy({ id, status: 'stopped' })
    },
    updateLiveStrategyMode: async (id, mode) => {
      requests.push({ call: 'updateLiveStrategyMode', id, mode })
      if (backend.failMode) throw backend.failMode
      return backend.omitModeOnUpdate
        ? strategy({ id })
        : strategy({ id, execution_mode: mode })
    },
    setLiveStrategyInstruments: async (id, instruments) => {
      requests.push({ call: 'setLiveStrategyInstruments', id, instruments })
      if (backend.onSetInstruments) return backend.onSetInstruments(id, instruments)
      return strategy({ id })
    },
    startLiveStrategy: async (payload) => {
      requests.push({ call: 'startLiveStrategy', payload })
      if (backend.onStartLiveStrategy) return backend.onStartLiveStrategy(payload)
      // StartLiveStrategy answers the runtime liveCard; FetchLiveState answers
      // strategyView, which has no execution_mode. Both shapes are real.
      const card = strategy({
        id: 's-new',
        name: payload.name ?? 'Waves live',
        status: 'running',
        instruments: payload.instruments.map((item) => ({ symbol: item.symbol, timeframe: null })),
        execution_mode: payload.executionMode ?? 'confirm',
      })
      backend.state.strategies = [...backend.state.strategies, { ...card, execution_mode: undefined }]
      return card
    },
    requestTelegramLink: async () => {
      requests.push({ call: 'requestTelegramLink' })
      if (backend.failLink) throw backend.failLink
      return backend.link
    },
    confirmLiveSignal: async (signalId, action) => {
      requests.push({ call: 'confirmLiveSignal', signalId, action })
    },
  }
  const stubs = {
    '@/api/client': {
      apiErrorMessage: (error) => (error && error.message) || String(error),
      apiClient: {},
    },
    '@/api/live': api,
    '@/api/templates': {
      fetchInstrumentTemplates: async () => backend.templatesList,
    },
    '@/api/strategies': {
      fetchStrategies: async () => backend.strategiesList,
      fetchStrategyVersions: async (strategyId) => {
        if (backend.versionsByStrategy) return backend.versionsByStrategy(strategyId)
        return [
          {
            versionHash: 'a'.repeat(64),
            strategyId: 'st-1',
            createdAt: '2026-03-01T00:00:00Z',
            timeframes: ['M5'],
            isActive: true,
          },
        ]
      },
    },
    '@/api/symbols': {
      fetchSymbols: async () => [
        { exchange: 'CRYPTO', symbol: 'BTC', is_active: true },
        { exchange: 'MOEX', symbol: 'SBER', is_active: true },
      ],
    },
    '@/settings/AccountsContext': {
      useAccounts: () => ({
        accounts: backend.accountsList,
        loading: false,
        error: null,
        reload: async () => {},
        replaceAccount: () => {},
      }),
      AccountsProvider: ({ children }) => children,
    },
    '@/settings/SettingsContext': {
      useSettings: () => ({ settings: { liveRefresh: 3600 }, update: () => {}, reset: () => {} }),
    },
  }
  const { load } = createLoader()
  const { I18nProvider } = load('i18n/I18nContext.tsx', stubs)
  const { LiveMode } = load('modes/live/LiveMode.tsx', stubs)
  const { act } = React
  const { createRoot } = require('react-dom/client')
  const root = createRoot(env.container)

  await act(async () => {
    root.render(React.createElement(I18nProvider, null, React.createElement(LiveMode, null)))
  })
  await settle()

  async function settle() {
    // Two turns: the load effect awaits two promises (state and journal).
    await act(async () => {
      await Promise.resolve()
    })
    await act(async () => {
      await Promise.resolve()
    })
  }

  const page = () => env.container.querySelector('.lv-page')

  return {
    env,
    requests,
    backend,
    text: () => page()?.textContent ?? '',
    // Sheets portal into document.body, outside the mounted container.
    find(selector) {
      return env.document.querySelector(selector)
    },
    findAll(selector) {
      return [...env.document.querySelectorAll(selector)]
    },
    kpi(index) {
      const nodes = [...env.document.querySelectorAll('.lv-kpi')]
      const node = nodes[index]
      return {
        label: node?.querySelector('.lv-kpi-label')?.textContent ?? '',
        value: node?.querySelector('.lv-kpi-value')?.textContent ?? '',
        className: node?.className ?? '',
      }
    },
    button(text) {
      return [...env.document.querySelectorAll('button')].find(
        (node) => (node.textContent ?? '').trim() === text,
      )
    },
    async click(node) {
      if (!node) throw new Error('node not found in the rendered page')
      await act(async () => {
        node.dispatchEvent(new env.window.MouseEvent('click', { bubbles: true }))
      })
      await settle()
    },
    async select(node, value) {
      if (!node) throw new Error('node not found in the rendered page')
      await act(async () => {
        const setter = Object.getOwnPropertyDescriptor(
          env.window.HTMLSelectElement.prototype,
          'value',
        ).set
        setter.call(node, value)
        node.dispatchEvent(new env.window.Event('change', { bubbles: true }))
      })
      await settle()
    },
    async type(node, value) {
      if (!node) throw new Error('node not found in the rendered page')
      await act(async () => {
        const setter = Object.getOwnPropertyDescriptor(
          env.window.HTMLInputElement.prototype,
          'value',
        ).set
        setter.call(node, value)
        node.dispatchEvent(new env.window.Event('input', { bubbles: true }))
      })
      await settle()
    },
    settle,
    async unmount() {
      await act(async () => {
        root.unmount()
      })
      env.restore()
    },
  }
}

test('the Equity card renders the account equity FetchLiveState returned', async () => {
  const view = await renderLive({ account: accountCard() })
  try {
    assert.equal(view.kpi(0).label, 'Equity')
    assert.equal(view.kpi(0).value, '125,000.50 RUB')
  } finally {
    await view.unmount()
  }
})

test('the Day PnL card renders the account day_pnl and marks a loss', async () => {
  const view = await renderLive({ account: accountCard() })
  try {
    assert.equal(view.kpi(1).label, 'Day P&L')
    assert.equal(view.kpi(1).value, '-1,250.25 RUB')
    assert.match(view.kpi(1).className, /is-down/)
  } finally {
    await view.unmount()
  }

  // A gain must not keep the loss styling, and the currency suffix follows the
  // account (an account with no currency renders the bare number).
  const gain = await renderLive({ account: accountCard({ day_pnl: 42.5, currency: 'USD' }) })
  try {
    assert.equal(gain.kpi(1).value, '+42.50 USD')
    assert.equal(gain.kpi(0).value, '125,000.50 USD')
    assert.doesNotMatch(gain.kpi(1).className, /is-down/)
  } finally {
    await gain.unmount()
  }
})

test('the Equity and Day PnL cards fall back to a dash when the account is missing', async () => {
  const view = await renderLive({ account: null })
  try {
    assert.equal(view.kpi(0).value, '—')
    assert.equal(view.kpi(1).value, '—')
  } finally {
    await view.unmount()
  }

  // account.Summary encodes nullable money columns as null when the provider
  // has no snapshot yet.
  const empty = await renderLive({ account: accountCard({ equity: null, day_pnl: null }) })
  try {
    assert.equal(empty.kpi(0).value, '—')
    assert.equal(empty.kpi(1).value, '—')
  } finally {
    await empty.unmount()
  }
})

test('the start control posts StartLiveStrategy and the started row joins the list', async () => {
  const view = await renderLive()
  try {
    await view.click(view.button('Start Live'))
    const dialog = view.find('[role="dialog"]')
    assert.ok(dialog, 'the start form did not open')

    const selects = [...dialog.querySelectorAll('select')]
    // strategy, version, timeframe, account, template
    await view.select(selects[0], 'st-1')
    await view.select(selects[1], 'a'.repeat(64))
    await view.select(selects[2], 'H1')
    await view.select(selects[3], 'acc-1')
    await view.select(selects[4], 'tpl-1')

    const submit = [...dialog.querySelectorAll('button')].find((node) =>
      node.className.includes('primary'),
    )
    assert.equal(submit.disabled, true, 'start must wait for an instrument')

    // The template only sets the dropdown; "Add" commits its instruments to the
    // set the endpoint receives.
    await view.click(view.button('Add'))
    assert.equal(dialog.querySelector('.lv-inst-chip').textContent.includes('BTC'), true)
    await view.click(dialog.querySelector('.lv-inst-chip'))
    assert.equal(submit.disabled, true, 'removing the only instrument must block start')

    await view.click(view.button('Add'))
    assert.equal(submit.disabled, false, 'start stayed disabled after picking an instrument')

    await view.click([...dialog.querySelectorAll('.lv-seg-btn')].find((node) => node.textContent === 'Autopilot'))
    await view.click(submit)

    const payload = view.requests.find((item) => item.call === 'startLiveStrategy')?.payload
    assert.deepEqual(payload, {
      versionHash: 'a'.repeat(64),
      instruments: [{ symbol: 'BTC', exchange: 'CRYPTO' }],
      timeframe: 'H1',
      executionMode: 'autopilot',
      name: undefined,
      accountId: 'acc-1',
    })

    // The modal closes and the list reloads: the new row renders with the mode
    // this session posted, even though strategyView carries no execution_mode.
    assert.equal(view.find('[role="dialog"]'), null, 'the start form stayed open')
    assert.equal(view.findAll('.lv-mode-select').length, 2)
    assert.equal(view.findAll('.lv-mode-select')[1].value, 'autopilot')
    assert.match(view.text(), /Waves live/)
  } finally {
    await view.unmount()
  }
})

test('the stop control posts StopLiveStrategy and the card switches to Stopped', async () => {
  const view = await renderLive()
  try {
    assert.match(view.text(), /Running/)
    await view.click(view.button('Stop'))

    assert.deepEqual(
      view.requests.filter((item) => item.call === 'stopLiveStrategy'),
      [{ call: 'stopLiveStrategy', id: 's1' }],
    )
    assert.equal(view.findAll('.lv-status')[0].textContent, 'Stopped')
    assert.doesNotMatch(view.text(), /Running/)
  } finally {
    await view.unmount()
  }
})

test('an unread mode shows as unknown instead of claiming Confirm', async () => {
  // FetchLiveState answers strategyView, which has no execution_mode. Showing
  // the default would report an autopilot strategy as confirm mode — a money-
  // relevant lie — so the selector renders a dash until a card reports it.
  const view = await renderLive()
  try {
    const select = view.find('.lv-mode-select')
    assert.equal(select.value, '')
    assert.equal(select.querySelector('option').textContent, '—')
  } finally {
    await view.unmount()
  }
})

test('a control card that omits execution_mode does not invent Confirm', async () => {
  // Pause/Resume/Restart answer a card that can omit execution_mode. Reading
  // that as the default would report the stored mode wrongly — an unread mode
  // would claim "confirm" — so the selector must keep what it already knew.
  const unread = await renderLive()
  try {
    assert.equal(unread.find('.lv-mode-select').value, '')
    await unread.click(unread.button('Pause'))
    assert.deepEqual(
      unread.requests.filter((item) => item.call === 'pauseLiveStrategy'),
      [{ call: 'pauseLiveStrategy', id: 's1' }],
    )
    assert.equal(unread.find('.lv-mode-select').value, '')
  } finally {
    await unread.unmount()
  }

  // A mode this session did read (autopilot) must survive the same card too.
  const known = await renderLive()
  try {
    await known.select(known.find('.lv-mode-select'), 'autopilot')
    assert.equal(known.find('.lv-mode-select').value, 'autopilot')
    await known.click(known.button('Pause'))
    assert.equal(known.find('.lv-mode-select').value, 'autopilot')
  } finally {
    await known.unmount()
  }
})

test('a mode FetchLiveState does carry renders instead of a dash', async () => {
  const view = await renderLive({
    state: state({ strategies: [strategy({ execution_mode: 'notify_only' })] }),
  })
  try {
    const select = view.find('.lv-mode-select')
    assert.equal(select.value, 'notify_only')
    assert.equal(select.selectedOptions[0].textContent, 'Notify only')
    assert.equal(select.querySelector('option[value=""]'), null, 'the dash stayed after a real mode')
  } finally {
    await view.unmount()
  }
})

test('the mode selector posts UpdateLiveStrategyMode and keeps the picked mode', async () => {
  const view = await renderLive()
  try {
    await view.select(view.find('.lv-mode-select'), 'notify_only')

    assert.deepEqual(
      view.requests.filter((item) => item.call === 'updateLiveStrategyMode'),
      [{ call: 'updateLiveStrategyMode', id: 's1', mode: 'notify_only' }],
    )
    // The card the route answers with carries the stored mode, and FetchLiveState
    // does not, so that card is what keeps the selector off the dash.
    assert.equal(view.find('.lv-mode-select').value, 'notify_only')
  } finally {
    await view.unmount()
  }
})

test('a mode change card that omits execution_mode keeps the picked mode', async () => {
  // Normal mode changes well: the card carries the stored mode. When it does
  // not, the optimistic pick must stay — resetting to confirm would report a
  // mode the service never stored.
  const view = await renderLive({ omitModeOnUpdate: true })
  try {
    await view.select(view.find('.lv-mode-select'), 'autopilot')
    assert.deepEqual(
      view.requests.filter((item) => item.call === 'updateLiveStrategyMode'),
      [{ call: 'updateLiveStrategyMode', id: 's1', mode: 'autopilot' }],
    )
    assert.equal(view.find('.lv-mode-select').value, 'autopilot')
  } finally {
    await view.unmount()
  }
})

test('a failed mode change rolls the selector back and reports the error', async () => {
  const view = await renderLive({ failMode: new Error('execution_mode должен быть confirm') })
  try {
    await view.select(view.find('.lv-mode-select'), 'autopilot')
    assert.equal(view.find('.lv-mode-select').value, '')
    assert.match(view.find('[role="alert"]').textContent, /execution_mode должен быть confirm/)
  } finally {
    await view.unmount()
  }
})

test('the Telegram control requests a link and shows the code and deep link', async () => {
  const view = await renderLive()
  try {
    assert.equal(view.find('.lv-tg-code-value'), null, 'the link sheet rendered before the click')
    await view.click(view.button('Link Telegram'))

    assert.deepEqual(
      view.requests.filter((item) => item.call === 'requestTelegramLink'),
      [{ call: 'requestTelegramLink' }],
    )
    assert.equal(view.find('.lv-tg-code-value').textContent, 'deadbeef')
    const anchor = view.find('.lv-tg-link')
    assert.equal(anchor.getAttribute('href'), 'https://t.me/bt_bot?start=deadbeef')
    assert.equal(anchor.getAttribute('target'), '_blank')
    assert.match(view.find('[role="dialog"]').textContent, /valid for 10 min/)
  } finally {
    await view.unmount()
  }
})

test('a failed Telegram link surfaces the backend detail instead of an empty code', async () => {
  const view = await renderLive({ failLink: new Error('Telegram-бот не настроен') })
  try {
    await view.click(view.button('Link Telegram'))
    assert.equal(view.find('.lv-tg-code-value'), null)
    assert.match(view.find('[role="dialog"]').textContent, /Telegram-бот не настроен/)
  } finally {
    await view.unmount()
  }
})

test('the signal controls post ConfirmLiveSignal with the typed id and action', async () => {
  const view = await renderLive()
  try {
    const input = view.find('.lv-signal-input')
    const confirm = view.button('Confirm')
    const skip = view.button('Skip')
    assert.equal(confirm.disabled, true, 'confirm must wait for an id')
    assert.equal(skip.disabled, true, 'skip must wait for an id')

    await view.type(input, 'sig-1')
    assert.equal(confirm.disabled, false)
    await view.click(confirm)

    assert.deepEqual(
      view.requests.filter((item) => item.call === 'confirmLiveSignal'),
      [{ call: 'confirmLiveSignal', signalId: 'sig-1', action: 'confirm' }],
    )
    // The input clears and the list refreshes after the 204 answer.
    assert.equal(view.find('.lv-signal-input').value, '')
    assert.ok(
      view.requests.filter((item) => item.call === 'fetchLiveState').length >= 2,
      'the state was not refreshed after the confirmation',
    )
  } finally {
    await view.unmount()
  }
})

test('the skip control posts the skip action for the same signal', async () => {
  const view = await renderLive()
  try {
    await view.type(view.find('.lv-signal-input'), 'sig-2')
    await view.click(view.button('Skip'))
    assert.deepEqual(
      view.requests.filter((item) => item.call === 'confirmLiveSignal'),
      [{ call: 'confirmLiveSignal', signalId: 'sig-2', action: 'skip' }],
    )
  } finally {
    await view.unmount()
  }
})

test('journal kind filter keeps strategy last signal and unknown kinds fall back to raw kind', async () => {
  const allEntries = [
    {
      id: 'e1',
      kind: 'event',
      at: '2026-03-10T00:00:00Z',
      strategy_id: 's1',
      symbol: 'BTC',
      message: 'BUY BTC',
    },
    {
      id: 'e2',
      kind: 'order',
      at: '2026-03-10T00:01:00Z',
      strategy_id: 's1',
      symbol: 'BTC',
      message: 'Filled order',
    },
    {
      id: 'e3',
      kind: 'custom_kind',
      at: '2026-03-10T00:02:00Z',
      strategy_id: 's1',
      symbol: 'BTC',
      message: 'Custom entry',
    },
  ]
  const view = await renderLive({
    onFetchJournal: (params) => ({
      entries: params?.kind ? allEntries.filter((item) => item.kind === params.kind) : allEntries,
      total: allEntries.length,
    }),
  })
  try {
    assert.equal(view.find('.lv-strategy-signal-text').textContent, 'BUY BTC')
    assert.equal(view.findAll('.lv-kind')[2].textContent, 'custom_kind')

    await view.click(view.button('Orders'))
    assert.equal(view.findAll('.lv-journal-row').length, 1)
    assert.equal(view.find('.lv-strategy-signal-text').textContent, 'BUY BTC')
  } finally {
    await view.unmount()
  }
})

test('action error survives journal filter polls and can be dismissed', async () => {
  const view = await renderLive({ failMode: new Error('mode rejected') })
  try {
    await view.select(view.find('.lv-mode-select'), 'autopilot')
    assert.match(view.find('.lv-error--action').textContent, /mode rejected/)

    // Trigger a fresh poll via kind filter change: actionError must stay visible.
    await view.click(view.button('Events'))
    assert.match(view.find('.lv-error--action').textContent, /mode rejected/)

    await view.click(view.find('.lv-error-dismiss'))
    assert.equal(view.find('.lv-error--action'), null)
  } finally {
    await view.unmount()
  }
})

test('positions filter out closed rows, guard short PnL pct and invalid heartbeat', async () => {
  const view = await renderLive({
    state: state({
      strategies: [strategy({ heartbeat_at: 'not-a-date' })],
      positions: [
        {
          id: 'p-open-short',
          status: 'open',
          symbol: 'BTC',
          strategy_id: 's1',
          strategy_name: 'Waves',
          side: 'short',
          qty: -2,
          entry_price: 100,
          current_price: 90,
          pnl: 20,
          stop_loss: null,
          take_profit: null,
          opened_at: '2026-03-10T00:00:00Z',
          requires_manual: false,
        },
        {
          id: 'p-zero',
          status: 'open',
          symbol: 'ETH',
          strategy_id: 's1',
          strategy_name: 'Waves',
          side: 'long',
          qty: 1,
          entry_price: 100,
          current_price: 100,
          pnl: 0,
          stop_loss: null,
          take_profit: null,
          opened_at: '2026-03-10T00:00:00Z',
          requires_manual: false,
        },
        {
          id: 'p-closed',
          status: 'closed',
          symbol: 'SOL',
          strategy_id: 's1',
          strategy_name: 'Waves',
          side: 'long',
          qty: 5,
          entry_price: 10,
          current_price: 12,
          pnl: 100,
          stop_loss: null,
          take_profit: null,
          opened_at: '2026-03-10T00:00:00Z',
          requires_manual: false,
        },
      ],
    }),
  })
  try {
    assert.match(view.find('.lv-strategy-meta').textContent, /no data/)
    assert.equal(view.kpi(3).value, '2')
    assert.equal(view.kpi(2).value, '+20.00')
    const rows = view.findAll('.lv-table tbody tr')
    assert.equal(rows.length, 2)
    // Short position with qty -2, entry 100, pnl +20 => +10.00% (is-up)
    const shortPnlCell = rows[0].querySelectorAll('td')[6]
    assert.equal(shortPnlCell.textContent, '+10.00%')
    assert.match(shortPnlCell.className, /is-up/)
    // Zero PnL must not receive is-up or is-down
    const zeroPnlCell = rows[1].querySelectorAll('td')[6]
    assert.doesNotMatch(zeroPnlCell.className, /is-up|is-down/)
  } finally {
    await view.unmount()
  }
})

test('LiveStartModal filters inactive items, clears stale version on switch, and blocks dismiss while saving', async () => {
  let resolveSecondVersions
  let resolveStart
  const view = await renderLive({
    strategiesList: [
      { id: 'st-1', name: 'Active One', isactive: true },
      { id: 'st-2', name: 'Active Two', isactive: true },
      { id: 'st-dead', name: 'Inactive Strategy', isactive: false },
    ],
    accountsList: [
      { id: 'acc-1', label: 'Active Acc', provider: 'finam', externalAccountId: 'e1', currency: 'RUB', isActive: true },
      { id: 'acc-dead', label: 'Disabled Acc', provider: 'finam', externalAccountId: 'e2', currency: 'RUB', isActive: false },
    ],
    versionsByStrategy: (id) => {
      if (id === 'st-1') {
        return Promise.resolve([
          { versionHash: 'a'.repeat(64), strategyId: 'st-1', createdAt: '2026-03-01', timeframes: ['M5'], isActive: true },
        ])
      }
      return new Promise((resolve) => {
        resolveSecondVersions = resolve
      })
    },
    onStartLiveStrategy: () =>
      new Promise((resolve) => {
        resolveStart = resolve
      }),
  })
  try {
    await view.click(view.button('Start Live'))
    const dialog = view.find('[role="dialog"]')
    assert.equal(view.env.document.activeElement, dialog)

    const selects = [...dialog.querySelectorAll('select')]
    assert.doesNotMatch(selects[0].textContent, /Inactive Strategy/)
    assert.doesNotMatch(selects[3].textContent, /Disabled Acc/)

    // Pick st-1, add instrument, then switch to st-2 whose versions are pending.
    await view.select(selects[0], 'st-1')
    assert.equal(selects[1].value, 'a'.repeat(64))
    await view.select(selects[4], 'tpl-1')
    await view.click(view.button('Add'))

    await view.select(selects[0], 'st-2')
    const submit = [...dialog.querySelectorAll('button')].find((node) => node.className.includes('primary'))
    assert.equal(selects[1].value, '')
    assert.equal(submit.disabled, true, 'must not allow submitting stale versionHash while loading')

    // Resolve st-2 versions and start submitting.
    resolveSecondVersions([
      { versionHash: 'b'.repeat(64), strategyId: 'st-2', createdAt: '2026-03-02', timeframes: ['M5'], isActive: true },
    ])
    await view.settle()
    assert.equal(selects[1].value, 'b'.repeat(64))

    await view.click(submit)
    // While saving, Escape and X button must not dismiss the modal.
    view.env.window.dispatchEvent(new view.env.window.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await view.settle()
    assert.ok(view.find('[role="dialog"]'), 'Escape closed the modal while saving')
    assert.equal(dialog.querySelector('.lv-inst-head button').disabled, true)

    resolveStart(strategy({ id: 's-new', execution_mode: 'confirm' }))
    await view.settle()
    assert.equal(view.find('[role="dialog"]'), null)
  } finally {
    await view.unmount()
  }
})

test('LiveInstrumentsModal keeps untoggled initial symbols visible so they can be re-selected', async () => {
  const view = await renderLive()
  try {
    await view.click(view.button('Instrument set'))
    const dialog = view.find('[role="dialog"]')
    assert.ok(dialog)
    assert.equal(view.env.document.activeElement, dialog)

    const chip = dialog.querySelector('.lv-inst-chip')
    assert.equal(chip.getAttribute('aria-pressed'), 'true')
    await view.click(chip)

    // Chip must remain in the grid with aria-pressed="false"
    const untoggled = dialog.querySelector('.lv-inst-chip')
    assert.ok(untoggled, 'untoggled initial symbol disappeared from grid')
    assert.equal(untoggled.getAttribute('aria-pressed'), 'false')

    // Clicking again restores it
    await view.click(untoggled)
    assert.equal(dialog.querySelector('.lv-inst-chip').getAttribute('aria-pressed'), 'true')
  } finally {
    await view.unmount()
  }
})

test('LiveTelegramModal omits expiry when expires_in <= 0 and supports retry on error', async () => {
  const view = await renderLive({
    failLink: new Error('Temporary failure'),
    link: { code: 'abc123', deep_link: 'https://t.me/bt_bot?start=abc123', expires_in: 0 },
  })
  try {
    await view.click(view.button('Link Telegram'))
    assert.match(view.find('[role="dialog"]').textContent, /Temporary failure/)
    const retry = view.button('Try again')
    assert.ok(retry, 'retry button missing on Telegram error')

    view.backend.failLink = null
    await view.click(retry)
    assert.equal(view.find('.lv-tg-code-value').textContent, 'abc123')
    assert.doesNotMatch(view.find('[role="dialog"]').textContent, /valid for/)
  } finally {
    await view.unmount()
  }
})
