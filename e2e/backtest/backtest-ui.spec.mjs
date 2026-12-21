// Drives the backtest tab in a real browser against an in-memory API. Every
// screen and every action button is clicked, so a broken handler or a detached
// overlay fails the suite instead of shipping.

import { test as base, expect } from '@playwright/test'
import { createMockState, installMockApi } from './mock-api.mjs'

const test = base.extend({
  errors: async ({ page }, use) => {
    const errors = []
    page.on('pageerror', (error) => errors.push(`pageerror: ${error.message}`))
    page.on('console', (message) => {
      if (message.type() === 'error') errors.push(`console: ${message.text()}`)
    })
    await use(errors)
  },
})

async function boot(page, state = createMockState()) {
  await installMockApi(page, state)
  await page.goto('/dashboard#backtest')
  await expect(page.locator('.bt-bank')).toBeVisible()
  await expect(page.locator('.bt-bank-table tbody tr')).toHaveCount(5)
  return state
}

function hasRequest(state, path, method = 'GET') {
  return state.requests.some((entry) => entry.path === path && entry.method === method)
}

async function selectStrategy(page, name = 'Пробой канала') {
  await ensureRail(page)
  await page.locator('.bt-rail .bt-pick').first().click()
  await page.locator('.bt-picker .bt-picker-search input').fill(name)
  await page.locator('.bt-picker-row', { hasText: name }).first().click()
  await expect(page.locator('.bt-rail .bt-pick').first()).toContainText(name)
  await expect(page.locator('.bt-rail select').first()).not.toHaveValue('')
}

async function openRun(page, text) {
  await ensureRail(page)
  const item = page.locator('.bt-run-item', { hasText: text }).first().locator('.bt-run-open')
  await item.scrollIntoViewIfNeeded()
  await item.click()
}

async function backToBank(page) {
  await page.locator('.bt-crumbs').getByRole('button', { name: 'Банк стратегий' }).click()
  await expect(page.locator('.bt-bank')).toBeVisible()
}

async function ensureRail(page) {
  const rail = page.locator('.bt-rail')
  if (!(await rail.isVisible())) {
    await page.locator('.bt-crumbs button.bt-rail-toggle').click()
    await expect(rail).toBeVisible()
  }
}

async function hideRail(page) {
  const hide = page.locator('.bt-rail-head .bt-rail-hide')
  if (await hide.isVisible()) {
    await hide.click()
    await expect(page.locator('.bt-rail')).toBeHidden()
  }
}

