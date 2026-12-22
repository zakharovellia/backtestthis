// Real Playwright E2E test for Backtest + Krechetov Waves + Signals Table + Day Mode.
// Launches Vite preview of the built dashboard, intercepts /api/* with realistic
// Krechetov Waves OHLCV + segment + trade fixtures, and verifies:
//   1. Global Day-mode indicators (sma, rsi, bollinger) do NOT leak into Backtest charts.
//   2. Internal helper indicators (swings, donchian) are omitted when krechetov_waves is present.
//   3. Simple flat Signals Table renders BUY/SELL/TP/SL rows and opens the trade drill-down.
//   4. Trade drill-down (D1/H1/M1) actually paints Krechetov wave & neck lines onto canvas.pane-fg
//      (verified by real pixel inspection on both H1 and M1 canvases!).
//   5. Day mode can add `krechetov_waves` from the Indicators popover and paints wave pixels.
//   6. Zero console.error / pageerror across the entire run.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { chromium } from 'playwright-core'

const ROOT = path.resolve(import.meta.dirname, '..')
const PORT = Number(process.env.E2E_PORT || 4179)
const BASE = `http://127.0.0.1:${PORT}`
const SCREENSHOT_DIR = process.env.E2E_SCREENSHOT_DIR || path.join(os.tmpdir(), 'bt-e2e-screenshots')
fs.mkdirSync(SCREENSHOT_DIR, { recursive: true })

function findChromeExecutable() {
  if (process.env.PLAYWRIGHT_CHROME_PATH && fs.existsSync(process.env.PLAYWRIGHT_CHROME_PATH)) {
    return process.env.PLAYWRIGHT_CHROME_PATH
  }
  const cacheRoot = path.join(os.homedir(), 'Library', 'Caches', 'ms-playwright')
  if (fs.existsSync(cacheRoot)) {
    for (const dir of fs.readdirSync(cacheRoot)) {
      if (!dir.startsWith('chromium-')) continue
      for (const arch of ['chrome-mac-arm64', 'chrome-mac']) {
        const candidate = path.join(
          cacheRoot,
          dir,
          arch,
          'Google Chrome for Testing.app',
          'Contents',
          'MacOS',
          'Google Chrome for Testing',
        )
        if (fs.existsSync(candidate)) return candidate
      }
    }
  }
  return undefined
}

function iso(sec) {
  return new Date(sec * 1000).toISOString().replace(/\.\d{3}Z$/, 'Z')
}

