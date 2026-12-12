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

const { LEGACY_STORAGE_KEYS, migrateLegacyStorage } = loadTs('../src/utils/storageMigration.ts')

function fakeStorage(entries = {}) {
  const map = new Map(Object.entries(entries))
  return {
    map,
    getItem(key) {
      return map.has(key) ? map.get(key) : null
    },
    setItem(key, value) {
      map.set(key, String(value))
    },
    removeItem(key) {
      map.delete(key)
    },
  }
}

test('legacy th.* keys are copied to bt.* and removed', () => {
  const storage = fakeStorage({
    'th.settings': '{"chartStyle":"candles"}',
    'th.locale': 'ru',
    'unrelated.key': 'keep',
  })
  migrateLegacyStorage(storage)
  assert.equal(storage.getItem('bt.settings'), '{"chartStyle":"candles"}')
  assert.equal(storage.getItem('bt.locale'), 'ru')
  assert.equal(storage.getItem('th.settings'), null)
  assert.equal(storage.getItem('th.locale'), null)
  assert.equal(storage.getItem('unrelated.key'), 'keep')
  assert.equal(storage.map.size, 3)
})

test('existing bt.* value is not overwritten, legacy key still removed', () => {
  const storage = fakeStorage({
    'th.locale': 'ru',
    'bt.locale': 'en',
  })
  migrateLegacyStorage(storage)
  assert.equal(storage.getItem('bt.locale'), 'en')
  assert.equal(storage.getItem('th.locale'), null)
})

test('no legacy keys is a no-op', () => {
  const storage = fakeStorage({ 'bt.settings': 'x', other: 'y' })
  migrateLegacyStorage(storage)
  assert.equal(storage.map.size, 2)
  assert.equal(storage.getItem('bt.settings'), 'x')
  assert.equal(storage.getItem('other'), 'y')
})

test('null storage does not throw', () => {
  assert.doesNotThrow(() => migrateLegacyStorage(null))
})

test('storage that throws does not break startup', () => {
  const throwing = {
    getItem() {
      throw new Error('SecurityError')
    },
    setItem() {
      throw new Error('QuotaExceededError')
    },
    removeItem() {
      throw new Error('SecurityError')
    },
  }
  assert.doesNotThrow(() => migrateLegacyStorage(throwing))
})

test('importing the module migrates the ambient localStorage', () => {
  const storage = fakeStorage({ 'th.locale': 'ru', 'th.bt.side': '1' })
  global.localStorage = storage
  try {
    loadTs('../src/utils/storageMigration.ts')
    assert.equal(storage.getItem('bt.locale'), 'ru')
    assert.equal(storage.getItem('bt.side'), '1')
    assert.equal(storage.getItem('th.locale'), null)
  } finally {
    delete global.localStorage
  }
})

test('legacy key map covers the renamed machine tokens', () => {
  assert.deepEqual(LEGACY_STORAGE_KEYS, {
    'th.settings': 'bt.settings',
    'th.locale': 'bt.locale',
    'th.drawings': 'bt.drawings',
    'th.day.noteStore': 'bt.day.noteStore',
    'th.bt.side': 'bt.side',
  })
})
