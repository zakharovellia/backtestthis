import type {
  IndicatorDefinition,
  IndicatorDrawing,
  IndicatorOutputType,
  IndicatorParameter,
  IndicatorScale,
  IndicatorSelectionRequest,
  IndicatorSeriesResult,
  IndicatorSeriesSegment,
} from "@/api/indicators";
import type { GraphIndicatorSetting, IndicatorTimeframe } from "@/settings/settings";
import type { MinuteInterval } from "./dayData";

export interface GraphLine {
  key: string;
  label: string;
  color: string;
  points: { datetime: string; value: number }[];
}

export interface GraphSeriesRender {
  instanceId: string;
  code: string;
  label: string;
  scale: IndicatorScale;
  outputType: IndicatorOutputType;
  lines: GraphLine[];
  histogram: GraphLine | null;
  segments: IndicatorSeriesSegment[];
  drawings?: IndicatorDrawing[];
  timeframe?: IndicatorTimeframe;
  step?: boolean;
  status?: "ready" | "empty" | "hidden";
  reason?: "intraday" | "nodata";
}

export const GRAPH_PALETTE = [
  "#64D2FF",
  "#FF9F0A",
  "#BF5AF2",
  "#FFD60A",
  "#FF453A",
  "#30D158",
  "#0A84FF",
  "#FF375F",
];

export function defaultParams(
  definition: IndicatorDefinition,
): Record<string, unknown> {
  const params: Record<string, unknown> = {};
  for (const parameter of definition.parameters) {
    params[parameter.name] = parameter.default ?? fallbackParam(parameter);
  }
  return params;
}

function fallbackParam(parameter: IndicatorParameter): unknown {
  if (parameter.type === "int" || parameter.type === "float") return 0;
  if (parameter.type === "source") return "close";
  return parameter.enum?.[0] ?? "";
}

export function coerceParam(
  parameter: IndicatorParameter,
  value: unknown,
): unknown {
  if (parameter.type === "int" || parameter.type === "float") {
    if (value === "" || value === null || value === undefined) {
      return parameter.default ?? fallbackParam(parameter);
    }
    const parsed = typeof value === "number" ? value : Number(value);
    if (!Number.isFinite(parsed))
      return parameter.default ?? fallbackParam(parameter);
    let next = parameter.type === "int" ? Math.round(parsed) : parsed;
    if (parameter.min !== undefined) next = Math.max(parameter.min, next);
    if (parameter.max !== undefined) next = Math.min(parameter.max, next);
    return next;
  }
  const text = String(value);
  const allowed = parameter.enum ?? [];
  return allowed.includes(text)
    ? text
    : (parameter.default ?? fallbackParam(parameter));
}

function nextInstanceId(code: string, list: GraphIndicatorSetting[]): string {
  if (!list.some((entry) => entry.instanceId === code)) return code;
  let suffix = 2;
  while (list.some((entry) => entry.instanceId === `${code}-${suffix}`))
    suffix += 1;
  return `${code}-${suffix}`;
}

export function addIndicator(
  list: GraphIndicatorSetting[],
  definition: IndicatorDefinition,
): GraphIndicatorSetting[] {
  return [
    ...list,
    {
      instanceId: nextInstanceId(definition.code, list),
      code: definition.code,
      params: defaultParams(definition),
      visible: true,
      timeframe: "auto",
    },
  ];
}

export function removeIndicator(
  list: GraphIndicatorSetting[],
  instanceId: string,
): GraphIndicatorSetting[] {
  return list.filter((entry) => entry.instanceId !== instanceId);
}

export function setIndicatorParam(
  list: GraphIndicatorSetting[],
  definition: IndicatorDefinition,
  instanceId: string,
  name: string,
  value: unknown,
): GraphIndicatorSetting[] {
  const parameter = definition.parameters.find((entry) => entry.name === name);
  if (!parameter) return list;
  return list.map((entry) =>
    entry.instanceId === instanceId
      ? {
          ...entry,
          params: { ...entry.params, [name]: coerceParam(parameter, value) },
        }
      : entry,
  );
}

export function groupDefinitions(definitions: IndicatorDefinition[]): {
  system: IndicatorDefinition[];
  user: IndicatorDefinition[];
} {
  return {
    system: definitions.filter((definition) => definition.kind === "system"),
    user: definitions.filter((definition) => definition.kind === "user"),
  };
}

export function filterDefinitions(
  definitions: IndicatorDefinition[],
  query: string,
): IndicatorDefinition[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return definitions;
  return definitions.filter((definition) =>
    [definition.code, definition.name, definition.description]
      .join(" ")
      .toLowerCase()
      .includes(needle),
  );
}