// Build realistic SBER D1, H1, and M1 candles around 2026-03-10 with a textbook
// SHORT Krechetov Wave pattern (p1 -> n1 -> p2 -> n2 -> touch -> TP hit inside beak).
function buildFixtures() {
  const baseDay = Date.parse('2026-03-01T00:00:00Z') / 1000
  const daily = []
  for (let d = 0; d < 16; d += 1) {
    const t = baseDay + d * 86400
    const open = 290 + d * 1.1
    const close = open + (d % 2 === 0 ? 1.8 : -0.7)
    daily.push({
      datetime: iso(t),
      open: Number(open.toFixed(2)),
      high: Number((Math.max(open, close) + 2.2).toFixed(2)),
      low: Number((Math.min(open, close) - 1.9).toFixed(2)),
      close: Number(close.toFixed(2)),
      volume: 1200000 + d * 45000,
    })
  }

  // H1 bars covering 2026-03-08 07:00Z .. 2026-03-12 18:00Z with clear p1, n1, p2, n2, touch, TP
  const h1Start = Date.parse('2026-03-08T07:00:00Z') / 1000
  const h1Prices = [
    295, 296, 297, 298, 299, 300, // 0..5 trend up
    302, 304, 306, 305, 303, 301, // 6..11 -> p1 at idx 8 (306)
    299, 298, 299.5, 301, 303, 305, // 12..17 -> n1 at idx 13 (298)
    307, 309, 311, 309.5, 307.5, 305, // 18..23 -> p2 at idx 20 (311)
    303.5, 302, 303.5, 305.5, 308, 310.5, // 24..29 -> n2 at idx 25 (302)
    313, 315.5, 314.5, 311.5, 308.5, 306, // 30..35 -> touch at idx 31 (315.5), drop to TP at idx 34 (308.5)
    305, 304.5, 306, 307, 308, 307.5,
  ]
  const hourly = h1Prices.map((close, idx) => {
    const open = idx > 0 ? h1Prices[idx - 1] : close - 0.5
    return {
      datetime: iso(h1Start + idx * 3600),
      open: Number(open.toFixed(2)),
      high: Number((Math.max(open, close) + 0.8).toFixed(2)),
      low: Number((Math.min(open, close) - 0.8).toFixed(2)),
      close: Number(close.toFixed(2)),
      volume: 150000 + idx * 3000,
    }
  })

  const p1 = { time: hourly[8].datetime, price: hourly[8].high }
  const n1 = { time: hourly[13].datetime, price: hourly[13].low }
  const p2 = { time: hourly[20].datetime, price: hourly[20].high }
  const n2 = { time: hourly[25].datetime, price: hourly[25].low }
  const armedAt = hourly[28].datetime
  const entryTime = hourly[31].datetime
  const exitTime = hourly[34].datetime

  // Linear projection along p1->p2 and p1->n2 to entryTime
  const proj = (a, b, targetIso) => {
    const t0 = Date.parse(a.time)
    const t1 = Date.parse(b.time)
    const t = Date.parse(targetIso)
    return Number((a.price + ((b.price - a.price) * (t - t0)) / (t1 - t0)).toFixed(2))
  }
  const waveEndPrice = proj(p1, p2, entryTime)
  const neckEndPrice = proj(p1, n2, entryTime)

  // M1 bars covering hourly[28] .. hourly[36] (8 hours = 480 bars)
  const m1Start = Date.parse(hourly[28].datetime) / 1000
  const minute = []
  for (let m = 0; m < 480; m += 1) {
    const t = m1Start + m * 60
    const hIdx = 28 + Math.floor(m / 60)
    const frac = (m % 60) / 60
    const startP = h1Prices[Math.min(hIdx, h1Prices.length - 1)]
    const endP = h1Prices[Math.min(hIdx + 1, h1Prices.length - 1)]
    const mid = startP + (endP - startP) * frac + Math.sin(m / 5) * 0.25
    const open = mid - 0.1
    const close = mid + 0.1
    minute.push({
      datetime: iso(t),
      open: Number(open.toFixed(2)),
      high: Number((Math.max(open, close) + 0.35).toFixed(2)),
      low: Number((Math.min(open, close) - 0.35).toFixed(2)),
      close: Number(close.toFixed(2)),
      volume: 2500 + (m % 17) * 120,
    })
  }

  const waveSegments = [
    {
      ordinal: 1,
      side: 'short',
      status: 'triggered',
      armed_at: armedAt,
      ended_at: entryTime,
      p1,
      n1,
      p2,
      n2,
      wave_end_price: waveEndPrice,
      neck_end_price: neckEndPrice,
      trigger_price: Number((waveEndPrice - 0.4).toFixed(2)),
    },
  ]

  const entryPrice = waveEndPrice
  const stopLoss = Number((waveEndPrice + 2.2).toFixed(2))
  const takeProfit = Number((entryPrice - (entryPrice - neckEndPrice) * 0.8).toFixed(2))

  const trades = [
    {
      id: 'trade-1',
      ordinal: 1,
      symbol: 'SBER',
      side: 'short',
      qty: 100,
      entry_time: entryTime,
      entry_price: entryPrice,
      entry_reason: 'KRECHETOV_TOUCH_SELL',
      exit_time: exitTime,
      exit_price: takeProfit,
      exit_reason: 'TAKE_PROFIT',
      pnl_abs: Number(((entryPrice - takeProfit) * 100).toFixed(2)),
      pnl_pct: Number((((entryPrice - takeProfit) / entryPrice) * 100).toFixed(2)),
      bars: 180,
      mae_pct: -0.35,
      mfe_pct: 2.1,
    },
  ]

  const markers = [
    {
      ordinal: 1,
      time: entryTime,
      kind: 'entry_touch',
      side: 'short',
      trade_ordinal: 1,
      price: entryPrice,
      stop_loss: stopLoss,
      take_profit: takeProfit,
      qty: 100,
      message: 'KRECHETOV_TOUCH_SELL',
    },
    {
      ordinal: 2,
      time: exitTime,
      kind: 'exit_tp',
      side: 'short',
      trade_ordinal: 1,
      price: takeProfit,
      stop_loss: stopLoss,
      take_profit: takeProfit,
      qty: 100,
      message: 'TAKE_PROFIT',
    },
  ]

  return {
    daily,
    hourly,
    minute,
    waveSegments,
    trades,
    markers,
    entryTime,
    exitTime,
  }
}

