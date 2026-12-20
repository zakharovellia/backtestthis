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

const {
  AUTH_ROLES,
  canUseLive,
  isAdminUser,
  isAuthRole,
  isResearcher,
  roleOf,
} = loadTs('../src/types/auth.ts')
const { modesForRole } = loadTs('../src/utils/modes.ts')
const { visibleSettingsSections } = loadTs('../src/settings/settings.ts')

test('only admin, trader and researcher are valid roles', () => {
  assert.deepEqual(AUTH_ROLES, ['admin', 'trader', 'researcher'])
  assert.equal(isAuthRole('admin'), true)
  assert.equal(isAuthRole('trader'), true)
  assert.equal(isAuthRole('researcher'), true)
  assert.equal(isAuthRole('owner'), false)
  assert.equal(isAuthRole(undefined), false)
})

test('admin role unlocks the admin surface', () => {
  assert.equal(isAdminUser({ login: 'boss', name: 'Boss', avatar_url: '', role: 'admin' }), true)
  assert.equal(isAdminUser({ login: 'octo', name: 'Octo', avatar_url: '', role: 'trader' }), false)
  assert.equal(
    isAdminUser({ login: 'sci', name: 'Sci', avatar_url: '', role: 'researcher' }),
    false,
  )
})

test('missing or unknown role falls back to researcher', () => {
  assert.equal(roleOf(null), 'researcher')
  assert.equal(roleOf({ login: 'octo', name: 'Octo', avatar_url: '' }), 'researcher')
  assert.equal(roleOf({ login: 'octo', name: 'Octo', avatar_url: '', role: 'root' }), 'researcher')
  assert.equal(isAdminUser(null), false)
})

test('isResearcher and canUseLive follow the role', () => {
  const admin = { login: 'boss', name: 'Boss', avatar_url: '', role: 'admin' }
  const trader = { login: 'octo', name: 'Octo', avatar_url: '', role: 'trader' }
  const researcher = { login: 'sci', name: 'Sci', avatar_url: '', role: 'researcher' }
  assert.equal(isResearcher(admin), false)
  assert.equal(isResearcher(trader), false)
  assert.equal(isResearcher(researcher), true)
  assert.equal(canUseLive(admin), true)
  assert.equal(canUseLive(trader), true)
  assert.equal(canUseLive(researcher), false)
  assert.equal(canUseLive(null), false)
})

test('modesForRole hides live mode only for researcher', () => {
  assert.deepEqual(modesForRole('researcher'), ['day', 'backtest'])
  assert.deepEqual(modesForRole('trader'), ['day', 'backtest', 'live'])
  assert.deepEqual(modesForRole('admin'), ['day', 'backtest', 'live'])
})

test('visibleSettingsSections keeps admin sections for admin only', () => {
  assert.deepEqual(visibleSettingsSections('admin'), [
    'providers',
    'schedule',
    'users',
    'exchange',
    'account',
    'general',
  ])
  for (const role of ['trader', 'researcher']) {
    const sections = visibleSettingsSections(role)
    assert.deepEqual(sections, ['exchange', 'account', 'general'])
    for (const adminOnly of ['providers', 'schedule', 'users']) {
      assert.equal(sections.includes(adminOnly), false)
    }
  }
})

test('the DLQ section is gone from every role', () => {
  for (const role of ['admin', 'trader', 'researcher']) {
    assert.equal(
      visibleSettingsSections(role).includes('dlq'),
      false,
      `${role} must not get a DLQ section`,
    )
  }
})
