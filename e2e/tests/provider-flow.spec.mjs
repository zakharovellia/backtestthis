import { expect, test } from '@playwright/test'

// Live E2E proof of the user-observable provider flow: GitHub login, the
// quote-provider settings panel, every connection check, and the symbol
// catalog behind hyperliquid, bybit and finam.
//
// Credentials come from the environment only. Nothing here mocks a network
// call or softens an assertion: if a check or a catalog is empty on the
// target deployment, the test fails and prints what the user saw.

const CHECKS = ['finam', 't-invest', 'hyperliquid', 'bybit']
const SYMBOLS = ['hyperliquid', 'bybit', 'finam']

function credentials() {
  const user = process.env.E2E_GITHUB_USER
  const pass = process.env.E2E_GITHUB_PASS
  if (!user || !pass) {
    throw new Error(
      'E2E_GITHUB_USER and E2E_GITHUB_PASS must be set; no credential is stored in the repository.',
    )
  }
  return { user, pass }
}

const log = (line) => console.log(`[e2e] ${line}`)

// The panel appends the catalog size to its channel text, e.g.
// "REST /v1/sessions · catalog of 5,253 instruments" or
// "Public REST /v5/market/kline · no key · 0 perps". Only that suffix is a
// count: the API paths carry version digits of their own, so stripping every
// non-digit would read /v1/ + 5,253 as 15253.
const ADVERTISED = /(\d[\d,]*)\s+(?:instruments|perps)\b/i

function advertisedCount(code, channel) {
  const match = ADVERTISED.exec(channel)
  if (!match) {
    throw new Error(`${code}: panel channel "${channel}" does not advertise an instrument count`)
  }
  return Number(match[1].replace(/,/g, ''))
}

