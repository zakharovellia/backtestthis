import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type MutableRefObject,
  type RefObject,
} from "react";
import {
  AreaSeries,
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
  LineStyle,
  createSeriesMarkers,
  type IChartApi,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type Logical,
  type SeriesMarker,
  type Time,
} from "lightweight-charts";
import type { Quote } from "@/api/quotes";
import { ErrorBoundary } from "@/components/ErrorBoundary";
import { createThemedChart, toTimestamp } from "@/components/lwcChart";
import { useI18n } from "@/i18n/I18nContext";
import type { TranslationKey } from "@/i18n/translations";
import { useSettings } from "@/settings/SettingsContext";
import type {
  BacktestMarker,
  BacktestMarkerKind,
  BacktestMonthlyReturn,
  BacktestPnlBucket,
  BacktestSignal,
  EquityPoint,
  WaveSegment,
} from "@/api/backtest";
import {
  activeSegmentAt,
  nearestMarker,
  waveLines,
  type WavePoint,
} from "./backtestResult";
import {
  oscillatorPaneHeight,
  paneAssignments,
  type GraphSeriesRender,
} from "@/modes/day/graphIndicators";
import { timeToLogical } from "@/modes/day/dayData";

const MAX_WAVE_OVERLAYS = 120;

function cssVar(name: string, fallback: string): string {
  if (typeof window === "undefined") return fallback;
  const value = getComputedStyle(document.documentElement)
    .getPropertyValue(name)
    .trim();
  return value || fallback;
}

function timeKey(time: Time): number {
  if (typeof time === "number") return time;
  if (typeof time === "string") return Date.parse(`${time}T00:00:00Z`) / 1000;
  return Date.UTC(time.year, time.month - 1, time.day) / 1000;
}

function timeToIso(time: Time): string | null {
  const seconds = timeKey(time);
  if (!Number.isFinite(seconds)) return null;
  const date = new Date(seconds * 1000);
  return Number.isFinite(date.getTime()) ? date.toISOString() : null;
}

function monotonic<T extends { time: Time }>(points: T[]): T[] {
  const sorted = points
    .filter((point) => Number.isFinite(timeKey(point.time)))
    .slice()
    .sort((a, b) => timeKey(a.time) - timeKey(b.time));
  const result: T[] = [];
  for (const point of sorted) {
    const last = result[result.length - 1];
    if (last && timeKey(last.time) === timeKey(point.time)) {
      result[result.length - 1] = point;
    } else {
      result.push(point);
    }
  }
  return result;
}

function useThemedChart(
  grid: boolean,
  crosshair: boolean,
): {
  containerRef: RefObject<HTMLDivElement | null>;
  chart: IChartApi | null;
  chartRef: MutableRefObject<IChartApi | null>;
} {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const [chart, setChart] = useState<IChartApi | null>(null);

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    const instance = createThemedChart(container, { grid, crosshair });
    chartRef.current = instance;
    setChart(instance);
    const resize = () => {
      instance.applyOptions({
        width: container.clientWidth,
        height: container.clientHeight,
      });
    };
    const observer = new ResizeObserver(resize);
    observer.observe(container);
    resize();
    return () => {
      observer.disconnect();
      instance.remove();
      if (chartRef.current === instance) chartRef.current = null;
      setChart((current) => (current === instance ? null : current));
    };
  }, [grid, crosshair]);

  return { containerRef, chart, chartRef };
}

