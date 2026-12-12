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

const { readStoredString, writeStoredString } = loadTs('../src/utils/localStorage.ts')

function fakeStorage(entries = {}) {
  const map = new Map(Object.entries(entries))
  return {
    getItem: (key) => (map.has(key) ? map.get(key) : null),
    setItem: (key, value) => map.set(key, value),
    removeItem: (key) => map.delete(key),
  }
}

test('readStoredString returns stored value', () => {
  globalThis.localStorage = fakeStorage({ 'bt.symbol': 'SBER' })
  try {
    assert.equal(readStoredString('bt.symbol'), 'SBER')
    assert.equal(readStoredString('bt.missing'), '')
  } finally {
    delete globalThis.localStorage
  }
})

test('writeStoredString persists and readStoredString round-trips', () => {
  globalThis.localStorage = fakeStorage()
  try {
    writeStoredString('bt.day.symbol', 'GAZP')
    assert.equal(readStoredString('bt.day.symbol'), 'GAZP')
    writeStoredString('bt.day.symbol', '')
    assert.equal(readStoredString('bt.day.symbol'), '')
  } finally {
    delete globalThis.localStorage
  }
})

test('helpers tolerate missing and broken storage', () => {
  delete globalThis.localStorage
  assert.equal(readStoredString('bt.symbol'), '')
  assert.doesNotThrow(() => writeStoredString('bt.symbol', 'SBER'))

  globalThis.localStorage = {
    getItem: () => {
      throw new Error('denied')
    },
    setItem: () => {
      throw new Error('denied')
    },
  }
  try {
    assert.equal(readStoredString('bt.symbol'), '')
    assert.doesNotThrow(() => writeStoredString('bt.symbol', 'SBER'))
  } finally {
    delete globalThis.localStorage
  }
})