test('provider checks and symbol lists on a live deployment', async ({ page }) => {
  const { user, pass } = credentials()

  // ---------- 1. GitHub login ----------
  await test.step('GitHub login lands an authenticated session', async () => {
    await page.goto('/')
    const github = page.locator('button.provider-button[data-provider="github"]')
    await expect(github).toBeVisible()
    await Promise.all([
      page.waitForURL(/github\.com/, { timeout: 60_000 }),
      github.click(),
    ])

    await page.waitForSelector('input#login_field', { timeout: 60_000 })
    await page.fill('input#login_field', user)
    await page.fill('input#password', pass)
    await page.click('input[type=submit][name=commit], button[type=submit][name=commit]')
    await page.waitForLoadState('networkidle')

    if (page.url().includes('/login/oauth/authorize')) {
      // GitHub's consent screen renders Cancel as name=authorize value=0 and
      // Authorize as value=1, so the consent button is addressed by value.
      const authorize = page.locator('button[name="authorize"][value="1"]')
      await expect(authorize, 'GitHub OAuth consent screen is not actionable').toBeVisible()
      const screen = await page.locator('body').innerText()
      log(`GitHub consent screen: ${screen.replace(/\s+/g, ' ').slice(0, 200)}`)
      await Promise.all([
        page.waitForURL(/backtestthis/, { timeout: 60_000 }),
        authorize.click(),
      ])
    }

    if (/github\.com/.test(page.url())) {
      const blocked = (await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(0, 500)
      throw new Error(`GitHub did not return to the app; stuck at ${page.url()}. Screen: ${blocked}`)
    }

    log(`URL after callback: ${page.url()}`)
    expect(new URL(page.url()).searchParams.get('auth'), 'callback reported auth failure').not.toBe('error')

    const me = await page.evaluate(async () => {
      const response = await fetch('/api/AuthMe', { credentials: 'include' })
      return { status: response.status, body: await response.json() }
    })
    log(`GET /api/AuthMe -> ${me.status} ${JSON.stringify(me.body)}`)
    expect(me.status, `AuthMe said ${me.status}: ${JSON.stringify(me.body)}`).toBe(200)
    expect(me.body.login).toBe(user)

    await expect(page.getByText("You're signed in")).toBeVisible()
    await expect(page.getByText(`Signed in as ${user} (${user})`)).toBeVisible()
    await page.getByRole('button', { name: 'Continue to dashboard' }).click()
    await expect(page.locator('#menuBtn')).toBeVisible()
    log(`Authenticated session opened ${page.url()}`)
  })

  // ---------- 2. Provider settings panel ----------
  await test.step('open the quote-provider settings panel', async () => {
    await page.locator('#menuBtn').click()
    await page.getByRole('menuitem').filter({ hasText: 'Quote providers' }).click()
    await expect(page.locator('div.settings-sheet')).toBeVisible()
    await expect(page.locator('section.prov-sec').first(), 'provider cards never loaded').toBeVisible()
    const codes = await page
      .locator('section.prov-sec')
      .evaluateAll((cards) => cards.map((card) => card.id.replace(/^prov_/, '')))
    log(`Provider cards: ${codes.join(', ')}`)
    expect(codes.sort()).toEqual([...CHECKS].sort())
  })

  // ---------- 3. Every connection check ----------
  // A provider that needs a service token and has none shows data-pst="no-token"
  // and refuses to probe, reporting its reason instead of a result. That refusal
  // is the observable check outcome for such a card, so it is asserted exactly.
  const NO_TOKEN = 'Token not set. Enter the Trade API service key'

  for (const code of CHECKS) {
    await test.step(`connection check: ${code}`, async () => {
      const card = page.locator(`section#prov_${code}`)
      const status = card.locator('.conn-status')
      const button = card.locator('button.prov-test-btn')
      const before = await status.getAttribute('data-pst')
      await expect(button).toBeEnabled()
      await expect(page.locator('.toast-host .toast')).toHaveCount(0)

      if (before === 'no-token') {
        await button.click()
        const refusal = page.locator('.toast-host .toast', { hasText: NO_TOKEN })
        await expect(refusal, `${code} refused to probe without saying why`).toBeVisible({ timeout: 15_000 })
        const toast = (await refusal.innerText()).replace(/\s+/g, ' ').trim()
        const chip = (await status.innerText()).replace(/\s+/g, ' ').trim()
        log(`${code}: no service token on the deployment, so the panel declined to probe; chip="${chip}" toast="${toast}"`)
        await expect(status).toHaveAttribute('data-pst', 'no-token')
        return
      }

      const answered = page.waitForResponse(
        (response) =>
          response.url().includes('/api/TestProviderConnection') &&
          response.request().method() === 'POST',
        { timeout: 120_000 },
      )
      await button.click()
      const response = await answered
      const body = await response.json().catch(() => ({}))
      await expect(status).not.toHaveAttribute('data-pst', 'testing', { timeout: 120_000 })

      const state = await status.getAttribute('data-pst')
      const chip = (await status.innerText()).replace(/\s+/g, ' ').trim()
      const detail = (await card.locator('.prov-diag-row small').innerText()).replace(/\s+/g, ' ').trim()
      log(
        `${code}: POST /api/TestProviderConnection -> ${response.status()} ` +
          `${JSON.stringify({ ok: body.ok, latency_ms: body.latency_ms, summary: body.summary, error: body.error })}; ` +
          `UI state=${state} chip="${chip}" detail="${detail}"`,
      )

      expect(response.status(), `${code} check did not answer 200`).toBe(200)
      expect(state, `${code} check failed: ${detail}`).toBe('ok')
      expect(body.ok, `${code} check body was not ok: ${body.error ?? ''}`).toBe(true)
    })
  }

  // ---------- 4. Symbol lists ----------
  const routes = {}
  for (const code of CHECKS) {
    const card = page.locator(`section#prov_${code}`)
    routes[code] = {
      channel: (await card.locator('.prov-diag-row .t b').innerText()).replace(/\s+/g, ' ').trim(),
      exchanges: await card.locator('.prov-routes .badge').allInnerTexts(),
    }
    log(`${code} panel catalog: "${routes[code].channel}"; exchanges ${JSON.stringify(routes[code].exchanges)}`)
  }

  const catalog = await page.evaluate(async () => {
    const response = await fetch('/api/GetSymbols?include_inactive=true', { credentials: 'include' })
    return { status: response.status, body: await response.json() }
  })
  expect(catalog.status, `GET /api/GetSymbols said ${catalog.status}: ${JSON.stringify(catalog.body)}`).toBe(200)
  expect(
    Array.isArray(catalog.body?.symbols),
    `GET /api/GetSymbols returned no symbols array: ${JSON.stringify(catalog.body)?.slice(0, 500)}`,
  ).toBe(true)
  const listed = catalog.body.symbols
  const byExchange = listed.reduce((acc, symbol) => {
    acc[symbol.exchange] = (acc[symbol.exchange] ?? 0) + 1
    return acc
  }, {})
  log(`GET /api/GetSymbols -> ${catalog.status}; ${listed.length} symbols ${JSON.stringify(byExchange)}`)

  // Close the sheet and open the Day-mode instrument picker: the place a user
  // browses the catalog the providers feed.
  await page.keyboard.press('Escape')
  await expect(page.locator('div.settings-sheet')).toBeHidden()
  await expect(page.locator('button.inst-btn')).toBeEnabled({ timeout: 60_000 })

  const empty = []
  for (const code of SYMBOLS) {
    const exchanges = routes[code].exchanges
    const owned = exchanges.length ? listed.filter((s) => exchanges.includes(s.exchange)) : []
    const advertised = advertisedCount(code, routes[code].channel)
    // Search the picker by the exchange the provider owns; a provider with no
    // exchange of its own can only be searched by name.
    const probe = exchanges[0] ?? code.toUpperCase()

    await page.locator('button.inst-btn').click()
    const picker = page.locator('.sym-pick')
    await expect(picker).toBeVisible()
    await picker.locator('input.input').fill(probe)
    const rows = picker.locator('.sym-pick-row')
    await expect(rows.first().or(picker.locator('.sym-pick-empty'))).toBeVisible()
    const count = await rows.count()
    const names = (await rows.allInnerTexts()).map((text) => text.split('\n')[0].trim()).slice(0, 5)
    const pager = (await picker.locator('.sym-pick-range').count())
      ? (await picker.locator('.sym-pick-range').innerText()).trim()
      : 'nothing found'
    await page.keyboard.press('Escape')

    log(
      `${code}: panel "${routes[code].channel}" advertised=${advertised} (exchanges ${JSON.stringify(exchanges)}); ` +
        `catalog ${owned.length} symbols; picker "${probe}" -> ${count} rows, ${pager}, first ${JSON.stringify(names)}`,
    )
    if (advertised === 0 || owned.length === 0 || count === 0) {
      empty.push(`${code} [panel: "${routes[code].channel}", advertised=${advertised}, ` +
        `exchanges ${JSON.stringify(exchanges)}, catalog ${owned.length}, ` +
        `picker "${probe}" ${count} rows / ${pager}]`)
    }
  }

  expect(
    empty,
    `Symbol lists are empty for these providers on ${process.env.E2E_BASE_URL || 'https://backtestthis.app/'}:\n  ${empty.join('\n  ')}`,
  ).toEqual([])
})