test('strategy bank: tabs, search, author filter, recalc, details modal, share and delete', async ({
  page,
  errors,
}) => {
  const state = await boot(page)

  await page.locator('.bt-tab', { hasText: 'Мои стратегии' }).click()
  await expect(page.locator('.bt-bank-table tbody tr')).toHaveCount(4)
  await expect(page.locator('.bt-bank-table')).toContainText('Трендовая волна')

  await page.locator('.bt-tab', { hasText: 'Публичные' }).click()
  await expect(page.locator('.bt-bank-table tbody tr')).toHaveCount(5)

  const search = page.locator('.bt-search input')
  await search.fill('канала')
  await expect(page.locator('.bt-bank-table tbody tr')).toHaveCount(1)
  await expect(page.locator('.bt-bank-table')).toContainText('Пробой канала')
  await search.fill('')

  const author = page.locator('.bt-select')
  await expect(author.locator('option')).toHaveCount(4)
  await author.selectOption('ivan')
  await expect(page.locator('.bt-bank-table tbody tr')).toHaveCount(1)
  await expect(page.locator('.bt-bank-table')).toContainText('Momentum Pullback')
  await author.selectOption('all')

  // Row-level recalculate puts the strategy into the launch rail.
  await page
    .locator('.bt-bank-table tbody tr', { hasText: 'Range Fade' })
    .locator('.bt-recalc')
    .click()
  await expect(page.locator('.toast', { hasText: 'Range Fade' })).toBeVisible()
  await ensureRail(page)
  await expect(page.locator('.bt-rail .bt-pick').first()).toContainText('Range Fade')
  await hideRail(page)

  // Details dialog: every control in it.
  await page.locator('.bt-name', { hasText: 'Пробой канала' }).click()
  const modal = page.locator('.sd-modal')
  await expect(modal).toBeVisible()
  await expect(modal).toContainText('Описание автора')
  await expect(modal).toContainText('a1b2c3d4e5f6')
  await expect(modal).toContainText('Channel breakout strategy')
  await expect(modal.locator('.sd-versions li')).toHaveCount(2)

  await modal.locator('.ns-foot .btn', { hasText: 'Ссылка' }).click()
  await expect(page.locator('.toast', { hasText: 'Ссылка на стратегию скопирована' })).toBeVisible()

  const share = modal.locator('.bt-mine-share-toggle input')
  await expect(share).toBeChecked()
  await modal.locator('.bt-mine-share-toggle').click()
  await expect(share).not.toBeChecked()
  expect(hasRequest(state, '/api/UpdateStrategy', 'PUT')).toBe(true)
  await expect(modal).toContainText('Приватная')

  await modal.locator('.ns-foot .btn', { hasText: 'Пересчитать' }).click()
  await expect(modal).toBeHidden()
  await ensureRail(page)
  await expect(page.locator('.bt-rail .bt-pick').first()).toContainText('Пробой канала')
  await hideRail(page)
  // The strategy is private now, so the public tab no longer lists it.
  await expect(page.locator('.bt-bank-table')).not.toContainText('Пробой канала')

  // Delete with confirm cancel and confirm accept. The details dialog closes
  // as the confirm sheet opens.
  await page.locator('.bt-tab', { hasText: 'Мои стратегии' }).click()
  await page.locator('.bt-name', { hasText: 'Пробой канала' }).click()
  await expect(modal).toBeVisible()
  await modal.locator('.ns-foot .btn', { hasText: 'Удалить' }).click()
  const confirm = page.locator('.alert-sheet')
  await expect(confirm).toBeVisible()
  await confirm.locator('.btn', { hasText: 'Отмена' }).click()
  await expect(confirm).toBeHidden()
  await expect(page.locator('.bt-bank-table')).toContainText('Пробой канала')
  await page.locator('.bt-name', { hasText: 'Пробой канала' }).click()
  await expect(modal).toBeVisible()
  await modal.locator('.ns-foot .btn', { hasText: 'Удалить' }).click()
  await expect(confirm).toBeVisible()
  await confirm.locator('.btn', { hasText: 'Удалить' }).click()
  await expect(confirm).toBeHidden()
  await expect(page.locator('.bt-bank-table')).not.toContainText('Пробой канала')
  expect(hasRequest(state, '/api/DeleteStrategy', 'POST')).toBe(true)

  // Close icon and Escape on the add dialog.
  await page.locator('.bt-add').click()
  await expect(page.locator('.ns-modal')).toBeVisible()
  await page.locator('.ns-modal .bt-modal-head .btn.plain.icon').click()
  await expect(page.locator('.ns-modal')).toBeHidden()
  await page.locator('.bt-add').click()
  await page.keyboard.press('Escape')
  await expect(page.locator('.ns-modal')).toBeHidden()

  expect(errors).toEqual([])
})