function EquityChartInner({ equity }: { equity: EquityPoint[] }) {
  const { t } = useI18n();
  const { settings } = useSettings();
  const { containerRef, chart } = useThemedChart(
    settings.grid,
    settings.crosshair,
  );
  const strategyRef = useRef<ISeriesApi<"Line"> | null>(null);
  const benchRef = useRef<ISeriesApi<"Line"> | null>(null);
  const drawdownRef = useRef<ISeriesApi<"Area"> | null>(null);

  useEffect(() => {
    if (!chart) return;
    strategyRef.current = chart.addSeries(LineSeries, {
      color: cssVar("--blue", "#0a84ff"),
      lineWidth: 2,
      priceLineVisible: false,
    });
    benchRef.current = chart.addSeries(LineSeries, {
      color: cssVar("--gray", "#8e8e93"),
      lineWidth: 1,
      lineStyle: LineStyle.Dotted,
      priceLineVisible: false,
      lastValueVisible: false,
    });
    drawdownRef.current = chart.addSeries(AreaSeries, {
      priceScaleId: "dd",
      lineColor: cssVar("--red", "#ff453a"),
      topColor: cssVar("--red", "#ff453a"),
      bottomColor: "transparent",
      lineWidth: 1,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });
    chart
      .priceScale("dd")
      .applyOptions({ scaleMargins: { top: 0.8, bottom: 0 } });
    return () => {
      strategyRef.current = null;
      benchRef.current = null;
      drawdownRef.current = null;
    };
  }, [chart]);

  useEffect(() => {
    if (!chart || !strategyRef.current) return;
    strategyRef.current.setData(
      monotonic(
        equity.map((point) => ({
          time: toTimestamp(point.datetime),
          value: point.equity,
        })),
      ),
    );
    benchRef.current?.setData(
      monotonic(
        equity
          .filter((point) => point.buyHoldEquity !== null)
          .map((point) => ({
            time: toTimestamp(point.datetime),
            value: point.buyHoldEquity as number,
          })),
      ),
    );
    drawdownRef.current?.setData(
      monotonic(
        equity
          .filter((point) => point.drawdownPct !== null)
          .map((point) => ({
            time: toTimestamp(point.datetime),
            value: point.drawdownPct as number,
          })),
      ),
    );
    chart.timeScale().fitContent();
  }, [chart, equity]);

  return (
    <div className="bt-chart">
      <div className="bt-legend">
        <span>
          <i style={{ background: cssVar("--blue", "#0a84ff") }} />
          {t("bt.chart.equity")}
        </span>
        <span>
          <i style={{ background: cssVar("--gray", "#8e8e93") }} />
          Buy &amp; Hold
        </span>
        <span>
          <i style={{ background: cssVar("--red", "#ff453a") }} />
          {t("bt.chart.drawdown")}
        </span>
      </div>
      <div className="bt-chart-body">
        <div className="lwc-host" ref={containerRef} />
      </div>
    </div>
  );
}

export function EquityChart({ equity }: { equity: EquityPoint[] }) {
  return (
    <ErrorBoundary
      resetKey={`${equity.length}:${equity[0]?.datetime ?? ""}`}
    >
      <EquityChartInner equity={equity} />
    </ErrorBoundary>
  );
}

interface WaveLayerState {
  waves: boolean;
  markers: boolean;
  trades: boolean;
  stops: boolean;
  onlyEntered: boolean;
}

interface TooltipState {
  x: number;
  y: number;
  marker: BacktestMarker | null;
  time: string;
}

const MARKER_GROUPS: Record<BacktestMarkerKind, "entry" | "exit" | "stop"> = {
  entry_market: "entry",
  entry_break: "entry",
  entry_touch: "entry",
  exit_tp: "exit",
  exit_sl: "exit",
  exit_signal: "exit",
  exit_session_end: "exit",
  exit_end_of_test: "exit",
  exit_timeout: "exit",
  move_sl_be: "stop",
  trail: "stop",
};

function markerStyle(
  kind: BacktestMarkerKind,
  side: "long" | "short",
): {
  position: "aboveBar" | "belowBar";
  shape: "arrowUp" | "arrowDown" | "circle" | "square";
  color: string;
  text: string;
} {
  const blue = cssVar("--blue", "#0a84ff");
  const green = cssVar("--green", "#30d158");
  const red = cssVar("--red", "#ff453a");
  const orange = cssVar("--orange", "#ff9f0a");
  const teal = cssVar("--teal", "#64d2ff");
  const purple = cssVar("--purple", "#bf5af2");
  switch (kind) {
    case "entry_market":
      return {
        position: side === "long" ? "belowBar" : "aboveBar",
        shape: side === "long" ? "arrowUp" : "arrowDown",
        color: blue,
        text: "M",
      };
    case "entry_break":
      return side === "long"
        ? { position: "belowBar", shape: "arrowUp", color: green, text: "L" }
        : { position: "aboveBar", shape: "arrowDown", color: red, text: "S" };
    case "entry_touch":
      return {
        position: side === "long" ? "belowBar" : "aboveBar",
        shape: "circle",
        color: teal,
        text: "T",
      };
    case "exit_tp":
      return {
        position: "aboveBar",
        shape: "circle",
        color: green,
        text: "TP",
      };
    case "exit_sl":
      return { position: "aboveBar", shape: "square", color: red, text: "SL" };
    case "exit_signal":
      return {
        position: "aboveBar",
        shape: "circle",
        color: blue,
        text: "EX",
      };
    case "exit_session_end":
      return {
        position: "aboveBar",
        shape: "square",
        color: orange,
        text: "EOD",
      };
    case "exit_end_of_test":
      return {
        position: "aboveBar",
        shape: "square",
        color: orange,
        text: "END",
      };
    case "exit_timeout":
      return {
        position: "aboveBar",
        shape: "square",
        color: orange,
        text: "TO",
      };
    case "move_sl_be":
      return {
        position: side === "long" ? "aboveBar" : "belowBar",
        shape: "square",
        color: teal,
        text: "BE",
      };
    case "trail":
      return {
        position: side === "long" ? "aboveBar" : "belowBar",
        shape: "square",
        color: purple,
        text: "TR",
      };
  }
}

