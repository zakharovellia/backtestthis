-- Luau SDK для стратегий и пользовательских индикаторов backtestthis runtime.
-- Стратегия возвращает таблицу M с функциями init(ctx) и on_bar(state, bar, ctx).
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
}

export type IndicatorHandle = {
	at: (self: IndicatorHandle, ago: number, field: string?) -> number?,
}

export type Position = {
	side: "long" | "short",
	qty: number,
	entry_price: number,
	stop_loss: number?,
	take_profit: number?,
	bars: number?,
}

export type SetupCtx = {
	param: (self: SetupCtx, name: string) -> any,
	indicator: (
		self: SetupCtx,
		ref: string,
		params: {[string]: any}?,
		opts: {timeframe: string?}?
	) -> IndicatorHandle,
}

export type TradeCtx = {
	param: (self: TradeCtx, name: string) -> any,
	position: (self: TradeCtx) -> Position?,
	enter_market: (self: TradeCtx, opts: {side: string, stop_loss: number?, take_profit: number?, reason: string?}) -> (),
	order_stop: (self: TradeCtx, opts: {side: string, price: number, stop_loss: number?, take_profit: number?, reason: string?}) -> (),
	order_limit: (self: TradeCtx, opts: {side: string, price: number, stop_loss: number?, take_profit: number?, reason: string?}) -> (),
	exit_market: (self: TradeCtx, opts: {reason: string?, price: number?}?) -> (),
	cancel_orders: (self: TradeCtx) -> (),
	move_sl_be: (self: TradeCtx, opts: {buffer_pct: number?, reason: string?}?) -> (),
	move_stop: (self: TradeCtx, opts: {stop_loss: number?, take_profit: number?, reason: string?}) -> (),
}