test('new strategy modal: validation, cancel, failure, retry, done and save', async ({ page, errors }) => {
  const state = await boot(page)
  await page.locator('.bt-add').click()
  const modal = page.locator('.ns-modal')
  await expect(modal).toBeVisible()

  const textarea = modal.locator('#ns-idea')
  const name = modal.locator('#ns-name')
  const submit = modal.locator('.ns-foot .btn.primary')
  await expect(submit).toBeDisabled()
  await textarea.fill('short')
  await expect(submit).toBeDisabled()
  await textarea.fill('Покупаю пробой канала на часовике с подтверждением объёма')
  await expect(submit).toBeEnabled()
  await name.fill('Мой пробой')
  await modal.locator('.ns-share').click()
  await expect(modal.locator('.ns-share input')).toBeChecked()

  // Cancel while the pipeline runs.
  await submit.click()
  await expect(modal).toContainText('Конвейер собирает стратегию')
  await modal.locator('.ns-foot .btn', { hasText: 'Отмена' }).click()
  await expect(modal.locator('#ns-idea')).toBeVisible()
  expect(hasRequest(state, '/api/CancelStrategyGeneration', 'POST')).toBe(true)

  // Failure phase and its back button.
  await modal.locator('#ns-idea').fill('fail please build this strategy now')
  await modal.locator('.ns-foot .btn.primary').click()
  await expect(modal.locator('.ns-error')).toContainText('Конвейер отказался собирать стратегию')
  await modal.locator('.ns-foot .btn', { hasText: 'Вернуться' }).click()
  await expect(modal.locator('#ns-idea')).toBeVisible()

  // Successful draft and save.
  await modal.locator('#ns-idea').fill('Покупаю пробой канала на часовике с подтверждением объёма')
  await modal.locator('.ns-foot .btn.primary').click()
  await expect(modal.locator('.ns-done')).toBeVisible({ timeout: 10_000 })
  await expect(modal).toContainText('Сгенерированная стратегия')
  await expect(modal).toContainText('Period')
  await expect(modal).toContainText('ema')
  await modal.locator('.ns-foot .btn.primary').click()
  await expect(modal).toBeHidden()
  expect(hasRequest(state, '/api/CreateStrategy', 'POST')).toBe(true)
  await expect(page.locator('.bt-tab', { hasText: 'Мои стратегии' })).toHaveClass(/is-active/)
  await expect(page.locator('.bt-bank-table')).toContainText('Мой пробой')

  expect(errors).toEqual([])
})

test('launch rail: pickers, templates, presets, capital, params, history and hide toggle', async ({
  page,
  errors,
}) => {
  const state = await boot(page)
  await ensureRail(page)
  await expect(page.locator('.bt-run')).toBeDisabled()
  await expect(page.locator('.bt-api-note')).toContainText('Выберите версию стратегии')

  // Strategy picker with search.
  await page.locator('.bt-rail .bt-pick').first().click()
  await expect(page.locator('.bt-picker')).toBeVisible()
  const pickSearch = page.locator('.bt-picker .bt-picker-search input')
  await pickSearch.fill('волна')
  await expect(page.locator('.bt-picker-row')).toHaveCount(1)
  await pickSearch.fill('')
  await page.locator('.bt-picker-row', { hasText: 'Пробой канала' }).click()
  await expect(page.locator('.bt-rail select').first()).toContainText('активная')

  // Version select switch.
  const versionSelect = page.locator('.bt-rail select').first()
  const options = await versionSelect.locator('option').allTextContents()
  expect(options.length).toBe(2)
  await versionSelect.selectOption({ index: 1 })
  await expect(page.locator('.bt-rail .bt-pick').first()).toContainText('Пробой канала')

  // Instrument modes, template chips, templates modal.
  const blocks = page.locator('.bt-rail .bt-rail-block')
  await blocks.nth(1).locator('.segmented button', { hasText: 'Шаблон' }).click()
  const templateSelect = blocks.nth(1).locator('select')
  await templateSelect.selectOption('tpl1')
  await expect(blocks.nth(1).locator('.bt-template-chips .bt-chip')).toHaveCount(3)
  await templateSelect.selectOption('tpl3')
  await expect(blocks.nth(1)).toContainText('В шаблоне нет инструментов')
  await page.locator('.bt-rail .bt-link', { hasText: 'Управлять шаблонами' }).click()
  await expect(page.locator('.tpl')).toBeVisible()
  await page.locator('.tpl-head .btn').click()
  await expect(page.locator('.tpl')).toBeHidden()
  await templateSelect.selectOption('tpl2')
  await expect(blocks.nth(1).locator('.bt-template-chips .bt-chip')).toHaveCount(2)
  await blocks.nth(1).locator('.segmented button', { hasText: 'Один' }).click()

  // Symbol picker, including the inactive symbol toggle.
  await blocks.nth(1).locator('.bt-pick').click()
  const symbolSearch = page.locator('.bt-picker .sym-pick-search input')
  await symbolSearch.fill('GAZP')
  await expect(page.locator('.sym-pick-row')).toHaveCount(1)
  await page.locator('.sym-pick-row').click()
  await expect(blocks.nth(1).locator('.bt-pick')).toContainText('GAZP')
  await blocks.nth(1).locator('.bt-inactive-toggle input').check()
  await blocks.nth(1).locator('.bt-pick').click()
  await page.locator('.bt-picker .sym-pick-search input').fill('OLD')
  await expect(page.locator('.sym-pick-row')).toHaveCount(1)
  await page.locator('.sym-pick-row').click()
  await expect(blocks.nth(1).locator('.bt-pick')).toContainText('OLD')

  // Period presets and dates.
  const periodBlock = blocks.nth(2)
  const dates = periodBlock.locator('.bt-dates input')
  await periodBlock.locator('.segmented button', { hasText: '1М' }).click()
  const monthFrom = await dates.nth(0).inputValue()
  await periodBlock.locator('.segmented button', { hasText: '3М' }).click()
  expect(await dates.nth(0).inputValue()).not.toBe(monthFrom)
  await periodBlock.locator('.segmented button', { hasText: 'Всё' }).click()
  await expect(dates.nth(0)).toHaveValue('2000-01-01')
  await periodBlock.locator('.segmented button', { hasText: '6М' }).click()
  await dates.nth(0).fill('2026-01-05')
  await dates.nth(1).fill('2026-06-05')

  // Capital fields.
  const accountInputs = page.locator('.bt-account input')
  await accountInputs.nth(0).fill('500000')
  await accountInputs.nth(1).fill('50')
  await accountInputs.nth(2).fill('0.1')
  await accountInputs.nth(3).fill('0.05')
  await expect(accountInputs.nth(0)).toHaveValue('500000')

  // Strategy params change and reset.
  const lookback = page.locator('.bt-param[title="lookback"] input')
  await expect(lookback).toHaveValue('20')
  await lookback.fill('33')
  await expect(page.locator('.bt-param[title="lookback"] .bt-was')).toContainText('20')
  await blocks.nth(3).locator('.bt-link').click()
  await expect(lookback).toHaveValue('20')

  // Indicator params change and reset.
  const firstIndicatorInput = page.locator('.bt-indicator').first().locator('input').first()
  await expect(firstIndicatorInput).toHaveValue('20')
  await firstIndicatorInput.fill('30')
  await blocks.nth(4).locator('.bt-link').click()
  await expect(firstIndicatorInput).toHaveValue('20')

  // History: delete an error run and cancel a running run from the list.
  await openRun(page, 'Si')
  await expect(page.locator('.bt-state')).toContainText('Прогон завершился с ошибкой')
  await backToBank(page)
  await ensureRail(page)
  const errorItem = page.locator('.bt-run-item', { hasText: 'Si' }).first()
  await errorItem.scrollIntoViewIfNeeded()
  await errorItem.locator('.bt-run-del').click()
  await expect(page.locator('.bt-run-item', { hasText: 'Si' })).toHaveCount(0)
  expect(hasRequest(state, '/api/DeleteBacktestRun', 'POST')).toBe(true)

  await openRun(page, 'BTCUSDT')
  await expect(page.locator('.bt-state')).toContainText('Прогон выполняется')
  await backToBank(page)

  await ensureRail(page)
  await expect(page.locator('.bt-run')).toBeEnabled()

  expect(errors).toEqual([])
})

