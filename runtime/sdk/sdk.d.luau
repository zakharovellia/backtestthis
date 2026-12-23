-- Luau SDK для стратегий и пользовательских индикаторов backtestthis runtime.
-- Стратегия возвращает таблицу M с функциями init(ctx) и on_bar(state, bar, ctx).
-- Опционально в M.meta задаются:
--   timeframe = "1h" (рабочий ТФ стратегии, по умолчанию "1min"),
--   warmup_bars = 60 (мин. прогрев в барах рабочего ТФ),
--   replay_bars = 350 (сколько баров рабочего ТФ прокрутить через on_bar до date_from; 0 для stateless),
--   history_bars = 16384 (мин. глубина буфера ind:at(n) для всех индикаторов, до 262144),
--   context_bars = { ["1D"] = 200, ["1h"] = 210 } (глубина контекста в барах по старшим ТФ),
--   context_days = { ["1D"] = 400, ["1h"] = 60 } (глубина контекста в календарных днях по ТФ).
-- Кастомный индикатор возвращает M с M.meta, M.init(ctx, params) и M.update(state, bar).

export type Bar = {
	datetime: string,
	ts: number,
	open: number,
	high: number,
	low: number,
	close: number,
	volume: number,
	index: number,
	is_session_start: boolean,
	is_session_end: boolean,
	seconds_to_session_end: number,
	trading_date: string,
	session_index: number,
	is_window_end: boolean,
	seconds_to_window_end: number,
	in_session: boolean,
}

export type IndicatorHandle = {
	at: (self: IndicatorHandle, ago: number, field: string?) -> number?,
	len: (self: IndicatorHandle) -> number,
}

export type Position = {
	side: "long" | "short",
	qty: number,
	avg_price: number,
	entry_price: number,
	stop_loss: number?,
	take_profit: number?,
	bars: number?,
}

export type Instrument = {
	symbol: string,
	exchange: string,
	asset_type: string?,
	tick_size: number?,
	point_value: number?,
	lot_size: number?,
	price_unit_value: number,
	is_futures: boolean,
}

export type SetupCtx = {
	param: (self: SetupCtx, name: string) -> any,
	instrument: (self: SetupCtx) -> Instrument,
	indicator: (
		self: SetupCtx,
		ref: string,
		params: {[string]: any}?,
		opts: {
			alias: string?,
			timeframe: string?,
			context_bars: number?,
			context_days: number?,
			history_bars: number?,
		}?
	) -> IndicatorHandle,
}

export type WorkingOrder = {
	id: string,
	order_type: "stop" | "limit",
	side: "long" | "short",
	price: number,
	stop_loss: number?,
	take_profit: number?,
	reason: string?,
	oco_group: string?,
	tif: "GTC" | "DAY" | "BAR",
	ttl_remaining: number?,
}

export type DrawingPoint = {
	time: string | number,
	price: number,
}

export type DrawingPrimitive = {
	id: string?,
	kind: "line" | "box" | "level" | "marker",
	from: DrawingPoint?,
	to: DrawingPoint?,
	time: (string | number)?,
	from_time: (string | number)?,
	to_time: (string | number)?,
	price: number?,
	color: string?,
	fill: string?,
	style: string?,
	shape: string?,
	label: string?,
	text: string?,
}

export type TradeCtx = {
	param: (self: TradeCtx, name: string) -> any,
	instrument: (self: TradeCtx) -> Instrument,
	position: (self: TradeCtx) -> Position?,
	orders: (self: TradeCtx) -> {WorkingOrder},
	enter_market: (self: TradeCtx, opts: {
		side: string,
		qty: number?,
		size_pct: number?,
		risk_pct: number?,
		stop_loss: number?,
		take_profit: number?,
		reason: string?,
	}) -> (),
	order_stop: (self: TradeCtx, opts: {
		side: string,
		price: number,
		qty: number?,
		size_pct: number?,
		risk_pct: number?,
		stop_loss: number?,
		take_profit: number?,
		reason: string?,
		id: string?,
		oco_group: string?,
		ttl: number?,
		bars_ttl: number?,
		tif: ("GTC" | "DAY" | "BAR")?,
	}) -> (),
	order_limit: (self: TradeCtx, opts: {
		side: string,
		price: number,
		qty: number?,
		size_pct: number?,
		risk_pct: number?,
		stop_loss: number?,
		take_profit: number?,
		reason: string?,
		id: string?,
		oco_group: string?,
		ttl: number?,
		bars_ttl: number?,
		tif: ("GTC" | "DAY" | "BAR")?,
	}) -> (),
	exit_market: (self: TradeCtx, opts: {qty: number?, close_pct: number?, reason: string?, price: number?}?) -> (),
	cancel_order: (self: TradeCtx, id: string) -> (),
	cancel_orders: (self: TradeCtx, filter: (string | {id: string?, oco_group: string?})?) -> (),
	move_sl_be: (self: TradeCtx, opts: {buffer_pct: number?, reason: string?}?) -> (),
	move_stop: (self: TradeCtx, opts: {stop_loss: number?, take_profit: number?, reason: string?}) -> (),
	draw: (self: TradeCtx, primitive: DrawingPrimitive) -> (),
}
