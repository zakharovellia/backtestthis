// Component-level checks for the sign-in and settings screens: both render in
// jsdom through the shared loader, with the auth and settings providers stubbed
// so the assertions stay about the markup the user sees.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const test = require('node:test')
const React = require('react')
const { createLoader, mount } = require('./support/tsx.cjs')

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, relativePath), 'utf8')
}

async function render(element) {
  const env = mount()
  const { act } = React
  const { createRoot } = require('react-dom/client')
  const { MemoryRouter } = require('react-router-dom')
  const root = createRoot(env.container)
  await act(async () => {
    root.render(React.createElement(MemoryRouter, null, element))
  })
  await act(async () => {
    await Promise.resolve()
  })
  return {
    doc: env.document,
    text: () => env.container.textContent ?? '',
    async unmount() {
      await act(async () => {
        root.unmount()
      })
      env.restore()
    },
  }
}

async function renderAuthCard(overrides) {
  const { load } = createLoader()
  const { I18nProvider } = load('i18n/I18nContext.tsx')
  const stubs = {
    '@/auth/AuthContext': {
      useAuth: () => ({
        state: 'authenticated',
        user: overrides.user,
        error: null,
        providers: ['github'],
        login: () => {},
        logout: async () => {},
        refresh: async () => {},
      }),
    },
    '@/i18n/I18nContext': {
      useI18n: () => ({
        locale: overrides.locale ?? 'en',
        setLocale: () => {},
        locales: ['ru', 'en', 'zh'],
        t: (key, vars) => {
          const { translate } = load('i18n/translations.ts')
          return translate(overrides.locale ?? 'en', key, vars)
        },
      }),
    },
  }
  const { AuthCard } = load('components/AuthCard.tsx', stubs)
  return render(React.createElement(AuthCard))
}

test('AuthCard names the user once when the profile has no display name', async () => {
  const view = await renderAuthCard({
    user: { login: 'zakharovellia', name: null, avatar_url: '', provider: 'github' },
  })
  try {
    const subtitle = view.doc.querySelector('.auth-card-subtitle').textContent.trim()
    assert.equal(subtitle, 'Signed in as zakharovellia.')
    assert.equal(subtitle.split('zakharovellia').length - 1, 1, 'message repeats the login')
    const card = view.doc.querySelector('.auth-user-card .auth-user-text')
    assert.equal(card.querySelector('b').textContent.trim(), 'zakharovellia')
    // The login line is dropped: it would duplicate the name above it.
    assert.equal(card.querySelector('span'), null)
    assert.equal(card.querySelector('small').textContent.trim(), 'Continue with GitHub')
  } finally {
    await view.unmount()
  }
})

test('AuthCard keeps the login line when it differs from the display name', async () => {
  const view = await renderAuthCard({
    user: { login: 'ada', name: 'Ada Lovelace', avatar_url: '', provider: 'github' },
  })
  try {
    assert.equal(
      view.doc.querySelector('.auth-card-subtitle').textContent.trim(),
      'Signed in as Ada Lovelace.',
    )
    const card = view.doc.querySelector('.auth-user-card .auth-user-text')
    assert.equal(card.querySelector('b').textContent.trim(), 'Ada Lovelace')
    assert.equal(card.querySelector('span').textContent.trim(), 'ada')
  } finally {
    await view.unmount()
  }
})

test('AuthCard subscriber message renders the same name in every locale', async () => {
  for (const [locale, expected] of [
    ['ru', 'Вы вошли как zakharovellia.'],
    ['en', 'Signed in as zakharovellia.'],
    ['zh', '您已登录为 zakharovellia。'],
  ]) {
    const view = await renderAuthCard({
      locale,
      user: { login: 'zakharovellia', name: null, avatar_url: '', provider: 'github' },
    })
    try {
      assert.equal(view.doc.querySelector('.auth-card-subtitle').textContent.trim(), expected)
      assert.equal(view.text().includes('zakharovellia ('), false, `${locale} repeats the login`)
    } finally {
      await view.unmount()
    }
  }
})

test('signedInMessage no longer takes a second login variable', () => {
  const source = readSource('../src/i18n/translations.ts')
  for (const line of source.match(/'auth\.signedInMessage': .*/g)) {
    assert.doesNotMatch(line, /\{login\}/, line)
  }
  assert.doesNotMatch(
    readSource('../src/components/AuthCard.tsx'),
    /signedInMessage',[^)]*login:/,
  )
})

