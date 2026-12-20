// The settings modal renders its section navigation in jsdom: the assertions
// are about the entries a user can click, not about the source text.
const assert = require('node:assert/strict')
const test = require('node:test')
const React = require('react')
const { createLoader, mount } = require('./support/tsx.cjs')

const SETTINGS = {
  chartStyle: 'candles',
  candlePalette: 'green-red',
  volume: true,
  grid: true,
  crosshair: true,
  timezone: 'msk',
  defaultSymbol: '',
  showInactiveSymbols: false,
  apiUrl: '',
  confirmClose: true,
  liveRefresh: 1,
  sounds: false,
  density: 'normal',
  conn: { finam: { ok: false, at: null }, hyperliquid: { ok: false, at: null } },
  riskToBacktest: true,
  motion: true,
  graphIndicators: [],
}

/** Section bodies are irrelevant here, so each one renders a marker instead. */
function marker(name) {
  return { [name]: () => React.createElement('div', null, name) }
}

async function renderModal(role, locale = 'en') {
  const env = mount()
  const { load } = createLoader()
  const { translate } = load('i18n/translations.ts')
  const stubs = {
    '@/auth/AuthContext': {
      useAuth: () => ({
        state: 'authenticated',
        user: { login: role, name: role, avatar_url: '', role },
      }),
    },
    '@/i18n/I18nContext': {
      useI18n: () => ({
        locale,
        setLocale: () => {},
        locales: ['ru', 'en', 'zh'],
        t: (key, vars) => translate(locale, key, vars),
      }),
    },
    '@/settings/AccountsContext': {
      useAccounts: () => ({ accounts: [], loading: false, error: null, reload: async () => {} }),
    },
    '@/settings/SettingsContext': {
      useSettings: () => ({ settings: SETTINGS, update: () => {}, reset: () => {} }),
    },
    '@/components/settings/QuoteProvidersSection': marker('QuoteProvidersSection'),
    '@/components/settings/ConnectionsSection': marker('ConnectionsSection'),
    '@/components/settings/AccountSection': marker('AccountSection'),
    '@/components/settings/ScheduleSection': marker('ScheduleSection'),
    '@/components/settings/UsersSection': marker('UsersSection'),
    '@/components/settings/GeneralSection': marker('GeneralSection'),
  }
  const { SettingsModal } = load('settings/SettingsModal.tsx', stubs)
  const { act } = React
  const { createRoot } = require('react-dom/client')
  const root = createRoot(env.container)
  await act(async () => {
    root.render(
      React.createElement(SettingsModal, {
        open: true,
        section: 'general',
        onClose: () => {},
        onSectionChange: () => {},
      }),
    )
  })
  await act(async () => {
    await Promise.resolve()
  })
  const nav = () => [...env.document.querySelectorAll('.set-nav')]
  return {
    labels: () => nav().map((button) => button.textContent.trim()),
    openSections: () => nav().map((button) => button.querySelector('span:last-child').textContent),
    async unmount() {
      await act(async () => {
        root.unmount()
      })
      env.restore()
    },
  }
}

test('the settings menu has no DLQ entry for an admin', async () => {
  const view = await renderModal('admin')
  try {
    assert.deepEqual(view.labels(), [
      'Quote providers',
      'Scheduled loading',
      'Users',
      'Exchanges & API keys',
      'Account & risk',
      'General',
    ])
    for (const label of view.labels()) {
      assert.doesNotMatch(label, /dlq/i, `${label} still mentions the DLQ`)
    }
  } finally {
    await view.unmount()
  }
})

test('the settings menu shows the same entries in every locale', async () => {
  for (const [locale, expected] of [
    ['ru', ['Провайдеры котировок', 'Плановая загрузка', 'Пользователи', 'Биржи и API-ключи', 'Счёт и риск', 'Общие']],
    ['zh', ['行情提供商', '定时加载', '用户', '交易所与 API 密钥', '账户与风险', '通用']],
  ]) {
    const view = await renderModal('admin', locale)
    try {
      assert.deepEqual(view.labels(), expected)
    } finally {
      await view.unmount()
    }
  }
})

test('a non-admin settings menu keeps the shared sections only', async () => {
  const view = await renderModal('trader')
  try {
    assert.deepEqual(view.openSections(), ['Exchanges & API keys', 'Account & risk', 'General'])
  } finally {
    await view.unmount()
  }
})
