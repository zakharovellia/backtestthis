// In-memory API used by the backtest UI browser tests. Every response has the
// same JSON shape the Go backend returns, so the parsed models are exercised
// exactly as they are in production.

const DAY = 24 * 60 * 60 * 1000
const HOUR = 60 * 60 * 1000

function iso(ms) {
  return new Date(ms).toISOString()
}

function isoSeconds(ms) {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, 'Z')
}

export function createMockState() {
  const now = Date.UTC(2026, 11, 21, 12, 0, 0)
  const symbols = [
    { exchange: 'MISX', symbol: 'SBER', type: 'EQUITIES', is_active: true, turnover_7d: 9_800_000_000 },
    { exchange: 'MISX', symbol: 'GAZP', type: 'EQUITIES', is_active: true, turnover_7d: 6_400_000_000 },
    { exchange: 'MISX', symbol: 'LKOH', type: 'EQUITIES', is_active: true, turnover_7d: 5_200_000_000 },
    { exchange: 'MISX', symbol: 'YNDX', type: 'EQUITIES', is_active: true, turnover_7d: 3_100_000_000 },
    { exchange: 'MISX', symbol: 'T', type: 'EQUITIES', is_active: true, turnover_7d: 2_700_000_000 },
    { exchange: 'RTSX', symbol: 'Si', type: 'FUTURES', is_active: true, turnover_7d: 4_300_000_000 },
    { exchange: 'RTSX', symbol: 'RI', type: 'FUTURES', is_active: true, turnover_7d: 3_900_000_000 },
    { exchange: 'RTSX', symbol: 'BR', type: 'FUTURES', is_active: true, turnover_7d: 2_100_000_000 },
    { exchange: 'MOEX', symbol: 'BTCUSDT', type: 'CRYPTO', is_active: true, turnover_7d: 8_000_000_000 },
    { exchange: 'MOEX', symbol: 'ETHUSDT', type: 'CRYPTO', is_active: true, turnover_7d: 4_000_000_000 },
    { exchange: 'MISX', symbol: 'OLD', type: 'EQUITIES', is_active: false, turnover_7d: 1000 },
  ]

  const strategies = [
    {
      id: 's1',
      name: 'Пробой канала',
      description: 'Вход на пробое верхней границы канала с подтверждением объёма и выходом по трейлингу.',
      classname: 'ChannelBreakout',
      owner: 'ellia',
      is_public: true,
      active_version_hash: 'a1b2c3d4e5f60718293a4b5c6d7e8f90',
      islivetradingon: true,
      isexecutionon: true,
      isactive: true,
    },
    {
      id: 's2',
      name: 'Трендовая волна',
      description: 'Волновая структура на дневном таймфрейме, вход по подтверждению второй волны.',
      classname: 'TrendWave',
      owner: 'ellia',
      is_public: false,
      active_version_hash: 'b1b2c3d4e5f60718293a4b5c6d7e8f91',
      islivetradingon: false,
      isexecutionon: false,
      isactive: true,
    },
    {
      id: 's3',
      name: 'Импульс открытия',
      description: 'Открытие дня с импульсом, удержание до закрытия сессии.',
      classname: 'OpenImpulse',
      owner: 'ellia',
      is_public: false,
      active_version_hash: 'c1b2c3d4e5f60718293a4b5c6d7e8f92',
      islivetradingon: false,
      isexecutionon: false,
      isactive: false,
    },
    {
      id: 's4',
      name: 'Стохастический прорыв',
      description: 'Генерация стратегии по описанию.',
      classname: null,
      owner: 'ellia',
      is_public: false,
      active_version_hash: null,
      islivetradingon: false,
      isexecutionon: false,
      isactive: true,
      generation_status: 'implementing',
      generation_task_id: 'task-live',
    },
    {
      id: 's5',
      name: 'Wave Reversal',
      description: 'Системная стратегия разворота волны с жёстким стопом.',
      classname: 'WaveReversal',
      owner: null,
      is_public: true,
      active_version_hash: 'd1b2c3d4e5f60718293a4b5c6d7e8f93',
      islivetradingon: false,
      isexecutionon: false,
      isactive: true,
    },
    {
      id: 's6',
      name: 'Momentum Pullback',
      description: 'Покупка откатов к скользящей средней в восходящем тренде.',
      classname: 'MomentumPullback',
      owner: 'ivan',
      is_public: true,
      active_version_hash: 'e1b2c3d4e5f60718293a4b5c6d7e8f94',
      islivetradingon: false,
      isexecutionon: true,
      isactive: true,
    },
    {
      id: 's7',
      name: 'Range Fade',
      description: 'Продажа верхней границы диапазона и покупка нижней.',
      classname: 'RangeFade',
      owner: 'zakharovellia',
      is_public: true,
      active_version_hash: 'f1b2c3d4e5f60718293a4b5c6d7e8f95',
      islivetradingon: false,
      isexecutionon: false,
      isactive: true,
    },
  ]

  const templates = [
    {
      id: 'tpl1',
      name: 'Российские акции',
      instruments: [
        { symbol: 'SBER', exchange: 'MISX' },
        { symbol: 'GAZP', exchange: 'MISX' },
        { symbol: 'LKOH', exchange: 'MISX' },
      ],
      is_system: true,
      created_at: '2026-11-01T10:00:00Z',
      updated_at: '2026-11-01T10:00:00Z',
    },
    {
      id: 'tpl2',
      name: 'Фьючерсы и крипта',
      instruments: [
        { symbol: 'Si', exchange: 'RTSX' },
        { symbol: 'BTCUSDT', exchange: 'MOEX' },
      ],
      is_system: false,
      created_at: '2026-11-10T10:00:00Z',
      updated_at: '2026-11-10T10:00:00Z',
    },
    {
      id: 'tpl3',
      name: 'Пустой шаблон',
      instruments: [],
      is_system: false,
      created_at: '2026-11-22T10:00:00Z',
      updated_at: '2026-11-22T10:00:00Z',
    },
  ]

  const versionHash = 'a1b2c3d4e5f60718293a4b5c6d7e8f90'
  const versions = [
    { version_hash: versionHash, strategy_id: 's1', created_at: '2026-12-01T10:00:00Z', timeframes: ['H1', 'D1'], is_active: true },
    { version_hash: 'a1b2c3d4e5f60718293a4b5c6d7e8f00', strategy_id: 's1', created_at: '2026-11-15T10:00:00Z', timeframes: ['H1'], is_active: false },
  ]
  const detail = {
    version_hash: versionHash,
    strategy_id: 's1',
    source: '-- Channel breakout strategy\nlocal lookback = 20\nfunction onBar(bars, params)\n  return nil\nend',
    language: 'luau',
    timeframes: ['H1', 'D1'],
    warmup_bars: 200,
    params_schema: {
      strategy: [
        { name: 'lookback', label: 'Период канала', type: 'integer', default: 20, min: 5, max: 200, step: 1, options: [] },
        { name: 'confirm_volume', label: 'Подтверждать объёмом', type: 'boolean', default: true, min: null, max: null, step: null, options: [] },
        { name: 'risk_mode', label: 'Режим риска', type: 'string', default: 'atr', min: null, max: null, step: null, options: ['atr', 'fixed'] },
      ],
      indicators: [],
    },
    indicators: [],
    created_at: '2026-12-01T10:00:00Z',
    is_active: true,
  }
  const indicators = [
    {
      alias: 'ema_fast',
      indicator_kind: 'system',
      indicator: 'EMA',
      name: 'EMA Fast',
      params: { length: 20 },
      params_schema: [
        { name: 'length', label: 'Длина', type: 'integer', default: 20, min: 1, max: 500, step: 1, options: [] },
      ],
      ordinal: 1,
    },
    {
      alias: 'atr_stop',
      indicator_kind: 'system',
      indicator: 'ATR',
      name: 'ATR Stop',
      params: { length: 14, multiplier: 2 },
      params_schema: [
        { name: 'length', label: 'Длина', type: 'integer', default: 14, min: 1, max: 200, step: 1, options: [] },
        { name: 'multiplier', label: 'Множитель', type: 'number', default: 2, min: 0.1, max: 10, step: 0.1, options: [] },
      ],
      ordinal: 2,
    },
  ]

  function runSummary(overrides = {}) {
    return {
      run_id: 'r1',
      batch_id: null,
      batch_ordinal: null,
      strategy_id: 's1',
      strategy_name: 'Пробой канала',
      version_hash: versionHash,
      symbol: 'SBER',
      exchange: 'MISX',
      timeframe: 'H1',
      date_from: '2026-06-21',
      date_to: '2026-12-21',
      status: 'done',
      net_profit_pct: 18.4,
      trade_count: 14,
      created_at: '2026-12-20T09:00:00Z',
      started_at: '2026-12-20T09:00:01Z',
      finished_at: '2026-12-20T09:00:10Z',
      ...overrides,
    }
  }

  const batches = {
    b1: [
      runSummary({ run_id: 'br1', batch_id: 'b1', batch_ordinal: 0, symbol: 'SBER', net_profit_pct: 18.4, trade_count: 14 }),
      runSummary({ run_id: 'br2', batch_id: 'b1', batch_ordinal: 1, symbol: 'GAZP', net_profit_pct: -4.2, trade_count: 9 }),
      runSummary({ run_id: 'br3', batch_id: 'b1', batch_ordinal: 2, symbol: 'LKOH', net_profit_pct: 7.9, trade_count: 11 }),
    ],
  }

  let runs = [
    runSummary(),
    ...batches.b1,
    runSummary({ run_id: 'r-run', status: 'running', symbol: 'BTCUSDT', exchange: 'MOEX', net_profit_pct: null, trade_count: null }),
    runSummary({ run_id: 'r-err', status: 'error', symbol: 'Si', exchange: 'RTSX', net_profit_pct: null, trade_count: null }),
  ]

  const runDetails = new Map()
  for (const item of runs) {
    runDetails.set(item.run_id, {
      ...item,
      initial_capital: 1_000_000,
      position_size_pct: 100,
      commission_pct: 0.04,
      slippage_pct: 0.02,
      params_snapshot: { strategy: { lookback: 20, confirm_volume: true, risk_mode: 'atr' }, indicators: { ema_fast: { length: 20 }, atr_stop: { length: 14, multiplier: 2 } } },
      progress_completed: item.status === 'running' ? 1240 : item.status === 'error' ? 380 : 0,
      progress_total: item.status === 'running' ? 4800 : item.status === 'error' ? 4800 : 0,
      stage: item.status === 'running' ? 'bars' : null,
      error: item.status === 'error' ? 'runtime: strategy panicked: attempt to index nil value' : null,
    })
  }
  runDetails.get('r-run').progress_completed = 2520

  function buildQuotes(run) {
    const start = Date.parse(`${run.date_from}T00:00:00Z`)
    const end = Date.parse(`${run.date_to}T23:59:59Z`)
    const step = run.timeframe === 'H1' ? HOUR * 4 : DAY
    const count = 260
    const dt = (end - start) / count
    const points = []
    let price = run.symbol === 'BTCUSDT' ? 97000 : run.symbol === 'GAZP' ? 128.4 : 245.6
    for (let i = 0; i < count; i += 1) {
      const wave = Math.sin(i / 9) * 0.018 + Math.sin(i / 23) * 0.01
      const drift = (i / count) * (run.net_profit_pct >= 0 ? 0.16 : -0.08)
      const open = price
      const close = Math.max(1, price * (1 + wave + drift / count))
      const high = Math.max(open, close) * (1 + 0.004 + Math.abs(Math.sin(i / 5)) * 0.004)
      const low = Math.min(open, close) * (1 - 0.004 - Math.abs(Math.cos(i / 6)) * 0.004)
      const time = start + dt * i
      points.push({
        datetime: isoSeconds(time),
        open: Number(open.toFixed(2)),
        high: Number(high.toFixed(2)),
        low: Number(low.toFixed(2)),
        close: Number(close.toFixed(2)),
        volume: Math.round(10000 + Math.abs(Math.sin(i / 4)) * 50000),
      })
      price = close
    }
    return points
  }

  const resultCache = new Map()
  function buildResult(run) {
    if (resultCache.has(run.run_id)) return resultCache.get(run.run_id)
    const summary = runDetails.get(run.run_id) ?? run
    const trades = []
    const start = Date.parse(`${run.date_from}T00:00:00Z`)
    const span = Date.parse(`${run.date_to}T00:00:00Z`) - start
    const count = Math.max(3, run.trade_count ?? 8)
    for (let i = 0; i < count; i += 1) {
      const side = i % 3 === 1 ? 'short' : 'long'
      const win = i % 4 !== 3
      const entry = start + span * (0.05 + (0.85 * i) / count)
      const exit = entry + span * 0.03
      const entryPrice = Number((180 + 12 * Math.sin(i / 2) + i * 1.8).toFixed(2))
      const pnlPct = win ? Number((2.4 + (i % 5) * 1.7).toFixed(2)) : Number((-1.3 - (i % 3) * 1.1).toFixed(2))
      const exitPrice = Number((side === 'long' ? entryPrice * (1 + pnlPct / 100) : entryPrice * (1 - pnlPct / 100)).toFixed(2))
      trades.push({
        id: `${run.run_id}-t${i + 1}`,
        ordinal: i + 1,
        symbol: run.symbol,
        side,
        qty: 10 + i,
        entry_time: iso(entry),
        entry_price: entryPrice,
        entry_reason: side === 'long' ? 'breakout' : 'failed breakout',
        exit_time: iso(exit),
        exit_price: exitPrice,
        exit_reason: win ? 'take profit' : 'stop loss',
        pnl_abs: Number(((exitPrice - entryPrice) * (side === 'long' ? 1 : -1) * (10 + i)).toFixed(2)),
        pnl_pct: pnlPct,
        bars: 4 + i * 3,
        mae_pct: Number((-1.2 - (i % 4) * 0.4).toFixed(2)),
        mfe_pct: Number((3.1 + (i % 5) * 0.8).toFixed(2)),
      })
    }
    const equity = []
    let value = 1_000_000
    const bench = []
    for (let i = 0; i <= 120; i += 1) {
      const time = start + ((Date.parse(`${run.date_to}T00:00:00Z`) - start) * i) / 120
      const drift = (run.net_profit_pct ?? 10) / 100 / 120
      const wobble = Math.sin(i / 7) * 0.004 + Math.sin(i / 19) * 0.006
      value *= 1 + drift + wobble
      equity.push({
        datetime: iso(time),
        equity: Math.round(value),
        buy_hold_equity: Math.round(1_000_000 * (1 + 0.06 * (i / 120) + Math.sin(i / 11) * 0.015)),
        drawdown_pct: Number(Math.min(0, -(Math.sin(i / 10) + 1) * 1.4).toFixed(2)),
      })
    }
    const eventKinds = ['setup_armed', 'entry_break', 'move_sl_be', 'exit_tp', 'setup_reset', 'exit_sl', 'trail', 'exit_timeout', 'entry_skipped']
    const events = []
    for (let i = 0; i < 28; i += 1) {
      const kind = eventKinds[i % eventKinds.length]
      const trade = trades[i % trades.length]
      events.push({
        ordinal: i + 1,
        time: iso(start + span * (0.05 + (0.9 * i) / 28)),
        kind,
        is_marker: kind.startsWith('entry_') || kind.startsWith('exit_'),
        side: trade.side,
        trade_ordinal: trade.ordinal,
        message: `${kind === 'setup_armed' ? 'Канал сформирован' : kind === 'entry_skip' ? 'Вход пропущен' : kind.replace('_', ' ')}: ${run.symbol}`,
        price: trade.entry_price,
        stop_loss: Number((trade.entry_price * 0.97).toFixed(2)),
        take_profit: Number((trade.entry_price * 1.05).toFixed(2)),
        qty: trade.qty,
        payload: { source: 'fixture' },
      })
    }
    const markers = events
      .filter((event) => event.is_marker)
      .map((event, index) => ({
        ordinal: index + 1,
        time: event.time,
        kind: event.kind,
        side: event.side,
        trade_ordinal: event.trade_ordinal,
        price: event.price,
        stop_loss: event.stop_loss,
        take_profit: event.take_profit,
        qty: event.qty,
        message: event.message,
      }))
    const monthly = ['2026-07', '2026-08', '2026-09', '2026-10', '2026-11', '2026-12'].map((month, i) => ({
      month,
      return_pct: Number(([3.4, -1.8, 4.9, 2.1, -0.7, 5.3][i] * (run.net_profit_pct >= 0 ? 1 : -0.6)).toFixed(2)),
    }))
    const buckets = [-10, -6, -4, -2, 0, 2, 4, 6, 8, 10, 14].map((from, i) => ({
      from_pct: from,
      to_pct: [-6, -4, -2, 0, 2, 4, 6, 8, 10, 14, 20][i],
      count: [1, 0, 2, 1, 0, 3, 2, 1, 2, 1, 1][i],
    }))
    const kpis = {
      NET_PROFIT: 184000,
      RETURN_PCT: run.net_profit_pct ?? 18.4,
      BUY_HOLD_RETURN_PCT: 6.2,
      CAGR: 31.7,
      CALMAR: 1.84,
      MAX_DRAWDOWN_PCT: -8.7,
      MAX_DRAWDOWN_MONEY: -87000,
      MAX_DRAWDOWN_DAYS: 17,
      SHARPE: 1.42,
      SORTINO: 2.05,
      PROFIT_FACTOR: 1.76,
      PAYOFF: 1.63,
      WIN_RATE: 62.5,
      TRADE_COUNT: trades.length,
      LONG_COUNT: trades.filter((t) => t.side === 'long').length,
      SHORT_COUNT: trades.filter((t) => t.side === 'short').length,
      AVG_TRADE_PCT: 1.8,
      AVG_BARS: 12,
      EXPOSURE_PCT: 74.2,
    }
    const result = {
      run: runSummary(run),
      kpis,
      equity,
      trades,
      wave_segments: [
        {
          ordinal: 1,
          side: 'long',
          status: 'triggered',
          armed_at: iso(start + span * 0.1),
          ended_at: iso(start + span * 0.25),
          p1: { time: iso(start + span * 0.1), price: 182 },
          n1: { time: iso(start + span * 0.14), price: 176 },
          p2: { time: iso(start + span * 0.2), price: 192 },
          n2: { time: iso(start + span * 0.23), price: 187 },
          wave_end_price: 192,
          neck_end_price: 187,
          trigger_price: 193,
          invalidation_reason: null,
        },
      ],
      wave_segments_truncated: false,
      markers,
      markers_truncated: false,
      events_page: { items: events.slice(0, 12), total: events.length, limit: 12, next_cursor: 12 },
      monthly_returns: monthly,
      pnl_histogram: buckets,
    }
    resultCache.set(run.run_id, result)
    return result
  }

  const state = {
    requests: [],
    strategies,
    symbols,
    templates,
    versions,
    detail,
    indicators,
    runs,
    runDetails,
    batches,
    events: new Map(),
    quotes: new Map(),
    allEvents(runId) {
      const run = runs.find((item) => item.run_id === runId) ?? runSummary({ run_id: runId })
      return buildResult(run).events_page.items
    },
    buildResult,
    buildQuotes,
    runSummary,
    queries: new Map(),
    newRunPolls: new Map(),
    generationPolls: 0,
    generationPrompt: '',
  }
  return state
}