test('backtest launch: progress, results, CSV download and live redirect', async ({ page, errors }) => {
  const state = await boot(page)
  await selectStrategy(page)
  await expect(page.locator('.bt-run')).toBeEnabled()
  await page.locator('.bt-run').click()

  await expect(page.locator('.bt-state')).toContainText('Прогон выполняется')
  await expect(page.locator('.bt-bar')).toBeVisible()
  await expect(page.locator('.bt-results')).toBeVisible({ timeout: 10_000 })
  const start = state.requests.find((entry) => entry.path === '/api/StartBacktest')
  expect(start).toBeTruthy()
  await expect(page.locator('.bt-results-title')).toContainText('Пробой канала')
  await expect(page.locator('.bt-kpi-hero')).toHaveCount(4)
  await expect(page.locator('.bt-metric-group')).toHaveCount(3)

  // CSV export fires a download.
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.locator('.bt-results-actions .btn', { hasText: 'CSV' }).click(),
  ])
  expect(download.suggestedFilename()).toBe('backtest-SBER.csv')

  // Run Live opens the live mode; switch back to backtest.
  await page.locator('.bt-results-actions .btn', { hasText: 'Запустить в Live' }).click()
  await expect(page).toHaveURL(/#live/)
  await expect(page.getByRole('heading', { name: 'Live-стратегии' })).toBeVisible()
  await page.locator('.mode-switch-button', { hasText: 'Бэктест' }).click()
  await expect(page.locator('.bt-results')).toBeVisible()

  expect(errors).toEqual([])
})