function toSeriesPoints(
  points: WavePoint[],
): Array<{ time: Time; value: number }> {
  return monotonic(
    points.map((point) => ({
      time: toTimestamp(point.time),
      value: point.price,
    })),
  );
}

interface WaveChartProps {
  quotes: Quote[];
  segments: WaveSegment[];
  drawings?: Record<string, unknown>[];
  markers: BacktestMarker[];
  signals: BacktestSignal[];
  graphSeries: GraphSeriesRender[];
  waveTruncated?: boolean;
  markerTruncated: boolean;
  focusTime: string | null;
  selectedSignalOrdinal: number | null;
  onSelectSignal: (ordinal: number | null) => void;
}

function WaveChartInner({
  quotes,
  segments,
  drawings,
  markers,
  signals,
  graphSeries,
  waveTruncated,
  markerTruncated,
  focusTime,
  selectedSignalOrdinal,
  onSelectSignal,
}: WaveChartProps) {
  const { t } = useI18n();
  const { settings } = useSettings();
  const { containerRef, chart, chartRef } = useThemedChart(
    settings.grid,
    settings.crosshair,
  );
  const candleRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const overlayRef = useRef<HTMLCanvasElement | null>(null);
  const graphLineRef = useRef(new Map<string, ISeriesApi<"Line">>());
  const graphHistRef = useRef(new Map<string, ISeriesApi<"Histogram">>());
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const [layers, setLayers] = useState<WaveLayerState>({
    waves: true,
    markers: true,
    trades: true,
    stops: true,
    onlyEntered: false,
  });
  const [tooltip, setTooltip] = useState<TooltipState | null>(null);
  const [legendSegment, setLegendSegment] = useState<WaveSegment | null>(null);

  useEffect(() => {
    if (!chart) return;
    candleRef.current = chart.addSeries(CandlestickSeries, {
      upColor: cssVar("--green", "#30d158"),
      downColor: cssVar("--red", "#ff453a"),
      borderUpColor: cssVar("--green", "#30d158"),
      borderDownColor: cssVar("--red", "#ff453a"),
      wickUpColor: cssVar("--green", "#30d158"),
      wickDownColor: cssVar("--red", "#ff453a"),
      priceLineVisible: false,
    });
    candleRef.current
      .priceScale()
      .applyOptions({ scaleMargins: { top: 0.1, bottom: 0.1 } });
    graphLineRef.current.clear();
    graphHistRef.current.clear();
    markersPluginRef.current = null;
    return () => {
      candleRef.current = null;
    };
  }, [chart]);

  useEffect(() => {
    if (!chart || !candleRef.current) return;
    candleRef.current.setData(
      monotonic(
        quotes.map((quote) => ({
          time: toTimestamp(quote.datetime),
          open: quote.open,
          high: quote.high,
          low: quote.low,
          close: quote.close,
        })),
      ),
    );
    chart.timeScale().fitContent();
  }, [chart, quotes]);

  useEffect(() => {
    if (!chart) return;
    const wanted = new Set<string>();
    const paneByInstance = paneAssignments(graphSeries);
    const points = (line: { datetime: string; value: number }[]) =>
      monotonic(
        line.map((point) => ({
          time: toTimestamp(point.datetime),
          value: point.value,
        })),
      );
    for (const render of graphSeries) {
      const paneIndex = paneByInstance.get(render.instanceId) ?? 0;
      for (const line of render.lines) {
        const id = `${render.instanceId}:${line.key}`;
        wanted.add(id);
        let target = graphLineRef.current.get(id);
        if (!target) {
          target = chart.addSeries(
            LineSeries,
            {
              color: line.color,
              lineWidth: 1,
              priceLineVisible: false,
              lastValueVisible: false,
              crosshairMarkerVisible: false,
            },
            paneIndex,
          );
          graphLineRef.current.set(id, target);
        } else {
          target.applyOptions({ color: line.color });
          if (target.getPane().paneIndex() !== paneIndex)
            target.moveToPane(paneIndex);
        }
        target.setData(points(line.points));
      }
      if (render.histogram) {
        const id = `${render.instanceId}:${render.histogram.key}`;
        wanted.add(id);
        let target = graphHistRef.current.get(id);
        if (!target) {
          target = chart.addSeries(
            HistogramSeries,
            {
              color: render.histogram.color,
              priceLineVisible: false,
              lastValueVisible: false,
            },
            paneIndex,
          );
          graphHistRef.current.set(id, target);
        } else {
          target.applyOptions({ color: render.histogram.color });
          if (target.getPane().paneIndex() !== paneIndex)
            target.moveToPane(paneIndex);
        }
        target.setData(points(render.histogram.points));
      }
    }
    for (const [id, target] of graphLineRef.current) {
      if (!wanted.has(id)) {
        chart.removeSeries(target);
        graphLineRef.current.delete(id);
      }
    }
    for (const [id, target] of graphHistRef.current) {
      if (!wanted.has(id)) {
        chart.removeSeries(target);
        graphHistRef.current.delete(id);
      }
    }
    const paneHeight = oscillatorPaneHeight(
      containerRef.current?.clientHeight ?? 0,
      [...paneByInstance.values()].filter((index) => index > 0).length,
    );
    const panes = chart.panes();
    if (paneHeight > 0) {
      for (let index = 1; index < panes.length; index += 1)
        panes[index].setHeight(paneHeight);
    }
  }, [chart, graphSeries]);

  useEffect(() => {
    if (!chart) return;
    const series: Array<ISeriesApi<"Line">> = [];
    if (layers.waves) {
      const visible = segments
        .filter(
          (segment) =>
            !layers.onlyEntered ||
            (!segment.status.includes("invalidated") &&
              !segment.status.includes("expired")),
        )
        .slice(-MAX_WAVE_OVERLAYS);
      const waveColor = cssVar("--blue", "#0a84ff");
      const shortWaveColor = cssVar("--orange", "#ff9f0a");
      const neckColor = cssVar("--teal", "#64d2ff");
      const triggerColor = cssVar("--yellow", "#ffd60a");
      const zigColor = cssVar("--label-3", "rgba(235,235,245,0.5)");
      const minQuoteTime = quotes.length ? toTimestamp(quotes[0].datetime) : -Infinity;
      const maxQuoteTime = quotes.length
        ? toTimestamp(quotes[quotes.length - 1].datetime)
        : Infinity;
      const clipPoints = (points: WavePoint[]): Array<{ time: Time; value: number }> => {
        const raw = toSeriesPoints(points);
        if (raw.length < 2) return [];
        const out: Array<{ time: Time; value: number }> = [];
        for (let i = 0; i + 1 < raw.length; i += 1) {
          let t0 = timeKey(raw[i].time);
          let v0 = raw[i].value;
          let t1 = timeKey(raw[i + 1].time);
          let v1 = raw[i + 1].value;
          if (t1 < minQuoteTime || t0 > maxQuoteTime) continue;
          if (t1 > t0) {
            if (t0 < minQuoteTime) {
              v0 = v0 + ((v1 - v0) * (minQuoteTime - t0)) / (t1 - t0);
              t0 = minQuoteTime;
            }
            if (t1 > maxQuoteTime) {
              v1 = v0 + ((v1 - v0) * (maxQuoteTime - t0)) / (t1 - t0);
              t1 = maxQuoteTime;
            }
          }
          out.push({ time: Math.round(t0) as Time, value: v0 });
          out.push({ time: Math.round(t1) as Time, value: v1 });
        }
        return monotonic(out);
      };
      const addLine = (
        points: WavePoint[],
        color: string,
        lineStyle: LineStyle,
        lineWidth: 1 | 2 = 2,
      ) => {
        const data = clipPoints(points);
        if (data.length < 2) return;
        const line = chart.addSeries(LineSeries, {
          color,
          lineWidth,
          lineStyle,
          priceLineVisible: false,
          lastValueVisible: false,
          crosshairMarkerVisible: false,
        });
        line.setData(data);
        series.push(line);
      };
      for (const segment of visible) {
        const lines = waveLines(segment);
        const entryColor = segment.side === "short" ? shortWaveColor : waveColor;
        addLine(lines.zigzag, zigColor, LineStyle.Solid, 1);
        addLine(lines.wave, entryColor, LineStyle.Dashed, 2);
        addLine(lines.neck, neckColor, LineStyle.Dotted, 2);
        addLine(lines.trigger, triggerColor, LineStyle.Dotted, 1);
      }
    }
    return () => {
      if (chartRef.current === chart) {
        for (const line of series) chart.removeSeries(line);
      }
    };
  }, [chart, chartRef, quotes, segments, layers.waves, layers.onlyEntered]);

  // Render generic drawings (Krechetov beaks, SL/TP levels) on a lightweight canvas overlay
  // with labels and window filtering so hundreds of segments never lag or evict wave beaks.
  useEffect(() => {
    const canvas = overlayRef.current;
    const host = containerRef.current;
    if (!canvas || !host || !chart) return;

    const neckColor = cssVar("--teal", "#64d2ff");
    const times = monotonic(
      quotes.map((quote) => ({ time: toTimestamp(quote.datetime) })),
    ).map((item) => timeKey(item.time));

    interface CanvasDrawing {
      t1: number;
      p1: number;
      t2: number;
      p2: number;
      color: string;
      style: string;
      label: string;
    }
    const parsed: CanvasDrawing[] = [];
    const pushRaw = (raw: Record<string, unknown>) => {
      const t1Ms = Number(raw.t1_ms);
      const p1 = Number(raw.p1);
      const t2Ms = Number(raw.t2_ms);
      const p2 = Number(raw.p2);
      if (
        !Number.isFinite(t1Ms) ||
        !Number.isFinite(p1) ||
        !Number.isFinite(t2Ms) ||
        !Number.isFinite(p2)
      ) {
        return;
      }
      parsed.push({
        t1: t1Ms / 1000,
        p1,
        t2: t2Ms / 1000,
        p2,
        color: typeof raw.color === "string" && raw.color ? raw.color : neckColor,
        style: typeof raw.style === "string" ? raw.style : "solid",
        label: typeof raw.label === "string" ? raw.label : "",
      });
    };
    for (const item of drawings ?? []) pushRaw(item);
    if (!parsed.length) {
      for (const render of graphSeries) {
        for (const item of render.drawings ?? []) {
          pushRaw(item as unknown as Record<string, unknown>);
        }
      }
    }

    const minBarTime = times.length ? times[0] : -Infinity;
    const maxBarTime = times.length ? times[times.length - 1] : Infinity;
    const inWindow = parsed.filter(
      (item) =>
        Math.max(item.t1, item.t2) >= minBarTime &&
        Math.min(item.t1, item.t2) <= maxBarTime,
    );

    let rafId = 0;
    const paint = () => {
      rafId = 0;
      const width = host.clientWidth;
      const height = host.clientHeight;
      if (width <= 0 || height <= 0) return;
      const dpr = typeof window !== "undefined" ? window.devicePixelRatio || 1 : 1;
      const targetW = Math.round(width * dpr);
      const targetH = Math.round(height * dpr);
      if (canvas.width !== targetW || canvas.height !== targetH) {
        canvas.width = targetW;
        canvas.height = targetH;
      }
      const ctx = canvas.getContext("2d");
      if (!ctx) return;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, width, height);

      const candle = candleRef.current;
      if (!layers.waves || !candle || times.length < 2 || !inWindow.length) return;

      const paneWidth = chart.timeScale().width() || width;
      const panes = chart.panes();
      const paneHeight = panes.length ? panes[0].getHeight() : height;

      ctx.save();
      ctx.beginPath();
      ctx.rect(0, 0, paneWidth, paneHeight);
      ctx.clip();
      ctx.font = "600 10px ui-monospace, SFMono-Regular, Menlo, monospace";

      for (const item of inWindow) {
        let t0 = item.t1;
        let p0 = item.p1;
        let t1 = item.t2;
        let p1 = item.p2;
        if (t1 < t0) {
          [t0, t1] = [t1, t0];
          [p0, p1] = [p1, p0];
        }
        if (t1 < minBarTime || t0 > maxBarTime) continue;
        if (t1 > t0) {
          if (t0 < minBarTime) {
            p0 = p0 + ((p1 - p0) * (minBarTime - t0)) / (t1 - t0);
            t0 = minBarTime;
          }
          if (t1 > maxBarTime) {
            p1 = p0 + ((p1 - p0) * (maxBarTime - t0)) / (t1 - t0);
            t1 = maxBarTime;
          }
        }
        const l0 = timeToLogical(times, t0);
        const l1 = timeToLogical(times, t1);
        if (l0 === null || l1 === null) continue;
        const x0 = chart.timeScale().logicalToCoordinate(l0 as Logical);
        const x1 = chart.timeScale().logicalToCoordinate(l1 as Logical);
        const y0 = candle.priceToCoordinate(p0);
        const y1 = candle.priceToCoordinate(p1);
        if (x0 === null || x1 === null || y0 === null || y1 === null) continue;
        if (Math.max(x0, x1) < -20 || Math.min(x0, x1) > paneWidth + 20) continue;

        ctx.strokeStyle = item.color;
        ctx.lineWidth =
          item.style === "dashed" ? 2.0 : item.style === "dotted" ? 1.8 : 1.4;
        ctx.setLineDash(
          item.style === "dashed"
            ? [6, 4]
            : item.style === "dotted"
              ? [3, 3]
              : [],
        );
        ctx.beginPath();
        ctx.moveTo(x0, y0);
        ctx.lineTo(x1, y1);
        ctx.stroke();

        if (item.label) {
          ctx.setLineDash([]);
          ctx.fillStyle = item.color;
          ctx.beginPath();
          ctx.arc(x0, y0, 3, 0, Math.PI * 2);
          ctx.fill();
          ctx.fillStyle = "#ffffff";
          ctx.fillText(item.label, x0 + 5, y0 - 5);
        }
      }
      ctx.restore();
    };

    const schedule = () => {
      if (!rafId) rafId = requestAnimationFrame(paint);
    };
    schedule();
    chart.timeScale().subscribeVisibleLogicalRangeChange(schedule);
    const resizeObserver =
      typeof ResizeObserver !== "undefined" ? new ResizeObserver(schedule) : null;
    resizeObserver?.observe(host);

    return () => {
      if (rafId) cancelAnimationFrame(rafId);
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(schedule);
      resizeObserver?.disconnect();
    };
  }, [chart, containerRef, quotes, drawings, graphSeries, layers.waves]);

  useEffect(() => {
    if (!chart || !candleRef.current) return;
    const list: SeriesMarker<Time>[] = [];
    const pushIfFinite = (item: SeriesMarker<Time>) => {
      if (Number.isFinite(timeKey(item.time))) list.push(item);
    };
    if (layers.markers) {
      for (const marker of markers) {
        if (MARKER_GROUPS[marker.kind] === "stop" && !layers.stops) continue;
        const style = markerStyle(marker.kind, marker.side);
        pushIfFinite({
          time: toTimestamp(marker.time),
          position: style.position,
          shape: style.shape,
          color: style.color,
          text: style.text,
        });
      }
    } else if (layers.stops) {
      for (const marker of markers) {
        if (MARKER_GROUPS[marker.kind] !== "stop") continue;
        const style = markerStyle(marker.kind, marker.side);
        pushIfFinite({
          time: toTimestamp(marker.time),
          position: style.position,
          shape: style.shape,
          color: style.color,
          text: style.text,
        });
      }
    }
    if (layers.trades) {
      for (const signal of signals) {
        const selected = signal.ordinal === selectedSignalOrdinal;
        const isBuy = signal.side === "buy";
        const isExit = signal.action === "reduce" || signal.action === "close";
        const color = selected
          ? cssVar("--yellow", "#ffd60a")
          : isExit
            ? signal.realizedPnl >= 0
              ? cssVar("--green", "#30d158")
              : cssVar("--red", "#ff453a")
            : isBuy
              ? cssVar("--green", "#30d158")
              : cssVar("--red", "#ff453a");
        const label = selected
          ? "*"
          : signal.action === "add"
            ? isBuy
              ? "+B"
              : "+S"
            : signal.action === "reverse"
              ? isBuy
                ? "R↑"
                : "R↓"
              : signal.action === "reduce"
                ? "-"
                : signal.action === "close"
                  ? ""
                  : isBuy
                    ? "B"
                    : "S";
        pushIfFinite({
          time: toTimestamp(signal.time),
          position: isExit ? "inBar" : isBuy ? "belowBar" : "aboveBar",
          shape: isExit ? "circle" : isBuy ? "arrowUp" : "arrowDown",
          color,
          text: label,
        });
      }
    }
    list.sort((a, b) => timeKey(a.time) - timeKey(b.time));
    if (!markersPluginRef.current) {
      markersPluginRef.current = createSeriesMarkers(candleRef.current, list);
    } else {
      markersPluginRef.current.setMarkers(list);
    }
  }, [chart, markers, signals, layers, selectedSignalOrdinal]);

  useEffect(() => {
    if (!chart) return;
    const TIP_WIDTH = 240;
    const TIP_HEIGHT = 110;
    const PAD = 12;
    const handler = (
      param: Parameters<Parameters<IChartApi["subscribeCrosshairMove"]>[0]>[0],
    ) => {
      const point = param.point;
      const time = param.time;
      if (!point || time === undefined) {
        setTooltip(null);
        setLegendSegment(null);
        return;
      }
      const iso = timeToIso(time);
      if (!iso) {
        setTooltip(null);
        setLegendSegment(null);
        return;
      }
      const marker = nearestMarker(markers, iso);
      setLegendSegment(activeSegmentAt(segments, iso));
      if (!marker) {
        setTooltip(null);
        return;
      }
      const box = containerRef.current;
      const maxX = box
        ? Math.max(PAD, box.clientWidth - TIP_WIDTH - PAD)
        : point.x + PAD;
      const maxY = box
        ? Math.max(PAD, box.clientHeight - TIP_HEIGHT - PAD)
        : point.y + PAD;
      const x = Math.max(PAD, Math.min(point.x + PAD, maxX));
      const y = Math.max(PAD, Math.min(point.y + PAD, maxY));
      setTooltip({ x, y, marker, time: iso });
    };
    chart.subscribeCrosshairMove(handler);
    return () => chart.unsubscribeCrosshairMove(handler);
  }, [chart, containerRef, markers, segments]);

  useEffect(() => {
    if (!chart) return;
    const handler = (
      param: Parameters<Parameters<IChartApi["subscribeClick"]>[0]>[0],
    ) => {
      if (param.time === undefined) return;
      const iso = timeToIso(param.time);
      if (!iso) return;
      const marker = nearestMarker(markers, iso);
      if (marker && marker.tradeOrdinal !== null)
        onSelectSignal(marker.tradeOrdinal);
    };
    chart.subscribeClick(handler);
    return () => chart.unsubscribeClick(handler);
  }, [chart, markers, onSelectSignal]);

  useEffect(() => {
    if (!chart || !focusTime || !quotes.length) return;
    const target = Number(toTimestamp(focusTime));
    if (!Number.isFinite(target)) return;
    const stamps = monotonic(
      quotes.map((quote) => ({ time: toTimestamp(quote.datetime) })),
    ).map((point) => Number(point.time));
    if (stamps.length < 2) {
      try {
        chart.timeScale().fitContent();
      } catch {
        /* ignore chart range error */
      }
      return;
    }
    let index = 0;
    let distance = Infinity;
    stamps.forEach((stamp, position) => {
      const current = Math.abs(stamp - target);
      if (current < distance) {
        distance = current;
        index = position;
      }
    });
    let fromIdx = Math.max(0, index - 20);
    let toIdx = Math.min(stamps.length - 1, index + 20);
    if (fromIdx >= toIdx) {
      fromIdx = 0;
      toIdx = stamps.length - 1;
    }
    const from = stamps[fromIdx];
    const to = stamps[toIdx];
    try {
      if (Number.isFinite(from) && Number.isFinite(to) && from < to) {
        chart
          .timeScale()
          .setVisibleRange({ from: from as Time, to: to as Time });
      } else {
        chart.timeScale().fitContent();
      }
    } catch {
      try {
        chart.timeScale().fitContent();
      } catch {
        /* ignore chart range error */
      }
    }
  }, [chart, focusTime, quotes]);

  const toggle = (key: keyof WaveLayerState) => {
    setLayers((current) => ({ ...current, [key]: !current[key] }));
  };

  const truncated =
    waveTruncated || markerTruncated || segments.length > MAX_WAVE_OVERLAYS;

  return (
    <div className="bt-chart">
      <div className="bt-layers">
        <label>
          <input
            type="checkbox"
            checked={layers.waves}
            onChange={() => toggle("waves")}
          />
          {t("bt.wave.waves")}
        </label>
        <label>
          <input
            type="checkbox"
            checked={layers.markers}
            onChange={() => toggle("markers")}
          />
          {t("bt.wave.markers")}
        </label>
        <label>
          <input
            type="checkbox"
            checked={layers.trades}
            onChange={() => toggle("trades")}
          />
          {t("bt.wave.trades")}
        </label>
        <label>
          <input
            type="checkbox"
            checked={layers.stops}
            onChange={() => toggle("stops")}
          />
          {t("bt.wave.stops")}
        </label>
        <label>
          <input
            type="checkbox"
            checked={layers.onlyEntered}
            onChange={() => toggle("onlyEntered")}
          />
          {t("bt.wave.onlyEntered")}
        </label>
        {truncated ? (
          <span className="bt-note">{t("bt.wave.truncated")}</span>
        ) : null}
      </div>
      <div className="bt-chart-body bt-chart-body-tall">
        <div className="lwc-host" ref={containerRef} />
        <canvas
          ref={overlayRef}
          style={{
            position: "absolute",
            inset: 0,
            width: "100%",
            height: "100%",
            pointerEvents: "none",
            zIndex: 2,
          }}
        />
        {tooltip ? (
          <div
            className="bt-chart-tip glass"
            style={{ left: `${tooltip.x}px`, top: `${tooltip.y}px` }}
          >
            <b>
              {t(
                `bt.event.${tooltip.marker?.kind ?? "entry_break"}` as TranslationKey,
              )}
            </b>
            <span>{tooltip.time}</span>
            <span>{tooltip.marker?.price}</span>
            {tooltip.marker?.message ? (
              <small>{tooltip.marker.message}</small>
            ) : null}
          </div>
        ) : null}
      </div>
      <div className="bt-legend">
        <span>
          <i style={{ background: cssVar("--blue", "#0a84ff") }} />
          {t("bt.wave.line")}
        </span>
        <span>
          <i style={{ background: cssVar("--teal", "#64d2ff") }} />
          {t("bt.wave.neck")}
        </span>
        <span>
          <i style={{ background: cssVar("--orange", "#ff9f0a") }} />
          {t("bt.wave.trigger")}
        </span>
        {legendSegment ? (
          <span className="bt-legend-active">
            {t("bt.wave.active")} #{legendSegment.ordinal} ·{" "}
            {legendSegment.side} · {legendSegment.status}
            {legendSegment.triggerPrice !== null
              ? ` · ${legendSegment.triggerPrice}`
              : ""}
          </span>
        ) : null}
      </div>
    </div>
  );
}