export function selectionRequests(
  list: GraphIndicatorSetting[],
  interval?: ChartInterval,
  minuteInterval?: MinuteInterval,
): IndicatorSelectionRequest[] {
  return list
    .filter((entry) => {
      if (!interval || !minuteInterval) return true;
      return (pinnedInterval(entry, minuteInterval) ?? interval) === interval;
    })
    .map((entry) => ({
      instance_id: entry.instanceId,
      code: entry.code,
      params: entry.params,
    }));
}

export function mergeSeries(
  list: GraphIndicatorSetting[],
  definitions: IndicatorDefinition[],
  results: IndicatorSeriesResult[],
): GraphSeriesRender[] {
  const byId = new Map(results.map((result) => [result.instance_id, result]));
  const renders: GraphSeriesRender[] = [];
  let colorIndex = 0;
  for (const selection of list) {
    const definition = definitions.find(
      (entry) => entry.code === selection.code,
    );
    // Сегментные индикаторы (волны) линий не рисуют — только оверлей волн.
    const outputs =
      definition && definition.output_type !== "segments"
        ? definition.outputs
        : [];
    const startColorIndex = colorIndex;
    colorIndex += outputs.length;
    const result = byId.get(selection.instanceId);
    if (!definition || !result) continue;
    const histogramKey =
      definition.output_type === "histogram"
        ? (definition.outputs.find((output) => output.key === "histogram")
            ?.key ?? definition.outputs[0]?.key)
        : null;
    const lines: GraphLine[] = [];
    let histogram: GraphLine | null = null;
    outputs.forEach((output, outputIndex) => {
      const bySecond = new Map<number, { datetime: string; value: number }>();
      for (const point of result.points) {
        const value = point.values[output.key];
        if (
          typeof value !== "number" ||
          !Number.isFinite(value) ||
          typeof point.datetime !== "string"
        ) {
          continue;
        }
        const seconds = Math.floor(Date.parse(point.datetime) / 1000);
        if (!Number.isFinite(seconds)) continue;
        bySecond.set(seconds, { datetime: point.datetime, value });
      }
      const points = [...bySecond.entries()]
        .sort(([left], [right]) => left - right)
        .map(([, point]) => point);
      const line: GraphLine = {
        key: output.key,
        label: output.name,
        color: GRAPH_PALETTE[(startColorIndex + outputIndex) % GRAPH_PALETTE.length],
        points,
      };
      if (output.key === histogramKey) histogram = line;
      else lines.push(line);
    });
    renders.push({
      instanceId: selection.instanceId,
      code: selection.code,
      label: definition.name,
      scale: definition.scale,
      outputType: definition.output_type,
      lines,
      histogram,
      segments: result.segments ?? [],
      drawings: result.drawings ?? [],
    });
  }
  return renders;
}

export function setIndicatorVisible(
  list: GraphIndicatorSetting[],
  instanceId: string,
  visible: boolean,
): GraphIndicatorSetting[] {
  return list.map((entry) =>
    entry.instanceId === instanceId ? { ...entry, visible } : entry,
  );
}

export type ChartInterval = "1D" | "1h" | MinuteInterval;

export const CHART_INTERVAL_SECONDS: Record<ChartInterval, number> = {
  "1D": 86400,
  "1h": 3600,
  "1min": 60,
  "5min": 300,
  "15min": 900,
};

export const TIMEFRAME_SLOTS: readonly IndicatorTimeframe[] = [
  "auto",
  "1D",
  "1h",
  "third",
];

const THIRD_SLOT_LABELS: Record<MinuteInterval, string> = {
  "1min": "1m",
  "5min": "5m",
  "15min": "15m",
};

export function timeframeSlotLabel(
  slot: IndicatorTimeframe,
  minuteInterval: MinuteInterval,
): string {
  if (slot === "1D") return "1D";
  if (slot === "1h") return "1H";
  if (slot === "third") return THIRD_SLOT_LABELS[minuteInterval];
  return "";
}

export function indicatorTimeframe(
  entry: GraphIndicatorSetting,
): IndicatorTimeframe {
  return entry.timeframe ?? "auto";
}

export function timeframeInterval(
  slot: IndicatorTimeframe,
  minuteInterval: MinuteInterval,
): ChartInterval {
  if (slot === "1D") return "1D";
  if (slot === "1h") return "1h";
  return minuteInterval;
}

export function pinnedInterval(
  entry: GraphIndicatorSetting,
  minuteInterval: MinuteInterval,
): ChartInterval | null {
  const slot = indicatorTimeframe(entry);
  return slot === "auto" ? null : timeframeInterval(slot, minuteInterval);
}

export interface IndicatorTimeframeOption {
  slot: IndicatorTimeframe;
  label: string;
}

