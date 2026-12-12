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

const notes = loadTs('../src/modes/day/notesData.ts')

function note(id, noteDate, author, tags, createdAt) {
  return {
    id,
    note_date: noteDate,
    symbol: 'SBER',
    author,
    note_text: id,
    tags,
    created_at: createdAt,
    updated_at: createdAt,
  }
}

const list = [
  note('a', '2026-11-09', 'ann', ['Тренд'], '2026-11-09T10:00:00Z'),
  note('b', '2026-11-10', 'bob', ['Гэп', 'Свой'], '2026-11-10T09:00:00Z'),
  note('c', '2026-11-10', 'ann', [], '2026-11-10T12:00:00Z'),
]

test('notes are sorted by session date and creation time, newest first', () => {
  assert.deepEqual(notes.sortNotes(list).map((item) => item.id), ['c', 'b', 'a'])
})

test('journal filters combine author and tag', () => {
  assert.deepEqual(notes.filterNotes(list, { author: 'ann', tag: '' }).map((item) => item.id), ['a', 'c'])
  assert.deepEqual(notes.filterNotes(list, { author: '', tag: 'Гэп' }).map((item) => item.id), ['b'])
  assert.deepEqual(notes.filterNotes(list, { author: 'ann', tag: 'Гэп' }), [])
  assert.deepEqual(notes.noteAuthors(list), ['ann', 'bob'])
  assert.deepEqual(notes.noteDateSet(list), new Set(['2026-11-09', '2026-11-10']))
})

test('tag options keep presets first and add custom tags once', () => {
  const options = notes.tagOptions(list, ['Мой'])
  assert.deepEqual(options.slice(0, notes.TAG_PRESETS.length), [...notes.TAG_PRESETS])
  assert.deepEqual(options.slice(notes.TAG_PRESETS.length), ['Свой', 'Мой'])
})

test('tags respect the API limits', () => {
  assert.deepEqual(notes.toggleTag(['a'], 'a'), [])
  assert.deepEqual(notes.toggleTag(['a'], 'b'), ['a', 'b'])
  const full = Array.from({ length: notes.MAX_TAGS }, (_, index) => `t${index}`)
  assert.equal(notes.toggleTag(full, 'extra'), full)
  assert.equal(notes.addTag(full, 'extra'), full)
  assert.deepEqual(notes.addTag([], '  пробой   уровня  '), ['пробой уровня'])
  assert.deepEqual(notes.addTag(['x'], 'x'), ['x'])
  assert.deepEqual(notes.addTag([], '   '), [])
  assert.equal(notes.normalizeTag('я'.repeat(100)).length, notes.MAX_TAG_LENGTH)
})
