// Regression checks for the audit's UI defects that live in the stylesheet and
// in the translated strings rather than in a pure function: the live timestamp
// suffix, the settings badge spacing, the strategy-bank retry gap and the
// phone-width Day toolbar.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const Module = require('node:module')
const test = require('node:test')
const ts = require('typescript')

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, relativePath), 'utf8')
}

function loadTs(relativePath) {
  const filename = path.resolve(__dirname, relativePath)
  const compiled = ts.transpileModule(fs.readFileSync(filename, 'utf8'), {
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

const { translations, locales, translate } = loadTs('../src/i18n/translations.ts')
const { formatUtcTime } = loadTs('../src/modes/backtest/backtestFormat.ts')

/** Body of a rule whose selector list contains `selector` (last match wins). */
function ruleBody(css, selector, { first = false } = {}) {
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const blocks = [...stripped.matchAll(/([^{}]*)\{([^{}]*)\}/g)]
  const found = blocks.filter((match) =>
    match[1]
      .split(',')
      .map((part) => part.trim())
      .includes(selector),
  )
  if (!found.length) return null
  return first ? found[0][2] : found[found.length - 1][2]
}

function mediaBlock(css, query) {
  const start = css.indexOf(query)
  assert.ok(start >= 0, `missing media query ${query}`)
  let depth = 0
  for (let index = css.indexOf('{', start); index < css.length; index += 1) {
    if (css[index] === '{') depth += 1
    if (css[index] === '}') {
      depth -= 1
      if (depth === 0) return css.slice(start, index + 1)
    }
  }
  throw new Error(`unterminated media query ${query}`)
}

test('live.updated carries no timezone suffix: the formatted time already ends with Z', () => {
  const formatted = formatUtcTime('2026-03-11T13:32:00Z', 'en')
  assert.match(formatted, /Z$/)
  for (const locale of locales) {
    const template = translations[locale]['live.updated']
    assert.doesNotMatch(template, /UTC/, `${locale}: ${template}`)
    const rendered = translate(locale, 'live.updated', { time: formatted })
    assert.equal(rendered.includes('Z UTC'), false, `${locale}: ${rendered}`)
    assert.equal(rendered.split('Z').length - 1, 1, `${locale}: ${rendered}`)
  }
  assert.equal(translate('en', 'live.updated', { time: formatted }), `Updated ${formatted}`)
})

test('set.gen.tz.exchange is a bare MSK label in every locale', () => {
  for (const locale of locales) {
    assert.equal(translations[locale]['set.gen.tz.exchange'], 'MSK', locale)
  }
  const source = readSource('../src/components/settings/GeneralSection.tsx')
  assert.match(source, /\{ value: 'msk', label: tr\('set\.gen\.tz\.exchange'\) \}/)
})

test('a badge inside a settings label is spaced off the text', () => {
  const css = readSource('../src/styles/settings-sections.css')
  const body = ruleBody(css, '.settings .t b .badge')
  assert.ok(body, 'missing .settings .t b .badge rule')
  assert.match(body, /margin-left:\s*6px/)
  assert.match(body, /vertical-align:\s*middle/)
  // The token row that exposed the defect keeps label and badge in one <b>.
  const section = readSource('../src/components/settings/QuoteProvidersSection.tsx')
  assert.match(section, /<b>\s*\{t\('set\.pr\.token'\)\}/)
})

test('the strategy bank retry button is spaced off its message', () => {
  const css = readSource('../src/modes/backtest/backtest.css')
  const body = ruleBody(css, '.bt-empty-row .btn')
  assert.ok(body, 'missing .bt-empty-row .btn rule')
  assert.match(body, /margin-left:\s*8px/)
  const bank = readSource('../src/modes/backtest/StrategyBank.tsx')
  assert.match(bank, /className="bt-empty-row"[\s\S]*?<button type="button" className="btn sm"/)
})

test('the phone-width Day toolbar wraps instead of clipping its controls', () => {
  const css = readSource('../src/modes/day/day.css')
  const phone = mediaBlock(css, '@media (max-width: 700px)')
  const toolbar = ruleBody(phone, '.day-toolbar')
  assert.ok(toolbar, 'missing phone-width .day-toolbar rule')
  assert.match(toolbar, /flex-wrap:\s*wrap/)
  assert.match(toolbar, /overflow:\s*visible/)
  assert.doesNotMatch(toolbar, /overflow-x:\s*auto/)

  const date = ruleBody(phone, '.day-toolbar .sess-date')
  assert.ok(date, 'missing phone-width .day-toolbar .sess-date rule')
  assert.match(date, /min-width:\s*0/)
  assert.match(date, /max-width:\s*100%/)

  // The wide layout is untouched: the toolbar still holds one row.
  const wide = ruleBody(css, '.day-toolbar', { first: true })
  assert.match(wide, /display:\s*flex/)
  assert.doesNotMatch(wide, /flex-wrap/)
})