test('run states: error retry, running cancel and cancelled restart', async ({ page, errors }) => {
  const state = await boot(page)
  await selectStrategy(page)

  // Error state and retry with the selected configuration.
  await openRun(page, 'Si')
  await expect(page.locator('.bt-state')).toContainText('Прогон завершился с ошибкой')
  await expect(page.locator('.bt-state')).toContainText('strategy panicked')
  await page.locator('.bt-state-actions .btn', { hasText: 'Повторить' }).click()
  await expect(page.locator('.bt-state')).toContainText('Прогон выполняется')
  await expect(page.locator('.bt-results')).toBeVisible({ timeout: 10_000 })
  await backToBank(page)

  // Running state, cancel, then restart.
  await openRun(page, 'BTCUSDT')
  await expect(page.locator('.bt-state')).toContainText('Прогон выполняется')
  await expect(page.locator('.bt-state')).toContainText('2520 из 4800')
  await page.locator('.bt-state-actions .btn', { hasText: 'Отменить' }).click()
  expect(hasRequest(state, '/api/CancelBacktest', 'POST')).toBe(true)
  await expect(page.locator('.bt-state')).toContainText('Прогон отменён', { timeout: 10_000 })
  await page.locator('.bt-state-actions .btn', { hasText: 'Запустить снова' }).click()
  await expect(page.locator('.bt-state')).toContainText('Прогон выполняется')
  await expect(page.locator('.bt-results')).toBeVisible({ timeout: 10_000 })

  expect(errors).toEqual([])
})

test('results dashboard: chart layers, event log, trade table filters and trade breakdown', async ({
  page,
  errors,
}) => {
  await boot(page)
  await openRun(page, 'SBER')
  await expect(page.locator('.bt-results')).toBeVisible()
  const results = page.locator('.bt-results')

  // Chart layer toggles.
  const layers = results.locator('.bt-layers label')
  await expect(layers).toHaveCount(5)
  for (const label of await layers.all()) {
    const input = label.locator('input')
    const before = await input.isChecked()
    await label.click()
    expect(await input.isChecked()).toBe(!before)
    await label.click()
    expect(await input.isChecked()).toBe(before)
  }

  // Action log filters, search, side filter, row select and load more.
  const log = results.locator('.bt-log')
  const groups = log.locator('.bt-log-group')
  await expect(groups).toHaveCount(6)
  const firstGroup = groups.first()
  const wasOn = await firstGroup.evaluate((el) => el.classList.contains('is-on'))
  await firstGroup.click()
  expect(await firstGroup.evaluate((el) => el.classList.contains('is-on'))).toBe(!wasOn)
  await firstGroup.click()
  const logSearch = log.locator('.bt-log-tools input')
  await logSearch.fill('Канал')
  await expect(log).toContainText('Канал сформирован')
  await logSearch.fill('')
  const logSide = log.locator('.bt-log-tools .segmented button')
  await logSide.nth(1).click()
  await expect(log.locator('.bt-log-side').first()).toHaveText('L')
  await logSide.nth(0).click()
  await expect(log.locator('.bt-log-row')).not.toHaveCount(0)
  const firstRow = log.locator('.bt-log-row').first()
  await firstRow.click()
  await expect(firstRow).toHaveClass(/is-cur/)
  if (await log.locator('.bt-log-more').isVisible()) {
    await log.locator('.bt-log-more').click()
    await expect(log).toContainText('24 из 28')
  }

  // Trade table filters and sorting.
  const tradeCard = results.locator('.bt-card', { has: page.locator('.bt-table') })
  const tradeRows = tradeCard.locator('.bt-table tbody tr')
  await expect(tradeRows).toHaveCount(14)
  const tradeFilters = tradeCard.locator('.segmented button')
  await tradeFilters.nth(2).click()
  await expect(tradeRows).toHaveCount(5)
  await tradeFilters.nth(4).click()
  await expect(tradeRows).toHaveCount(1)
  await tradeFilters.nth(0).click()
  await expect(tradeRows).toHaveCount(14)

  const pnlHeader = tradeCard.locator('.bt-table th').filter({ hasText: /^P&L$/ }).first()
  const firstCellBefore = await tradeRows.first().locator('td').nth(0).textContent()
  await pnlHeader.click()
  expect(await tradeRows.first().locator('td').nth(0).textContent()).not.toBe(firstCellBefore)
  await pnlHeader.click()
  const firstCellAfter = await tradeRows.first().locator('td').nth(0).textContent()
  await tradeCard.locator('.bt-table th', { hasText: 'Бары' }).click()
  expect(await tradeRows.first().locator('td').nth(0).textContent()).not.toBe(firstCellAfter)

  // Trade breakdown modal: row click, next, prev, done and keyboard.
  await tradeRows.first().click()
  const modal = page.locator('.bt-modal', { hasText: 'Разбор сделки' })
  await expect(modal).toBeVisible()
  await expect(modal.locator('.bt-modal-title b')).toContainText('Разбор сделки №')
  const titleBefore = await modal.locator('.bt-modal-title b').textContent()
  await modal.getByRole('button', { name: 'Следующая сделка' }).click()
  expect(await modal.locator('.bt-modal-title b').textContent()).not.toBe(titleBefore)
  await modal.getByRole('button', { name: 'Предыдущая сделка' }).click()
  expect(await modal.locator('.bt-modal-title b').textContent()).toBe(titleBefore)
  await modal.getByRole('button', { name: 'Готово' }).click()
  await expect(modal).toBeHidden()

  await tradeRows.nth(1).click()
  await expect(modal).toBeVisible()
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('Escape')
  await expect(modal).toBeHidden()

  expect(errors).toEqual([])
})

