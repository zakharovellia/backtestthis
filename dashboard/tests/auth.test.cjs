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

const { buildAuthLoginUrl, safeRedirectPath } = loadTs('../src/utils/auth.ts')
const { detectLocale, translate, translations, locales } = loadTs('../src/i18n/translations.ts')

test('buildAuthLoginUrl includes provider and safe redirect', () => {
  assert.equal(
    buildAuthLoginUrl('x', '/dashboard#live', 'https://api.example.com/'),
    'https://api.example.com/api/AuthLogin?provider=x&redirect=%2Fdashboard%23live',
  )
  assert.equal(
    buildAuthLoginUrl('google', '/dashboard', ''),
    '/api/AuthLogin?provider=google&redirect=%2Fdashboard',
  )
})

test('safeRedirectPath rejects absolute and protocol-relative targets', () => {
  assert.equal(safeRedirectPath('/dashboard'), '/dashboard')
  assert.equal(safeRedirectPath('/dashboard?tab=live'), '/dashboard?tab=live')
  assert.equal(safeRedirectPath('//evil.example'), '/')
  assert.equal(safeRedirectPath('https://evil.example'), '/')
  assert.equal(safeRedirectPath('/dashboard\\evil'), '/')
  assert.equal(safeRedirectPath('/\t/evil.example'), '/')
  assert.equal(safeRedirectPath('/dashboard\nLocation: evil'), '/')
})

test('detectLocale uses saved choice, browser language and russian fallback', () => {
  assert.equal(detectLocale('en', 'ru-RU'), 'en')
  assert.equal(detectLocale(null, 'de-DE'), 'ru')
  assert.equal(detectLocale(null, 'zh-CN'), 'zh')
  assert.equal(detectLocale(null, 'fr-FR'), 'ru')
  assert.deepEqual(locales, ['ru', 'en', 'zh'])
  assert.equal(detectLocale('xx', 'en-US'), 'en')
})

test('translate resolves keys and interpolates variables', () => {
  assert.equal(translate('en', 'auth.provider.x'), 'Continue with X')
  assert.equal(translate('ru', 'auth.version', { version: '1.2.3' }), 'Версия 1.2.3')
  assert.equal(
    translate('en', 'auth.signedInMessage', { name: 'Ada' }),
    'Signed in as Ada.',
  )
  // The message takes a single name; a separate login variable is gone.
  assert.equal(
    translate('en', 'auth.signedInMessage', { name: 'Ada', login: 'ada' }),
    'Signed in as Ada.',
  )
  assert.equal(translate('ru', 'missing.key'), 'missing.key')
  assert.equal(translate('ru', 'toString'), 'toString')
  assert.equal(translate('en', 'constructor', { a: 1 }), 'constructor')
})

test('every locale contains every russian translation key', () => {
  const keys = Object.keys(translations.ru)
  for (const locale of locales) {
    const localeTranslations = translations[locale]
    assert.ok(localeTranslations, `missing locale ${locale}`)
    assert.equal(Object.keys(localeTranslations).length, keys.length)
    for (const key of keys) {
      assert.ok(localeTranslations[key], `${locale} missing ${key}`)
      assert.ok(localeTranslations[key].trim().length > 0, `${locale} has empty ${key}`)
    }
  }
})