export function WaveChart(props: WaveChartProps) {
  return (
    <ErrorBoundary
      resetKey={`${props.quotes.length}:${props.quotes[0]?.datetime ?? ""}`}
    >
      <WaveChartInner {...props} />
    </ErrorBoundary>
  );
}

export function MonthlyHeatmap({
  months,
}: {
  months: BacktestMonthlyReturn[];
}) {
  const { locale, t } = useI18n();
  const monthly = useMemo(() => {
    const map = new Map<string, number>();
    for (const item of months) map.set(item.month, item.returnPct);
    return map;
  }, [months]);
  const years = Array.from(
    new Set([...monthly.keys()].map((key) => key.slice(0, 4))),
  ).sort();
  const monthLabels = Array.from({ length: 12 }, (_, index) =>
    new Intl.DateTimeFormat(locale, { month: "short", timeZone: "UTC" }).format(
      new Date(Date.UTC(2026, index, 1)),
    ),
  );
  const max = Math.max(
    0.5,
    ...[...monthly.values()].map((value) => Math.abs(value)),
  );

  if (!years.length) return <div className="bt-empty">—</div>;

  const rows = years.map((year) => {
    let total = 1;
    const cells = monthLabels.map((label, index) => {
      const key = `${year}-${String(index + 1).padStart(2, "0")}`;
      const value = monthly.get(key);
      if (value === undefined) return { key, label, value, background: null };
      total *= 1 + value / 100;
      const alpha = 0.14 + (Math.abs(value) / max) * 0.5;
      const background =
        value >= 0
          ? `color-mix(in srgb, var(--green) ${alpha * 100}%, transparent)`
          : `color-mix(in srgb, var(--red) ${alpha * 100}%, transparent)`;
      return { key, label, value, background };
    });
    return { year, cells, totalPct: (total - 1) * 100 };
  });

  return (
    <>
      <div className="bt-heatmap-scroll">
        <table className="bt-heatmap">
          <thead>
            <tr>
              <th />
              {monthLabels.map((label) => (
                <th key={label}>{label}</th>
              ))}
              <th className="total">{t("bt.chart.total")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map(({ year, cells, totalPct }) => (
              <tr key={year}>
                <td className="year">{year}</td>
                {cells.map((cell) => (
                  <td
                    key={cell.key}
                    className={cell.value === undefined ? "na" : undefined}
                    style={cell.background ? { background: cell.background } : undefined}
                    title={
                      cell.value === undefined
                        ? undefined
                        : `${cell.value.toFixed(2)}%`
                    }
                  >
                    {cell.value === undefined ? "·" : cell.value.toFixed(1)}
                  </td>
                ))}
                <td className={totalPct >= 0 ? "pos total" : "neg total"}>
                  {totalPct.toFixed(1)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="bt-heatmap-mobile">
        {rows.map(({ year, cells, totalPct }) => (
          <section className="bt-heatmap-year" key={year}>
            <header className="bt-heatmap-year-head">
              <b>{year}</b>
              <span className={totalPct >= 0 ? "pos" : "neg"}>
                {totalPct.toFixed(1)}%
              </span>
            </header>
            <div className="bt-heatmap-months">
              {cells.map((cell) => (
                <div
                  key={cell.key}
                  className={`bt-heatmap-month${
                    cell.value === undefined ? " is-na" : ""
                  }`}
                  style={cell.background ? { background: cell.background } : undefined}
                >
                  <small>{cell.label}</small>
                  <b>
                    {cell.value === undefined
                      ? "·"
                      : `${cell.value > 0 ? "+" : ""}${cell.value.toFixed(1)}`}
                  </b>
                </div>
              ))}
            </div>
          </section>
        ))}
      </div>
    </>
  );
}

export function PnlHistogram({
  buckets,
  average,
}: {
  buckets: BacktestPnlBucket[];
  average?: number;
}) {
  if (!buckets.length) return <div className="bt-empty">—</div>;
  const max = Math.max(...buckets.map((bucket) => bucket.count), 1);
  return (
    <div className="bt-hist-wrap">
      <div className="bt-hist">
        {buckets.map((bucket) => (
          <div
            key={`${bucket.fromPct}`}
            className="bt-hist-bar"
            title={`${bucket.fromPct.toFixed(1)}…${bucket.toPct.toFixed(1)}%: ${bucket.count}`}
          >
            <span>{bucket.count || ""}</span>
            <i
              className={bucket.toPct <= 0 ? "is-loss" : "is-profit"}
              style={{ height: `${(bucket.count / max) * 100}%` }}
            />
          </div>
        ))}
      </div>
      <div className="bt-hist-axis">
        {buckets.map((bucket, index) => (
          <span key={`${bucket.fromPct}-label`}>
            {index % 2 === 0 ? bucket.fromPct.toFixed(1).replace(".0", "") : ""}
          </span>
        ))}
      </div>
      {average !== undefined && Number.isFinite(average) && (
        <div className="bt-hist-stats">
          <span>{`${average >= 0 ? "+" : ""}${average.toFixed(2)}%`}</span>
        </div>
      )}
    </div>
  );
}