export function timeframeOptions(
  minuteInterval: MinuteInterval,
): IndicatorTimeframeOption[] {
  return TIMEFRAME_SLOTS.map((slot) => ({
    slot,
    label: timeframeSlotLabel(slot, minuteInterval),
  }));
}

export function setIndicatorTimeframe(
  list: GraphIndicatorSetting[],
  instanceId: string,
  timeframe: IndicatorTimeframe,
): GraphIndicatorSetting[] {
  return list.map((entry) =>
    entry.instanceId === instanceId ? { ...entry, timeframe } : entry,
  );
}

const INTRADAY_ONLY_CODES = new Set(["session_vwap", "vwap"]);

export function isIntradayOnly(
  code: string,
  params: Record<string, unknown> = {},
): boolean {
  return INTRADAY_ONLY_CODES.has(code) && params.anchor !== "cumulative";
}

export function maxNumericParam(params: Record<string, unknown>): number | null {
  let max: number | null = null;
  for (const value of Object.values(params)) {
    if (typeof value !== "number" || !Number.isFinite(value)) continue;
    max = max === null ? value : Math.max(max, value);
  }
  return max;
}

export function warmupBars(
  entry: GraphIndicatorSetting,
  definition: IndicatorDefinition | undefined,
): number {
  const declared = definition?.min_bars ?? 0;
  const param = maxNumericParam(entry.params) ?? 0;
  return Math.max(declared, Math.ceil(param));
}

export function warmupSeconds(
  list: GraphIndicatorSetting[],
  definitions: IndicatorDefinition[],
  interval: ChartInterval,
  minuteInterval: MinuteInterval,
): number {
  let bars = 0;
  for (const entry of list) {
    if ((pinnedInterval(entry, minuteInterval) ?? interval) !== interval) continue;
    const definition = definitions.find((item) => item.code === entry.code);
    bars = Math.max(bars, warmupBars(entry, definition));
  }
  return bars * CHART_INTERVAL_SECONDS[interval];
}

export function warmupFrom(datetime: string, seconds: number): string {
  const ms = Date.parse(datetime);
  if (!Number.isFinite(ms) || seconds <= 0) return datetime;
  return new Date(ms - seconds * 1000).toISOString();
}

export interface ChartSeriesInput {
  interval: ChartInterval;
  renders: GraphSeriesRender[];
}

function hasPoints(render: GraphSeriesRender): boolean {
  return (
    render.segments.length > 0 ||
    (render.drawings?.length ?? 0) > 0 ||
    render.lines.some((line) => line.points.length > 0) ||
    (render.histogram?.points.length ?? 0) > 0
  );
}

/**
 * Казуальная ступенька: значение старшего ТФ доступно только после закрытия его
 * бара, поэтому точка берётся по последнему закрытому бару старшего интервала.
 */
export function stepPoints(
  points: { datetime: string; value: number }[],
  bars: { datetime: string }[],
  targetSeconds: number,
  chartSeconds: number,
): { datetime: string; value: number }[] {
  if (!points.length || !bars.length) return [];
  const closes = points.map(
    (point) => Date.parse(point.datetime) + targetSeconds * 1000,
  );
  const out: { datetime: string; value: number }[] = [];
  let index = -1;
  for (const bar of bars) {
    const limit = Date.parse(bar.datetime) + chartSeconds * 1000;
    while (index + 1 < closes.length && closes[index + 1] <= limit) index += 1;
    if (index >= 0) out.push({ datetime: bar.datetime, value: points[index].value });
  }
  return out;
}

function projectRender(
  render: GraphSeriesRender,
  bars: { datetime: string }[],
  targetSeconds: number,
  chartSeconds: number,
): GraphSeriesRender {
  return {
    ...render,
    step: true,
    lines: render.lines.map((line) => ({
      ...line,
      points: stepPoints(line.points, bars, targetSeconds, chartSeconds),
    })),
    histogram: render.histogram
      ? {
          ...render.histogram,
          points: stepPoints(
            render.histogram.points,
            bars,
            targetSeconds,
            chartSeconds,
          ),
        }
      : null,
    segments: render.segments,
    drawings: render.drawings,
  };
}

/**
 * Экземпляры для одного графика: свой ТФ — нативная серия, старший ТФ — ступенька
 * по закрытым барам, младший ТФ — скрыт (серия и панель не создаются).
 */