function renderGeneral(locale) {
  const { load } = createLoader()
  const settings = {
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
    sounds: true,
    density: 'normal',
    conn: { finam: { ok: false, at: null }, hyperliquid: { ok: false, at: null } },
    riskToBacktest: true,
    motion: true,
    graphIndicators: [],
  }
  const { translate } = load('i18n/translations.ts')
  const stubs = {
    '@/settings/SettingsContext': {
      useSettings: () => ({ settings, update: () => {}, reset: () => {} }),
    },
    '@/api/symbols': { fetchSymbols: async () => [] },
    '@/components/ConfirmHost': { confirmDialog: async () => false, ConfirmHost: () => null },
    '@/i18n/I18nContext': {
      useI18n: () => ({
        locale,
        setLocale: () => {},
        locales: ['ru', 'en', 'zh'],
        t: (key, vars) => translate(locale, key, vars),
      }),
    },
  }
  const { GeneralSection } = load('components/settings/GeneralSection.tsx', stubs)
  return render(React.createElement(GeneralSection))
}

test('GeneralSection offers one timezone control labelled MSK', async () => {
  const view = await renderGeneral('en')
  try {
    const root = view.doc.querySelector('.general-section')
    // The duplicate "Time zone" row under Data and time is gone: the only
    // timezone control is the Chart timezone select in Display.
    assert.equal(root.querySelectorAll('.general-tz').length, 1)
    const select = root.querySelector('.general-tz')
    assert.equal(select.getAttribute('aria-label'), 'Chart timezone')
    assert.deepEqual(
      [...select.options].map((option) => option.textContent),
      ['MSK', 'UTC', 'Local'],
    )
    const segments = [...root.querySelectorAll('.seg')].map((seg) =>
      seg.getAttribute('aria-label'),
    )
    assert.equal(segments.includes('Time zone'), false, 'duplicate timezone control remains')
    // Live refresh, chart type, candle colours, density and language remain.
    assert.deepEqual(segments, [
      'Live refresh',
      'Chart type',
      'Candle colors',
      'Density',
      'Language',
    ])
  } finally {
    await view.unmount()
  }
})

test('GeneralSection section headings are not repeated inside their rows', async () => {
  const cases = [
    ['en', ['Local data', 'Density', 'Language']],
    ['ru', ['Локальные данные', 'Плотность', 'Язык']],
    ['zh', ['本地数据', '密度', '语言']],
  ]
  for (const [locale, headings] of cases) {
    const view = await renderGeneral(locale)
    try {
      const root = view.doc.querySelector('.general-section')
      const titles = [...root.querySelectorAll('.g-title')].map((node) =>
        node.textContent.trim(),
      )
      const labels = [...root.querySelectorAll('.row .t b')].map((node) =>
        node.textContent.trim(),
      )
      for (const heading of headings) {
        assert.ok(titles.includes(heading), `${locale}: missing heading ${heading}`)
        assert.equal(labels.includes(heading), false, `${locale}: row repeats ${heading}`)
      }
      // The Local data row keeps its explanation and reset button.
      const resetRow = [...root.querySelectorAll('.row')].find((row) =>
        row.querySelector('.btn.is-danger'),
      )
      assert.ok(resetRow, `${locale}: reset button row missing`)
      assert.ok(resetRow.querySelector('.t b').textContent.trim().length > 0)
    } finally {
      await view.unmount()
    }
  }
})

test('GeneralSection keeps the density and language switchers visible without their label', async () => {
  const view = await renderGeneral('en')
  try {
    const root = view.doc.querySelector('.general-section')
    const density = [...root.querySelectorAll('.seg')].find(
      (seg) => seg.getAttribute('aria-label') === 'Density',
    )
    assert.deepEqual(
      [...density.querySelectorAll('button')].map((button) => button.textContent.trim()),
      ['Normal', 'Compact'],
    )
    const language = [...root.querySelectorAll('.seg')].find(
      (seg) => seg.getAttribute('aria-label') === 'Language',
    )
    assert.deepEqual(
      [...language.querySelectorAll('button')].map((button) => button.textContent.trim()),
      ['Русский', 'English', '中文'],
    )
    // The chosen locale is shown by the pressed option, not by a duplicate label.
    const pressed = [...language.querySelectorAll('button')].filter(
      (button) => button.getAttribute('aria-pressed') === 'true',
    )
    assert.equal(pressed.length, 1)
    assert.equal(pressed[0].textContent.trim(), 'English')
  } finally {
    await view.unmount()
  }
})
