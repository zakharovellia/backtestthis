const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const test = require('node:test')
const { createLoader } = require('./support/tsx.cjs')
const { createBackend, renderSchedule } = require('./support/renderSection.cjs')

const { load } = createLoader()

function readSource(relativePath) {
  return fs.readFileSync(path.resolve(__dirname, '../src', relativePath), 'utf8')
}

test('the background-jobs section is admin-only in the settings navigation', () => {
  const settings = load('settings/settings.ts')
  assert.equal(settings.visibleSettingsSections('admin').includes('schedule'), true)
  for (const role of ['trader', 'researcher']) {
    assert.equal(
      settings.visibleSettingsSections(role).includes('schedule'),
      false,
      `${role} must not see the schedule section`,
    )
  }
})

test('the topbar hides the admin job entry for every non-admin role', () => {
  const menu = readSource('components/TopbarMenu.tsx')
  // Every admin-only entry is behind `admin`, and `admin` is `isAdminUser(user)`.
  const gated = [...menu.matchAll(/\{admin \? \(\n\s*<button[\s\S]*?<span>\{t\('(menu\.[a-zA-Z]+)'\)\}<\/span>/g)]
  const hidden = gated.map((match) => match[1])
  assert.ok(hidden.length >= 3, `expected every admin entry gated, got ${hidden.join(', ')}`)
  for (const key of ['menu.providers', 'menu.schedule', 'menu.users']) {
    assert.ok(hidden.includes(key), `${key} is not gated behind admin`)
  }
  assert.equal(hidden.includes('menu.dlq'), false, 'the DLQ entry is gone from the topbar')
  assert.match(menu, /const admin = isAdminUser\(user\)/)
})

test('the settings modal falls back to a visible section for a non-admin', () => {
  const modal = readSource('settings/SettingsModal.tsx')
  assert.match(modal, /visibleSettingsSections\(roleOf\(user\)\)/)
  assert.match(
    modal,
    /const activeSection: SettingsSectionId = visibleIds\.includes\(section\)\s*\?\s*section\s*:\s*'general'/,
  )
  // Only a visible section renders; the schedule view cannot be reached by
  // passing the id directly.
  assert.match(modal, /SECTIONS\.filter\(\(item\) => visibleIds\.includes\(item\.id\)\)/)
  assert.match(modal, /activeSection === 'schedule' \? <ScheduleSection \/> : null/)
})

test('the schedule view renders the forbidden notice instead of the job list for a non-admin', async () => {
  for (const role of ['trader', 'researcher']) {
    const backend = createBackend({
      jobs: [],
      systemJobs: [
        {
          id: 'job-1',
          name: 'Загрузка котировок с Bybit',
          jobType: 'quotes.bybit',
          params: {},
          scheduleKind: 'interval',
          intervalSeconds: 3600,
          timezone: 'UTC',
          enabled: true,
          isSystem: true,
          overlapPolicy: 'forbid',
          misfirePolicy: 'run_once',
          timeoutSeconds: 3600,
          maxAttempts: 3,
          nextRunAt: null,
          lastRunAt: null,
          lastRun: null,
        },
      ],
      types: [],
      providers: [],
      runs: {},
    })
    const view = await renderSchedule({
      backend,
      user: { login: role, name: role, avatar_url: '', role },
    })
    try {
      const text = view.text()
      assert.match(text, /Administrators only/)
      assert.doesNotMatch(text, /Загрузка котировок с Bybit/)
      assert.doesNotMatch(text, /New job/)
      assert.equal(view.doc.querySelectorAll('input[type="checkbox"]').length, 0)
      // Nothing that mutates or reads the scheduler is reachable.
      assert.equal(
        backend.state.requests.some((item) => item.call !== 'fetchProviderSettings'),
        false,
      )
    } finally {
      await view.unmount()
    }
  }
})

test('an admin reaches the same view with the full controls', async () => {
  const backend = createBackend({ jobs: [], systemJobs: [], types: [], providers: [], runs: {} })
  const view = await renderSchedule({
    backend,
    user: { login: 'root', name: 'Root', avatar_url: '', role: 'admin' },
  })
  try {
    assert.doesNotMatch(view.text(), /Administrators only/)
    assert.ok(
      backend.state.requests.some((item) => item.call === 'fetchJobs'),
      'an admin view must ask the API for jobs',
    )
    assert.equal(
      backend.state.requests.some((item) => item.call === 'fetchJobTypes'),
      true,
    )
  } finally {
    await view.unmount()
  }
})

test('an unknown or missing role is treated as a non-admin', async () => {
  const backend = createBackend({ jobs: [], systemJobs: [], types: [], providers: [], runs: {} })
  const view = await renderSchedule({
    backend,
    user: { login: 'ghost', name: 'Ghost', avatar_url: '', role: 'root' },
  })
  try {
    assert.match(view.text(), /Administrators only/)
    assert.equal(backend.state.requests.some((item) => item.call === 'fetchJobs'), false)
  } finally {
    await view.unmount()
  }
})