test('batch results: filters, sorting, search, drill-down and back', async ({ page, errors }) => {
  await boot(page)
  await openRun(page, 'GAZP')
  const batch = page.locator('.bt-batch')
  await expect(batch).toBeVisible()
  await expect(batch.locator('.bt-kpi')).toHaveCount(8)
  await expect(batch).toContainText('Результаты батча')

  const table = batch.locator('.bt-table')
  const rows = table.locator('tbody tr')
  await expect(rows).toHaveCount(34)

  const sideButtons = batch.locator('.bt-batch-tools .segmented').nth(0).locator('button')
  await sideButtons.nth(2).click()
  await expect(rows).not.toHaveCount(34)
  await sideButtons.nth(1).click()
  await expect(table.locator('.bt-side').first()).toHaveText('LONG')
  await sideButtons.nth(0).click()
  await expect(rows).toHaveCount(34)

  const resultButtons = batch.locator('.bt-batch-tools .segmented').nth(1).locator('button')
  await resultButtons.nth(2).click()
  await expect(batch).toContainText('из 34')
  await resultButtons.nth(1).click()
  await resultButtons.nth(0).click()
  await expect(rows).toHaveCount(34)

  const symbolSelect = batch.locator('.bt-batch-symbol')
  await symbolSelect.selectOption('SBER')
  await expect(table.locator('tbody tr')).not.toHaveCount(0)
  expect(await table.locator('tbody tr td').first().textContent()).toBe('SBER')
  await symbolSelect.selectOption('all')

  const search = batch.locator('.bt-batch-search')
  await search.fill('no-such-trade')
  await expect(batch).toContainText('Под фильтр ничего не попало')
  await search.fill('')

  const sortHeader = table.locator('th', { hasText: 'P&L, абс.' }).first()
  await sortHeader.click()
  await expect(sortHeader).toContainText('▲')
  await sortHeader.click()
  await expect(sortHeader).toContainText('▼')
  await table.locator('th', { hasText: 'Инструмент' }).click()

  // Drill into a trade and return. The header is at the top of the screen.
  await table.locator('tbody tr').first().click()
  const drill = page.locator('.bt-drill')
  await expect(drill).toBeVisible()
  await expect(drill).toContainText('Сделка #')
  await expect(drill.locator('.bt-results-head')).toBeInViewport()
  await drill.locator('.bt-results-head .btn', { hasText: 'К сводке' }).click()
  await expect(batch).toBeVisible()

  expect(errors).toEqual([])
})

