const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const test = require('node:test')

const source = fs.readFileSync(path.resolve(__dirname, '../src/i18n/translations.ts'), 'utf8')

function keysOf(segment) {
  return [...segment.matchAll(/^\s*'([a-zA-Z0-9_.]+)':/gm)].map((match) => match[1])
}

function localeSegment(startMarker, endMarker) {
  const start = source.indexOf(startMarker)
  const end = source.indexOf(endMarker)
  assert.ok(start >= 0 && end > start, `markers not found: ${startMarker}`)
  return source.slice(start, end)
}

const ru = keysOf(localeSegment('const ru = {', 'const en:'))
const en = keysOf(localeSegment('const en:', 'const zh:'))
const zh = keysOf(localeSegment('const zh:', 'export const translations'))

test('all locales define the same translation keys', () => {
  assert.ok(ru.length > 700, `unexpectedly few keys: ${ru.length}`)
  assert.deepEqual([...en].sort(), [...ru].sort())
  assert.deepEqual([...zh].sort(), [...ru].sort())
})

test('no locale defines a duplicate key', () => {
  for (const [name, keys] of Object.entries({ ru, en, zh })) {
    assert.equal(new Set(keys).size, keys.length, `duplicate keys in ${name}`)
  }
})