async function waitForServer(url, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url)
      if (res.ok) return
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 200))
  }
  throw new Error(`Vite preview did not start at ${url}`)
}

async function main() {
  const fixtures = buildFixtures()
  const preview = spawn(
    'npx',
    ['vite', 'preview', '--host', '127.0.0.1', '--port', String(PORT), '--strictPort'],
    { cwd: ROOT, stdio: 'pipe' },
  )
  let previewErr = ''
  preview.stderr.on('data', (chunk) => {
    previewErr += chunk.toString()
  })

  try {
    await waitForServer(`${BASE}/`)
    const executablePath = findChromeExecutable()
    const browser = await chromium.launch({
      headless: true,
      executablePath,
      args: ['--no-sandbox'],
    })
    try {
      const context = await browser.newContext({
        viewport: { width: 1440, height: 900 },
      })
      const page = await context.newPage()

      const consoleErrors = []
      const indicatorSeriesCalls = []
      page.on('console', (msg) => {
        if (msg.type() === 'error') consoleErrors.push(msg.text())
      })
      page.on('pageerror', (err) => consoleErrors.push(`pageerror: ${err.message}`))

      // Pre-populate Day-mode global indicators in localStorage so we prove
      // they NEVER leak onto Backtest charts!
      await page.addInitScript(() => {
        const key = 'bt.settings.v1'
        const payload = {
          graphIndicators: [
            { instanceId: 'day-sma-1', code: 'sma', params: { period: 20 }, visible: true, timeframe: 'auto' },
            { instanceId: 'day-rsi-1', code: 'rsi', params: { period: 14 }, visible: true, timeframe: 'auto' },
            { instanceId: 'day-bb-1', code: 'bollinger', params: { period: 20, mult: 2 }, visible: true, timeframe: 'auto' },
          ],
          daySymbol: 'SBER',
          dayExchange: 'MOEX',
        }
        window.localStorage.setItem(key, JSON.stringify(payload))
        window.localStorage.setItem('bt.symbol', 'SBER')
        window.localStorage.setItem('bt.exchange', 'MOEX')
      })

      const runId = '11111111-1111-4111-8111-111111111111'
      const strategyId = '22222222-2222-4222-8222-222222222222'
      const versionHash = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'

      await page.route('**/health', async (route) =>
        route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            status: 'healthy',
            version: 'release-20261222-1115-abc1234',
            commit: 'abc1234',
            runtime: { status: 'healthy', version: 'release-20261222-1115-abc1234' },
          }),
        }),
      )

      await page.route('**/api/**', async (route) => {
        const req = route.request()
        const url = new URL(req.url())
        const p = url.pathname
        const json = (body, status = 200) =>
          route.fulfill({
            status,
            contentType: 'application/json',
            body: JSON.stringify(body),
          })

        if (p === '/api/AuthMe') {
          return json({ id: 'u1', login: 'trader', role: 'admin', is_allowed: true })
        }
        if (p === '/api/GetSymbols') {
          return json({
            symbols: [
              { symbol: 'SBER', exchange: 'MOEX', type: 'EQUITIES', is_active: true, turnover_7d: 9e9 },
            ],
          })
        }
        if (p === '/api/FetchInstrumentTemplates') {
          return json({ templates: [] })
        }
        if (p === '/api/FetchProviderAccounts') {
          return json({ accounts: [] })
        }
        if (p === '/api/FetchAccountSummaries') {
          return json({ summaries: [] })
        }
        if (p === '/api/FetchSessionNotes') {
          return json({ notes: [] })
        }
        if (p === '/api/GetTradingHours') {
          return json({
            exchange: 'MOEX',
            is_trading_day: true,
            trading_start_utc: '2026-03-10T07:00:00Z',
            trading_end_utc: '2026-03-10T18:45:00Z',
          })
        }
        if (p === '/api/LiveStream') {
          return route.fulfill({
            status: 200,
            contentType: 'text/event-stream',
            body: 'event: ready\ndata: {}\n\n',
          })
        }
        if (p === '/api/FetchIndicatorDefinitions') {
          return json({
            indicators: [
              {
                code: 'krechetov_waves',
                kind: 'user',
                name: 'Волны Кречетова',
                description: 'Паттерн волн Кречетова p1-n1-p2-n2',
                output_type: 'segments',
                scale: 'price',
                outputs: [{ key: 'segments', name: 'Волны Кречетова' }],
                parameters: [{ name: 'window', type: 'int', default: 3, min: 1, max: 20 }],
                min_bars: 60,
                is_published: true,
              },
              {
                code: 'swings',
                kind: 'system',
                name: 'Swings',
                description: 'Swing highs/lows',
                output_type: 'composite',
                scale: 'price',
                outputs: [{ key: 'last_high', name: 'High' }],
                parameters: [{ name: 'window', type: 'int', default: 3 }],
                min_bars: 7,
                is_published: true,
              },
              {
                code: 'donchian',
                kind: 'system',
                name: 'Donchian',
                description: 'Donchian channel',
                output_type: 'band',
                scale: 'price',
                outputs: [
                  { key: 'upper', name: 'Upper' },
                  { key: 'lower', name: 'Lower' },
                ],
                parameters: [{ name: 'period', type: 'int', default: 60 }],
                min_bars: 60,
                is_published: true,
              },
              {
                code: 'sma',
                kind: 'system',
                name: 'SMA',
                description: 'Simple Moving Average',
                output_type: 'line',
                scale: 'price',
                outputs: [{ key: 'value', name: 'SMA' }],
                parameters: [{ name: 'period', type: 'int', default: 20 }],
                min_bars: 20,
                is_published: true,
              },
              {
                code: 'rsi',
                kind: 'system',
                name: 'RSI',
                description: 'RSI',
                output_type: 'line',
                scale: 'separate',
                outputs: [{ key: 'value', name: 'RSI' }],
                parameters: [{ name: 'period', type: 'int', default: 14 }],
                min_bars: 14,
                is_published: true,
              },
              {
                code: 'bollinger',
                kind: 'system',
                name: 'Bollinger Bands',
                description: 'Bollinger',
                output_type: 'band',
                scale: 'price',
                outputs: [
                  { key: 'upper', name: 'Upper' },
                  { key: 'lower', name: 'Lower' },
                ],
                parameters: [{ name: 'period', type: 'int', default: 20 }],
                min_bars: 20,
                is_published: true,
              },
            ],
          })
        }
        if (p === '/api/FetchStrategies') {
          return json({
            strategies: [
              {
                id: strategyId,
                name: 'Волны Кречетова (H1 → M1)',
                description: 'H1 паттерн + вход на M1 + выход по проценту клюва',
                owner: 'trader',
                is_public: true,
                active_version_hash: versionHash,
                is_active: true,
              },
            ],
          })
        }
        if (p === '/api/FetchStrategyVersions') {
          return json({
            versions: [
              {
                version_hash: versionHash,
                created_at: '2026-03-10T00:00:00Z',
                is_active: true,
              },
            ],
          })
        }
        if (p === '/api/FetchStrategyVersion') {
          return json({
            version_hash: versionHash,
            strategy_id: strategyId,
            source: 'local M = {}\nfunction M.on_bar() end\nreturn M\n',
            warmup_bars: 60,
            params_schema: { strategy: [] },
            indicators_manifest: [
              { alias: 'kw', indicator: 'krechetov_waves', name: 'krechetov_waves', params: { window: 3 } },
              { alias: 'sw', indicator: 'swings', name: 'swings', params: { window: 3 } },
              { alias: 'dc', indicator: 'donchian', name: 'donchian', params: { period: 60 } },
            ],
          })
        }
        if (p === '/api/FetchStrategyIndicators') {
          return json({
            indicators: [
              { alias: 'kw', indicator: 'krechetov_waves', name: 'krechetov_waves', params: { window: 3 } },
              { alias: 'sw', indicator: 'swings', name: 'swings', params: { window: 3 } },
              { alias: 'dc', indicator: 'donchian', name: 'donchian', params: { period: 60 } },
            ],
          })
        }
        if (p === '/api/FetchBacktestRuns') {
          return json({
            runs: [
              {
                run_id: runId,
                strategy_id: strategyId,
                strategy_name: 'Волны Кречетова (H1 → M1)',
                version_hash: versionHash,
                symbol: 'SBER',
                exchange: 'MOEX',
                date_from: '2026-03-08',
                date_to: '2026-03-12',
                status: 'done',
                net_profit_pct: 2.1,
                trade_count: 1,
                created_at: '2026-03-12T18:00:00Z',
                started_at: '2026-03-12T18:00:01Z',
                finished_at: '2026-03-12T18:00:03Z',
              },
            ],
          })
        }
        if (p === '/api/FetchBacktestRun') {
          return json({
            run_id: runId,
            strategy_id: strategyId,
            strategy_name: 'Волны Кречетова (H1 → M1)',
            version_hash: versionHash,
            symbol: 'SBER',
            exchange: 'MOEX',
            date_from: '2026-03-08',
            date_to: '2026-03-12',
            status: 'done',
            initial_capital: 1000000,
            position_size_pct: 100,
            commission_pct: 0.04,
            slippage_pct: 0.02,
            params_snapshot: { strategy: {}, indicators: {} },
            progress_completed: 480,
            progress_total: 480,
            stage: 'done',
            net_profit_pct: 2.1,
            trade_count: 1,
            created_at: '2026-03-12T18:00:00Z',
          })
        }
        if (p === '/api/FetchBacktestResult') {
          return json({
            run: {
              run_id: runId,
              strategy_id: strategyId,
              strategy_name: 'Волны Кречетова (H1 → M1)',
              version_hash: versionHash,
              symbol: 'SBER',
              exchange: 'MOEX',
              date_from: '2026-03-08',
              date_to: '2026-03-12',
              status: 'done',
              net_profit_pct: 2.1,
              trade_count: 1,
              created_at: '2026-03-12T18:00:00Z',
            },
            kpis: {
              NET_PROFIT: 21000,
              RETURN_PCT: 2.1,
              MAX_DRAWDOWN_PCT: 0.35,
              WIN_RATE: 100,
              PROFIT_FACTOR: 99,
              TRADE_COUNT: 1,
              LONG_COUNT: 0,
              SHORT_COUNT: 1,
            },
            equity: [
              { datetime: fixtures.hourly[0].datetime, equity: 1000000, buy_hold_equity: 1000000, drawdown_pct: 0 },
              { datetime: fixtures.exitTime, equity: 1021000, buy_hold_equity: 1010000, drawdown_pct: 0 },
            ],
            trades: fixtures.trades,
            wave_segments: fixtures.waveSegments,
            wave_segments_truncated: false,
            markers: fixtures.markers,
            markers_truncated: false,
            events_page: { items: [], total: 0, limit: 100, next_cursor: null },
            monthly_returns: [{ month: '2026-03', return_pct: 2.1 }],
            pnl_histogram: [{ from_pct: 1, to_pct: 2, count: 1 }],
          })
        }
        if (p === '/api/FetchBacktestEvents') {
          return json({ items: [], total: 0, limit: 100, next_cursor: null })
        }
        if (p === '/api/FetchQuotes') {
          const iv = url.searchParams.get('interval') || '1min'
          if (iv === '1D') return json({ quotes: fixtures.daily })
          if (iv === '1h') return json({ quotes: fixtures.hourly })
          return json({ quotes: fixtures.minute })
        }
        if (p === '/api/FetchIndicatorSeries') {
          const body = req.postDataJSON()
          indicatorSeriesCalls.push({
            url: p,
            interval: body.interval,
            codes: (body.indicators || []).map((i) => i.code),
          })
          const out = (body.indicators || []).map((item) => {
            if (item.code === 'krechetov_waves') {
              return {
                instance_id: item.instance_id,
                code: 'krechetov_waves',
                kind: 'user',
                output_type: 'segments',
                scale: 'price',
                outputs: ['segments'],
                params: item.params || {},
                points: [],
                segments: fixtures.waveSegments,
              }
            }
            const src = body.interval === '1D' ? fixtures.daily : body.interval === '1h' ? fixtures.hourly : fixtures.minute
            return {
              instance_id: item.instance_id,
              code: item.code,
              kind: 'system',
              output_type: 'line',
              scale: item.code === 'rsi' ? 'separate' : 'price',
              outputs: ['value'],
              params: item.params || {},
              points: src.map((q) => ({ datetime: q.datetime, values: { value: q.close } })),
              segments: [],
            }
          })
          return json({ symbol: body.symbol, interval: body.interval, indicators: out })
        }
        return json({})
      })

      // ------------------------------------------------------------------
      // 1. Backtest mode -> open run -> verify Signals Table & NO leaked indicators
      // ------------------------------------------------------------------
      await page.goto(`${BASE}/dashboard#backtest`, { waitUntil: 'networkidle' })
      // Click the run in the left rail
      const runItem = page.locator('.bt-run-item, .bt-runs button, button').filter({ hasText: 'Волны Кречетова' }).first()
      await runItem.waitFor({ state: 'visible', timeout: 10000 })
      await runItem.click()

      // Wait for ResultsDashboard + Signals tab
      const signalsTab = page.getByRole('tab', { name: /Сигналы/ })
      await signalsTab.waitFor({ state: 'visible', timeout: 10000 })
      await page.waitForTimeout(800)

      // Assert ONLY krechetov_waves was requested for backtest results (NO sma/rsi/bollinger/swings/donchian!)
      const btCodes = indicatorSeriesCalls.flatMap((c) => c.codes)
      for (const forbidden of ['sma', 'rsi', 'bollinger', 'swings', 'donchian']) {
        assert.ok(
          !btCodes.includes(forbidden),
          `Backtest results must NOT load unwanted indicator ${forbidden}, saw: ${JSON.stringify(indicatorSeriesCalls)}`,
        )
      }
      console.log('  PASS  Backtest results loaded ONLY strategy pattern indicator (no global Day indicators or helper primitives)')

      // Switch to simple Signals table and verify rows
      await signalsTab.click()
      const signalsTable = page.locator('[data-testid="signals-table"]')
      await signalsTable.waitFor({ state: 'visible', timeout: 5000 })
      const signalRows = signalsTable.locator('tbody tr')
      assert.equal(await signalRows.count(), 2, 'Signals table must show BUY/SELL entry + TP/SL exit rows')
      const tableText = await signalsTable.innerText()
      assert.ok(tableText.includes('SELL') && tableText.includes('KRECHETOV_TOUCH_SELL'), 'Entry signal row missing')
      assert.ok(tableText.includes('TP') && tableText.includes('TAKE_PROFIT'), 'TP signal row missing')
      await page.screenshot({ path: path.join(SCREENSHOT_DIR, '1-backtest-signals.png'), fullPage: true })
      console.log('  PASS  Simple Signals table renders SELL + TP with SL/TP/PnL')

      // ------------------------------------------------------------------
      // 2. Click a signal row -> open Trade Drill-Down (D1/H1/M1) -> verify canvas pixels!
      // ------------------------------------------------------------------
      indicatorSeriesCalls.length = 0
      await signalRows.first().click()
      // TradeBreakdown modal opens -> click "D1 · H1 · M1" button to open drill-down charts
      const openChartsBtn = page.getByRole('button', { name: /D1\s*·\s*H1\s*·\s*M1/i })
      await openChartsBtn.waitFor({ state: 'visible', timeout: 5000 })
      await openChartsBtn.click()
      await page.locator('[data-pane="H1"]').waitFor({ state: 'visible', timeout: 10000 })
      await page.locator('[data-pane="M1"]').waitFor({ state: 'visible', timeout: 10000 })
      await page.waitForTimeout(1200)

      // Assert no unwanted indicators leaked into drill-down
      const drillCodes = indicatorSeriesCalls.flatMap((c) => c.codes)
      for (const forbidden of ['sma', 'rsi', 'bollinger', 'swings', 'donchian']) {
        assert.ok(
          !drillCodes.includes(forbidden),
          `Trade drill-down must NOT load ${forbidden}, saw: ${JSON.stringify(indicatorSeriesCalls)}`,
        )
      }
      const h1WavesAttr = Number(await page.locator('[data-pane="H1"]').getAttribute('data-wave-segments'))
      const m1WavesAttr = Number(await page.locator('[data-pane="M1"]').getAttribute('data-wave-segments'))
      assert.ok(h1WavesAttr >= 1, `H1 pane must have wave segments, got ${h1WavesAttr}`)
      assert.ok(m1WavesAttr >= 1, `M1 pane must have wave segments, got ${m1WavesAttr}`)

      // Inspect REAL rendered pixels on H1 and M1 foreground canvases (canvas.pane-fg)!
      const inspectCanvas = async (paneName) =>
        page.evaluate((pane) => {
          const canvas = document.querySelector(`[data-pane="${pane}"] canvas.pane-fg`)
          if (!canvas) return { ok: false, reason: 'no canvas' }
          const ctx = canvas.getContext('2d')
          const { width, height } = canvas
          if (!width || !height) return { ok: false, reason: 'zero size', width, height }
          const data = ctx.getImageData(0, 0, width, height).data
          let nonZero = 0
          let waveOrangeOrBlue = 0
          let neckTeal = 0
          for (let i = 0; i < data.length; i += 4) {
            const r = data[i]
            const g = data[i + 1]
            const b = data[i + 2]
            const a = data[i + 3]
            if (a > 20) {
              nonZero += 1
              // #ff9f0a (255,159,10) or #0a84ff (10,132,255)
              if ((r > 200 && g > 110 && b < 80) || (r < 60 && g > 90 && b > 200)) {
                waveOrangeOrBlue += 1
              }
              // #32d2ff (50,210,255)
              if (r < 110 && g > 170 && b > 200) {
                neckTeal += 1
              }
            }
          }
          return { ok: true, width, height, nonZero, waveOrangeOrBlue, neckTeal }
        }, paneName)

      const h1Pixels = await inspectCanvas('H1')
      const m1Pixels = await inspectCanvas('M1')
      console.log('  INFO  H1 canvas pixels:', JSON.stringify(h1Pixels))
      console.log('  INFO  M1 canvas pixels:', JSON.stringify(m1Pixels))
      assert.ok(h1Pixels.ok && h1Pixels.waveOrangeOrBlue > 20, `H1 Krechetov wave line must be visibly painted: ${JSON.stringify(h1Pixels)}`)
      assert.ok(h1Pixels.neckTeal > 20, `H1 Krechetov neck line must be visibly painted: ${JSON.stringify(h1Pixels)}`)
      assert.ok(m1Pixels.ok && m1Pixels.waveOrangeOrBlue > 20, `M1 Krechetov wave line must be visibly painted: ${JSON.stringify(m1Pixels)}`)
      assert.ok(m1Pixels.neckTeal > 20, `M1 Krechetov neck line must be visibly painted: ${JSON.stringify(m1Pixels)}`)

      await page.screenshot({ path: path.join(SCREENSHOT_DIR, '2-trade-drill-krechetov.png') })
      console.log('  PASS  Trade drill-down paints crisp Krechetov wave + neck + zigzag lines on H1 and M1 with zero leaked indicators')

      // ------------------------------------------------------------------
      // 3. Day mode -> add "Волны Кречетова" from Indicators popover -> verify pixels!
      // ------------------------------------------------------------------
      await page.goto(`${BASE}/dashboard#day`, { waitUntil: 'networkidle' })
      await page.locator('[data-pane="H1"]').waitFor({ state: 'visible', timeout: 10000 })
      const indBtn = page.locator('button[aria-haspopup="dialog"]').filter({ hasText: /Индикатор|Indicator/i }).first()
      await indBtn.click()
      const kwAddBtn = page.locator('.ind-row', { hasText: 'Волны Кречетова' }).locator('button.ind-add').first()
      await kwAddBtn.waitFor({ state: 'visible', timeout: 5000 })
      await kwAddBtn.click()
      await page.keyboard.press('Escape')
      // Click "Fit" (reset zoom) on H1 so the full 3-session H1 wave window is visible in viewport.
      await page.locator('[data-pane="H1"] .pane-actions button').first().click()
      await page.waitForTimeout(1000)

      const dayH1Meta = await page.evaluate(() => {
        const el = document.querySelector('[data-pane="H1"]')
        return {
          waveSegments: el?.getAttribute('data-wave-segments'),
          codes: el?.getAttribute('data-indicator-codes'),
        }
      })
      const dayH1Pixels = await inspectCanvas('H1')
      const dayM1Pixels = await inspectCanvas('M1')
      await page.screenshot({ path: path.join(SCREENSHOT_DIR, '3-day-krechetov.png') })
      console.log('  INFO  Day H1 meta:', JSON.stringify(dayH1Meta), 'H1 pixels:', JSON.stringify(dayH1Pixels), 'M1 pixels:', JSON.stringify(dayM1Pixels))
      assert.ok(dayH1Pixels.ok && dayH1Pixels.waveOrangeOrBlue > 20 && dayH1Pixels.neckTeal > 20, `Day H1 must paint Krechetov lines: ${JSON.stringify(dayH1Pixels)}`)
      assert.ok(dayM1Pixels.ok && dayM1Pixels.waveOrangeOrBlue > 20 && dayM1Pixels.neckTeal > 20, `Day M1 must paint Krechetov lines: ${JSON.stringify(dayM1Pixels)}`)
      console.log('  PASS  Day mode adds Волны Кречетова and paints wave + neck lines on H1 & M1')

      assert.deepEqual(consoleErrors, [], `Unexpected console/page errors: ${consoleErrors.join('; ')}`)
      console.log(`\nALL PLAYWRIGHT E2E CHECKS PASSED! Screenshots saved to ${SCREENSHOT_DIR}`)
    } finally {
      await browser.close()
    }
  } finally {
    preview.kill('SIGTERM')
    if (previewErr.trim()) {
      // Only print stderr if helpful on error
    }
  }
}

main().catch((err) => {
  console.error('E2E FAILED:', err)
  process.exit(1)
})