test('responsive rail toggle hides and restores the launch panel', async ({ page, errors }) => {
  await page.setViewportSize({ width: 900, height: 900 })
  await boot(page)
  const rail = page.locator('.bt-rail')
  const toggle = page.locator('.bt-crumbs button.bt-rail-toggle')
  await expect(rail).toBeHidden()
  await expect(toggle).toBeVisible()
  await toggle.click()
  await expect(rail).toBeVisible()
  await expect(page.locator('.bt-rail-head .bt-rail-hide')).toBeVisible()
  await page.locator('.bt-rail-head .bt-rail-hide').click()
  await expect(rail).toBeHidden()
  await expect(toggle).toBeVisible()

  expect(errors).toEqual([])
})

test('long author handles stay inside their column at laptop widths', async ({ page, errors }) => {
  const state = await boot(page)
  for (const width of [1440, 1280, 1152]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto('/dashboard#backtest')
    await expect(page.locator('.bt-bank-table tbody tr')).toHaveCount(5)
    const geometry = await page.evaluate(() => {
      const rows = [...document.querySelectorAll('.bt-bank-table tbody tr')]
      const owners = rows.map((row) => {
        const owner = row.querySelector('.bt-owner')
        const version = row.querySelector('.bt-ver')
        if (!owner || !version) return null
        const ownerRect = owner.getBoundingClientRect()
        const versionCellRect = version.closest('td').getBoundingClientRect()
        return {
          overlaps: ownerRect.right > versionCellRect.left + 0.5,
          clipped:
            owner.querySelector('.bt-u-handle') !== null &&
            owner.querySelector('.bt-u-handle').getBoundingClientRect().right >
              owner.closest('td').getBoundingClientRect().right,
        }
      })
      return {
        overlaps: owners.some((entry) => entry?.overlaps),
        clipped: owners.some((entry) => entry?.clipped),
      }
    })
    expect(geometry.overlaps, `author overlaps version at ${width}px`).toBe(false)
    expect(geometry.clipped, `author is clipped at ${width}px`).toBe(false)
  }
  expect(state.strategies.some((item) => item.owner === 'zakharovellia')).toBe(true)
  expect(errors).toEqual([])
})

test('screens stay inside the viewport', async ({ page, errors }) => {
  await boot(page)
  const audit = async (label) => {
    const offenders = await page.evaluate(() => {
      const vw = window.innerWidth
      const ignored =
        '.bt-table-wrap, .bt-bank-table-wrap, .bt-log-scroll, .bt-picker-list, .sym-pick-rows, .lwc-host, .bt-log-inner, .bt-modal-body, .day-charts, .bt-heatmap-scroll, .bt-main-scroll'
      const found = []
      for (const el of document.querySelectorAll('.backtest-mode *, body > .bt-modal-backdrop *')) {
        const style = getComputedStyle(el)
        if (style.display === 'none' || style.visibility === 'hidden') continue
        if (style.position === 'fixed' || style.position === 'absolute') continue
        if (el.closest(ignored)) continue
        const rect = el.getBoundingClientRect()
        if (rect.width <= 0) continue
        if (rect.right > vw + 1 || rect.left < -1) {
          found.push(`${String(el.className)}:${el.tagName} right=${Math.round(rect.right)} vw=${vw}`)
        }
      }
      return found.slice(0, 5)
    })
    expect(offenders, `elements outside viewport on ${label}`).toEqual([])
  }

  await audit('bank')
  await openRun(page, 'SBER')
  await expect(page.locator('.bt-results')).toBeVisible()
  await expect(page.locator('.bt-results-head')).toBeInViewport()
  await audit('results')
  await page.locator('.bt-card .bt-table tbody tr').first().scrollIntoViewIfNeeded()
  await page.locator('.bt-card .bt-table tbody tr').first().click()
  await expect(page.locator('.bt-modal', { hasText: 'Разбор сделки' })).toBeVisible()
  await audit('breakdown')
  await page.keyboard.press('Escape')
  await backToBank(page)
  await openRun(page, 'GAZP')
  await expect(page.locator('.bt-batch')).toBeVisible()
  await audit('batch')
  await backToBank(page)
  await page.locator('.bt-add').scrollIntoViewIfNeeded()
  await page.locator('.bt-add').click()
  await expect(page.locator('.ns-modal')).toBeVisible()
  await audit('new strategy')
  expect(errors).toEqual([])
})