function json(route, body, status = 200) {
  return route.fulfill({
    status,
    contentType: 'application/json',
    body: JSON.stringify(body),
  })
}

function queryOf(url) {
  return new URL(url).searchParams
}

/**
 * Installs the mock backend on a Playwright page. Returns the mutable state so
 * a test can assert requests and change what the next poll returns.
 */
export async function installMockApi(page, state = createMockState()) {
  await page.route('**/api/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const path = url.pathname
    const method = request.method()
    state.requests.push({ method, path, query: Object.fromEntries(queryOf(request.url())) })
    let body = {}
    if (request.postData()) {
      try {
        body = JSON.parse(request.postData())
      } catch {
        body = {}
      }
    }
    switch (path) {
      case '/api/AuthMe':
        return json(route, {
          id: 'u1',
          login: 'ellia',
          name: 'Ellia',
          avatar_url: '',
          provider: 'github',
          role: 'admin',
        })
      case '/api/FetchStrategies':
        return json(route, { strategies: state.strategies })
      case '/api/GetSymbols':
        return json(route, { symbols: state.symbols })
      case '/api/FetchInstrumentTemplates':
        return json(route, { templates: state.templates })
      case '/api/FetchBacktestRuns': {
        const batchId = queryOf(request.url()).get('batch_id')
        const strategyId = queryOf(request.url()).get('strategy_id')
        let list = state.runs
        if (batchId) list = state.batches[batchId] ?? []
        else if (strategyId) list = state.runs.filter((run) => run.strategy_id === strategyId)
        return json(route, { runs: list })
      }
      case '/api/FetchBacktestRun': {
        const runId = queryOf(request.url()).get('run_id') ?? ''
        const detail = state.runDetails.get(runId)
        if (!detail) return json(route, { detail: `run ${runId} not found` }, 404)
        if (runId.startsWith('r-new') && detail.status === 'running') {
          const polls = (state.newRunPolls.get(runId) ?? 0) + 1
          state.newRunPolls.set(runId, polls)
          if (polls >= 1) {
            const ids = detail.batch_id
              ? (state.batches[detail.batch_id] ?? []).map((run) => run.run_id)
              : [runId]
            for (const id of ids) {
              const item = state.runDetails.get(id)
              if (!item || item.status === 'cancelled') continue
              item.status = 'done'
              item.progress_completed = item.progress_total || 4800
              item.net_profit_pct = 12.5
              item.trade_count = 10
              item.finished_at = '2026-12-21T12:05:00Z'
              const summary = state.runs.find((run) => run.run_id === id)
              if (summary) Object.assign(summary, item)
              for (const list of Object.values(state.batches)) {
                const batchItem = list.find((run) => run.run_id === id)
                if (batchItem) Object.assign(batchItem, item)
              }
            }
          }
        }
        return json(route, detail)
      }
      case '/api/FetchStrategyVersions': {
        const strategyId = queryOf(request.url()).get('strategy_id')
        const list = strategyId === 's1' ? state.versions : state.versions.map((v) => ({ ...v, strategy_id: strategyId }))
        return json(route, { versions: list })
      }
      case '/api/FetchStrategyVersion':
        return json(route, {
          ...state.detail,
          version_hash: queryOf(request.url()).get('version_hash') ?? state.detail.version_hash,
        })
      case '/api/FetchStrategyIndicators':
        return json(route, { indicators: state.indicators })
      case '/api/FetchIndicatorDefinitions':
        return json(route, { indicators: [] })
      case '/api/FetchProviderAccounts':
        return json(route, { accounts: [] })
      case '/api/FetchBacktestResult': {
        const runId = queryOf(request.url()).get('run_id') ?? ''
        const run = state.runs.find((item) => item.run_id === runId) ?? state.runDetails.get(runId)
        if (!run) return json(route, { detail: 'not found' }, 404)
        return json(route, state.buildResult(run))
      }
      case '/api/FetchBacktestEvents': {
        const params = queryOf(request.url())
        const runId = params.get('run_id') ?? ''
        const cursor = Number(params.get('cursor') ?? 0)
        const limit = Math.min(12, Number(params.get('limit') ?? 12))
        const events = state.allEvents(runId)
        const side = params.get('side')
        const kinds = params.getAll('kinds')
        let filtered = side ? events.filter((event) => event.side === side) : events
        if (kinds.length) filtered = filtered.filter((event) => kinds.includes(event.kind))
        const items = filtered.slice(cursor, cursor + limit)
        const next = cursor + limit < filtered.length ? cursor + limit : null
        return json(route, { items, total: filtered.length, limit, next_cursor: next })
      }
      case '/api/FetchQuotes': {
        const symbol = queryOf(request.url()).get('symbol') ?? 'SBER'
        const interval = queryOf(request.url()).get('interval') ?? '1h'
        const run = state.runs[0]
        return json(route, { symbol, interval, quotes: state.buildQuotes(run) })
      }
      case '/api/StartBacktest': {
        const runId = 'r-new'
        const batchId = Array.isArray(body.instruments) && body.instruments.length > 1 ? 'b-new' : ''
        const runIds = (body.instruments ?? [{ symbol: 'SBER', exchange: 'MISX' }]).map((_, index) =>
          runIdsFor(index).run_id,
        )
        for (const [index, id] of runIds.entries()) {
          const instrument = body.instruments[index]
          const summary = state.runSummary({
            run_id: id,
            batch_id: batchId || null,
            batch_ordinal: batchId ? index : null,
            symbol: instrument.symbol,
            exchange: instrument.exchange,
            timeframe: body.timeframe ?? 'H1',
            date_from: body.date_from,
            date_to: body.date_to,
            status: 'running',
            net_profit_pct: null,
            trade_count: null,
          })
          state.runs = [summary, ...state.runs.filter((run) => run.run_id !== id)]
          state.runDetails.set(id, {
            ...summary,
            initial_capital: body.initial_capital,
            position_size_pct: body.position_size_pct,
            commission_pct: body.commission_pct,
            slippage_pct: body.slippage_pct,
            params_snapshot: { strategy: body.strategy_params ?? {}, indicators: body.indicator_params ?? {} },
            progress_completed: 1200,
            progress_total: 4800,
            stage: 'bars',
            error: null,
          })
        }
        if (batchId) {
          state.batches[batchId] = runIds.map((id) => state.runs.find((run) => run.run_id === id))
        }
        return json(route, {
          batch_id: batchId,
          run_id: runIds[0],
          run_ids: runIds,
          version_hash: body.version_hash ?? state.detail.version_hash,
          status: 'pending',
        })
      }
      case '/api/FetchBacktestRunPolls':
        return json(route, {})
      case '/api/CancelBacktest': {
        const ids = body.run_id
          ? [body.run_id]
          : body.batch_id
            ? (state.batches[body.batch_id] ?? []).map((run) => run.run_id)
            : []
        for (const id of ids) {
          const detail = state.runDetails.get(id)
          if (detail) detail.status = 'cancelled'
          const summary = state.runs.find((run) => run.run_id === id)
          if (summary) summary.status = 'cancelled'
          for (const list of Object.values(state.batches)) {
            const item = list.find((run) => run.run_id === id)
            if (item) item.status = 'cancelled'
          }
        }
        return json(route, {})
      }
      case '/api/DeleteBacktestRun': {
        state.runs = state.runs.filter((run) => run.run_id !== body.run_id)
        for (const [key, list] of Object.entries(state.batches)) {
          state.batches[key] = list.filter((run) => run.run_id !== body.run_id)
        }
        state.runDetails.delete(body.run_id)
        return json(route, {})
      }
      case '/api/CancelStrategyGeneration':
      case '/api/DeleteStrategyGeneration':
        return json(route, {})
      case '/api/DeleteStrategy':
        state.strategies = state.strategies.filter((item) => item.id !== body.id)
        return json(route, {})
      case '/api/FetchLiveState':
        return json(route, { account: null, strategies: [], positions: [], updated_at: '2026-12-21T12:00:00Z' })
      case '/api/FetchLiveJournal':
        return json(route, { entries: [], total: 0 })
      case '/api/UpdateStrategy': {
        const index = state.strategies.findIndex((item) => item.id === body.id)
        if (index >= 0) {
          state.strategies[index] = { ...state.strategies[index], ...body }
          return json(route, state.strategies[index])
        }
        return json(route, { detail: 'not found' }, 404)
      }
      case '/api/CreateStrategy': {
        const created = {
          id: 's-created',
          name: body.name ?? 'Новая стратегия',
          description: body.description ?? '',
          classname: null,
          owner: 'ellia',
          is_public: Boolean(body.is_public),
          active_version_hash: 'aa11bb22cc33dd44ee55ff6677889900',
          islivetradingon: false,
          isexecutionon: false,
          isactive: true,
        }
        state.strategies = [...state.strategies, created]
        return json(route, created)
      }
      case '/api/GenerateStrategy':
        state.generationPolls = 0
        state.generationPrompt = body.prompt ?? ''
        return json(route, { task_id: 'task-new', status: 'pending', expires_at: '2026-12-21T13:00:00Z' })
      case '/api/FetchStrategyGeneration': {
        state.generationPolls += 1
        if (state.generationPrompt.includes('fail')) {
          return json(route, {
            task_id: 'task-new',
            status: 'failed',
            attempt: 1,
            max_attempts: 3,
            created_at: '2026-12-21T12:00:00Z',
            expires_at: '2026-12-21T13:00:00Z',
            draft: null,
            error: { kind: 'refused', detail: 'Конвейер отказался собирать стратегию', attempts_log: null },
          })
        }
        if (state.generationPolls < 2) {
          return json(route, {
            task_id: 'task-new',
            status: 'running',
            attempt: 1,
            max_attempts: 3,
            created_at: '2026-12-21T12:00:00Z',
            expires_at: '2026-12-21T13:00:00Z',
            draft: null,
            error: null,
          })
        }
        return json(route, {
          task_id: 'task-new',
          status: 'done',
          attempt: 1,
          max_attempts: 3,
          created_at: '2026-12-21T12:00:00Z',
          expires_at: '2026-12-21T13:00:00Z',
          draft: {
            name: 'Сгенерированная стратегия',
            description: 'Вход по пробою с фильтром тренда',
            source: '-- generated\nfunction onBar()\n  return nil\nend',
            timeframes: ['H1'],
            warmup_bars: 100,
            strategy_params_schema: [
              { name: 'period', type: 'integer', default: 14 },
            ],
            indicators: [
              { alias: 'ema', indicator_kind: 'system', indicator: 'EMA', name: 'EMA', params: { length: 20 }, ordinal: 1 },
            ],
            smoke_summary: { ok: true },
            strategy_id: null,
            version_hash: null,
          },
          error: null,
        })
      }
      default:
        if (path.startsWith('/api/')) return json(route, { detail: `mock has no handler for ${method} ${path}` }, 404)
        return route.continue()
    }
  })
  await page.route('**/health', (route) =>
    route.fulfill({ status: 200, contentType: 'text/plain', body: 'ok' }),
  )
  return state
}

let runCounter = 0
function runIdsFor(index) {
  runCounter += 1
  return { run_id: `r-new-${runCounter}-${index}` }
}