export function selectChartRenders(
  list: GraphIndicatorSetting[],
  inputs: ChartSeriesInput[],
  bars: { datetime: string }[],
  chartInterval: ChartInterval,
  minuteInterval: MinuteInterval,
): GraphSeriesRender[] {
  const chartSeconds = CHART_INTERVAL_SECONDS[chartInterval];
  const daySeconds = CHART_INTERVAL_SECONDS["1D"];
  const out: GraphSeriesRender[] = [];
  for (const entry of list) {
    const slot = indicatorTimeframe(entry);
    const target = pinnedInterval(entry, minuteInterval) ?? chartInterval;
    const targetSeconds = CHART_INTERVAL_SECONDS[target];
    const source = inputs
      .find((input) => input.interval === target)
      ?.renders.find((render) => render.instanceId === entry.instanceId);
    if (!source) continue;
    const base: GraphSeriesRender = { ...source, timeframe: slot, step: false };
    if (isIntradayOnly(entry.code, entry.params) && targetSeconds >= daySeconds) {
      out.push({
        ...base,
        status: slot === "auto" ? "hidden" : "empty",
        reason: "intraday",
        lines: [],
        histogram: null,
        segments: [],
        drawings: [],
      });
      continue;
    }
    if (targetSeconds < chartSeconds) {
      out.push({
        ...base,
        status: "hidden",
        lines: [],
        histogram: null,
        segments: [],
        drawings: [],
      });
      continue;
    }
    const rendered =
      targetSeconds > chartSeconds
        ? projectRender(base, bars, targetSeconds, chartSeconds)
        : base;
    const ready = hasPoints(rendered);
    out.push({
      ...rendered,
      status: ready ? "ready" : "empty",
      reason: ready ? undefined : "nodata",
    });
  }
  return out;
}

export type IndicatorStatusReason = "intraday" | "warmup" | "nodata";

export interface IndicatorStatus {
  state: "ready" | "empty";
  reason: IndicatorStatusReason | null;
  period?: number;
}

export function indicatorStatuses(
  list: GraphIndicatorSetting[],
  definitions: IndicatorDefinition[],
  renders: GraphSeriesRender[],
  dailyBars: number,
  minuteInterval: MinuteInterval,
): Map<string, IndicatorStatus> {
  const byId = new Map<string, GraphSeriesRender[]>();
  for (const render of renders) {
    const bucket = byId.get(render.instanceId);
    if (bucket) bucket.push(render);
    else byId.set(render.instanceId, [render]);
  }
  const out = new Map<string, IndicatorStatus>();
  for (const entry of list) {
    if (pinnedInterval(entry, minuteInterval) === "1D") {
      if (isIntradayOnly(entry.code, entry.params)) {
        out.set(entry.instanceId, { state: "empty", reason: "intraday" });
        continue;
      }
      const definition = definitions.find((item) => item.code === entry.code);
      const warmup = warmupBars(entry, definition);
      if (warmup > dailyBars) {
        out.set(entry.instanceId, {
          state: "empty",
          reason: "warmup",
          period: warmup,
        });
        continue;
      }
    }
    const own = byId.get(entry.instanceId) ?? [];
    const ready = own.some(
      (render) => render.status !== "hidden" && hasPoints(render),
    );
    out.set(entry.instanceId, {
      state: ready ? "ready" : "empty",
      reason: ready ? null : "nodata",
    });
  }
  return out;
}

const SERIES_WINDOW_MS = 365 * 24 * 60 * 60 * 1000;

export function clampSeriesFrom(from: string, to: string): string {
  const toMs = Date.parse(to);
  const fromMs = Date.parse(from);
  if (
    !Number.isFinite(toMs) ||
    !Number.isFinite(fromMs) ||
    toMs - fromMs <= SERIES_WINDOW_MS
  ) {
    return from;
  }
  return new Date(toMs - SERIES_WINDOW_MS).toISOString();
}

/**
 * Панель каждой серии в lightweight-charts v5: оверлеи — на ценовой панели (0),
 * каждый `separate`-индикатор — собственная панель 1..N в порядке отрисовки.
 */
export function paneAssignments(
  renders: GraphSeriesRender[],
): Map<string, number> {
  const panes = new Map<string, number>();
  let next = 1;
  for (const render of renders) {
    // Панель нужна только сериям, которые реально что-то рисуют в ней.
    const hasPaneContent =
      render.lines.length > 0 || render.histogram !== null;
    if (render.scale === "separate" && hasPaneContent) {
      panes.set(render.instanceId, next);
      next += 1;
    } else {
      panes.set(render.instanceId, 0);
    }
  }
  return panes;
}

/** Высота панели осциллятора: ~22% контейнера, 56..140px, суммарно не больше 60%. */
export function oscillatorPaneHeight(
  containerHeight: number,
  paneCount: number,
): number {
  if (paneCount <= 0 || containerHeight <= 0) return 0;
  const share = Math.round(containerHeight * 0.22);
  const budget = Math.floor((containerHeight * 0.6) / paneCount);
  return Math.max(56, Math.min(140, share, Math.max(56, budget)));
}
