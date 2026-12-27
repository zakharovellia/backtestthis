import {
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  type ReactNode,
  type Ref,
} from "react";
import {
  BarSeries,
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
  LineStyle,
  LineType,
  createSeriesMarkers,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type Logical,
  type MouseEventParams,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import type { Quote } from "@/api/quotes";
import { FitIcon, MaximizeIcon, MinimizeIcon } from "@/components/Icons";
import {
  createThemedChart,
  priceFormatterFor,
  resizeCanvas,
  toTimestamp,
  type PriceSeriesApi,
} from "@/components/lwcChart";
import { useI18n } from "@/i18n/I18nContext";
import { useSettings } from "@/settings/SettingsContext";
import type { CandlePalette, ChartStyle } from "@/settings/settings";
import { timeZoneFor } from "@/utils/time";
import {
  CHART_COLORS,
  SESSION_TIME_ZONE,
  candleColors,
  floorIndex,
  logicalToTime,
  roundToPrecision,
  timeToLogical,
  type LevelLines,
  type Timeframe,
} from "./dayData";
import { oscillatorPaneHeight, paneAssignments } from "./graphIndicators";
import type { GraphLine, GraphSeriesRender } from "./graphIndicators";
import { parseWaveSegments, waveLines, type WavePoint } from "../backtest/backtestResult";
import {
  createDrawingId,
  type Drawing,
  type DrawingPoint,
  type DrawingTool,
  type LevelDrawing,
  type SegmentDrawing,
} from "./drawings";

export interface ChartSync {
  time: number;
  span: number;
}

export interface PriceChartHandle {
  setSync: (sync: ChartSync | null) => void;
}

export type ChartView =
  | { key: string; kind: "last"; bars: number }
  | { key: string; kind: "from"; time: string | null }
  | { key: string; kind: "fit" };

export type ChartStatus = "idle" | "loading" | "ready" | "empty" | "error";

export interface PriceChartMarker {
  time: string;
  position: "aboveBar" | "belowBar" | "inBar";
  shape: "arrowUp" | "arrowDown" | "circle" | "square";
  color: string;
  text: string;
}

export interface TradePriceLevel {
  id: string;
  price: number;
  color: string;
  title: string;
  lineStyle?: "solid" | "dashed" | "dotted";
}

interface PriceChartProps {
  ref?: Ref<PriceChartHandle>;
  pane: Timeframe;
  badge: string;
  title: string;
  caption: string;
  quotes: Quote[];
  graphSeries: GraphSeriesRender[];
  priorLevels: LevelLines | null;
  sharedLevels: LevelDrawing[];
  drawings: Drawing[];
  markers?: PriceChartMarker[];
  tradeLevels?: TradePriceLevel[];
  tool: DrawingTool;
  band: { from: string; to: string } | null;
  view: ChartView;
  precision: number;
  expanded: boolean;
  status: ChartStatus;
  statusText: string;
  headerExtra?: ReactNode;
  onToggleExpand: () => void;
  onOpenBar?: (barTime: string) => void;
  onAddLevel: (price: number) => void;
  onAddSegment: (drawing: SegmentDrawing) => void;
  onErase: (drawingId: string) => void;
  onHover: (time: number | null) => void;
  onIndicatorMenu?: (instanceId: string, anchor: HTMLElement) => void;
}

type BadgeRender = GraphSeriesRender & {
  badge?: string;
  badgeTitle?: string;
  badgeState?: "auto" | "pinned" | "warn" | "muted";
  valueText?: string;
};

const LEVEL_COLOR = CHART_COLORS.orange;
const TREND_COLOR = CHART_COLORS.teal;
const HOT_COLOR = CHART_COLORS.red;
const ZONE_FILL = "rgba(191, 90, 242, 0.13)";
const ZONE_STROKE = "rgba(191, 90, 242, 0.75)";
const HOT_FILL = "rgba(255, 69, 58, 0.16)";
const HOT_STROKE = "rgba(255, 69, 58, 0.8)";
const BAND_TOP = "rgba(10, 132, 255, 0.15)";
const BAND_BOTTOM = "rgba(10, 132, 255, 0.04)";
const BAND_EDGE = "rgba(10, 132, 255, 0.5)";
const SYNC_FILL = "rgba(255, 255, 255, 0.055)";
const SYNC_LINE = "rgba(255, 255, 255, 0.32)";
const PENDING_RING = "rgba(255, 255, 255, 0.8)";
const AXIS_LABEL_TEXT = "rgba(0, 0, 0, 0.86)";
const PRIOR_LEVELS = [
  ["pdh", CHART_COLORS.red],
  ["pdl", CHART_COLORS.green],
  ["pdc", CHART_COLORS.gray],
] as const;

function volumeColor(palette: CandlePalette, up: boolean): string {
  const colors = candleColors(palette);
  const color = up ? colors.up : colors.down;
  return color.startsWith("#") ? `${color}42` : color;
}

function addPriceSeries(
  chart: IChartApi,
  chartStyle: ChartStyle,
  palette: CandlePalette,
): PriceSeriesApi {
  const colors = candleColors(palette);
  if (chartStyle === "line") {
    return chart.addSeries(LineSeries, {
      color: CHART_COLORS.blue,
      lineWidth: 2,
      priceLineVisible: false,
    });
  }
  if (chartStyle === "bars") {
    return chart.addSeries(BarSeries, {
      upColor: colors.up,
      downColor: colors.down,
      thinBars: true,
      priceLineVisible: false,
    });
  }
  return chart.addSeries(CandlestickSeries, {
    upColor: colors.up,
    downColor: colors.down,
    borderVisible: false,
    wickUpColor: colors.up,
    wickDownColor: colors.down,
    priceLineVisible: false,
  });
}

function distanceToSegment(
  px: number,
  py: number,
  x1: number,
  y1: number,
  x2: number,
  y2: number,
): number {
  const dx = x2 - x1;
  const dy = y2 - y1;
  if (dx === 0 && dy === 0) return Math.hypot(px - x1, py - y1);
  const t = Math.max(
    0,
    Math.min(1, ((px - x1) * dx + (py - y1) * dy) / (dx * dx + dy * dy)),
  );
  return Math.hypot(px - (x1 + t * dx), py - (y1 + t * dy));
}

function escapeHtml(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function normalizeBars(
  quotes: Quote[],
): Array<{ time: UTCTimestamp; quote: Quote }> {
  const byTime = new Map<number, Quote>();
  for (const quote of quotes) {
    const time = toTimestamp(quote.datetime);
    if (!Number.isFinite(time)) continue;
    byTime.set(time, quote);
  }
  return [...byTime.entries()]
    .sort(([left], [right]) => left - right)
    .map(([time, quote]) => ({ time: time as UTCTimestamp, quote }));
}

export function PriceChart(props: PriceChartProps) {
  const {
    ref,
    pane,
    badge,
    title,
    caption,
    quotes,
    graphSeries,
    priorLevels,
    sharedLevels,
    drawings,
    markers,
    tradeLevels,
    tool,
    band,
    view,
    precision,
    expanded,
    status,
    statusText,
    headerExtra,
    onToggleExpand,
  } = props;
  const { t, locale } = useI18n();
  const { settings } = useSettings();
  const timeZone = timeZoneFor(settings.timezone);
  const chartTimeZone = pane === "D1" ? SESSION_TIME_ZONE : timeZone;

  const containerRef = useRef<HTMLDivElement | null>(null);
  const bgRef = useRef<HTMLCanvasElement | null>(null);
  const fgRef = useRef<HTMLCanvasElement | null>(null);
  const legendRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const priceRef = useRef<PriceSeriesApi | null>(null);
  const volumeRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const graphLineRefs = useRef(new Map<string, ISeriesApi<"Line">>());
  const graphHistogramRefs = useRef(new Map<string, ISeriesApi<"Histogram">>());
  const waveLineRefs = useRef(new Map<string, ISeriesApi<"Line">>());
  const priorLinesRef = useRef<IPriceLine[]>([]);
  const tradeLinesRef = useRef<IPriceLine[]>([]);
  const levelLinesRef = useRef(new Map<string, IPriceLine>());
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const appliedViewRef = useRef("");
  const barsRef = useRef<Quote[]>([]);
  const timesRef = useRef<number[]>([]);
  const visibleWavePricesRef = useRef<number[]>([]);
  const graphMapsRef = useRef(new Map<string, Map<number, number>>());
  const hoverRef = useRef<{ x: number; y: number } | null>(null);
  const hoverIndexRef = useRef<number | null>(null);
  const pendingRef = useRef<DrawingPoint | null>(null);
  const syncRef = useRef<ChartSync | null>(null);
  const frameRef = useRef(0);

  const propsRef = useRef(props);
  propsRef.current = props;
  const volumeVisibleRef = useRef(settings.volume);
  volumeVisibleRef.current = settings.volume;

  const formats = useMemo(
    () => ({
      price: priceFormatterFor(locale, precision),
      volume: new Intl.NumberFormat(locale, {
        notation: "compact",
        maximumFractionDigits: 2,
      }),
      percent: new Intl.NumberFormat(locale, {
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
        signDisplay: "exceptZero",
      }),
    }),
    [locale, precision],
  );
  const formatsRef = useRef(formats);
  formatsRef.current = formats;

  const barSpacing = (): number => {
    const timeScale = chartRef.current?.timeScale();
    if (!timeScale) return 6;
    const first = timeScale.logicalToCoordinate(0 as Logical);
    const second = timeScale.logicalToCoordinate(1 as Logical);
    return first !== null && second !== null ? Math.abs(second - first) : 6;
  };

  const xOfLogical = (logical: number): number | null => {
    const timeScale = chartRef.current?.timeScale();
    if (!timeScale || !Number.isFinite(logical)) return null;
    const lo = Math.floor(logical);
    const hi = Math.ceil(logical);
    const xLo = timeScale.logicalToCoordinate(lo as Logical);
    if (lo === hi || xLo === null) return xLo;
    const xHi = timeScale.logicalToCoordinate(hi as Logical);
    if (xHi === null) return xLo;
    return xLo + (xHi - xLo) * (logical - lo);
  };

  const xOfTime = (iso: string): number | null => {
    const logical = timeToLogical(timesRef.current, toTimestamp(iso));
    return logical === null ? null : xOfLogical(logical);
  };

  const pointAt = (x: number, y: number): DrawingPoint | null => {
    const chart = chartRef.current;
    const series = priceRef.current;
    if (!chart || !series) return null;
    const price = series.coordinateToPrice(y);
    const logical = chart.timeScale().coordinateToLogical(x);
    if (price === null || logical === null) return null;
    const time = logicalToTime(timesRef.current, logical);
    if (time === null || !Number.isFinite(time)) return null;
    return {
      time: new Date(Math.round(time) * 1000).toISOString(),
      price: roundToPrecision(price, propsRef.current.precision),
    };
  };

  const levelDrawings = (): LevelDrawing[] => [
    ...propsRef.current.sharedLevels,
    ...propsRef.current.drawings.filter(
      (drawing): drawing is LevelDrawing => drawing.kind === "level",
    ),
  ];

  const hitTest = (x: number, y: number): string | null => {
    const series = priceRef.current;
    if (!series) return null;
    for (const level of levelDrawings()) {
      const levelY = series.priceToCoordinate(level.price);
      if (levelY !== null && Math.abs(levelY - y) < 6) return level.id;
    }
    const segments = propsRef.current.drawings;
    for (let index = segments.length - 1; index >= 0; index -= 1) {
      const drawing = segments[index];
      if (drawing.kind === "level") continue;
      const x1 = xOfTime(drawing.from.time);
      const y1 = series.priceToCoordinate(drawing.from.price);
      const x2 = xOfTime(drawing.to.time);
      const y2 = series.priceToCoordinate(drawing.to.price);
      if (x1 === null || y1 === null || x2 === null || y2 === null) continue;
      if (drawing.kind === "trend") {
        if (distanceToSegment(x, y, x1, y1, x2, y2) < 7) return drawing.id;
        continue;
      }
      if (
        x >= Math.min(x1, x2) - 4 &&
        x <= Math.max(x1, x2) + 4 &&
        y >= Math.min(y1, y2) - 4 &&
        y <= Math.max(y1, y2) + 4
      ) {
        return drawing.id;
      }
    }
    return null;
  };

  const drawSegment = (
    context: CanvasRenderingContext2D,
    drawing: { kind: "trend" | "zone"; from: DrawingPoint; to: DrawingPoint },
    preview: boolean,
    hot: boolean,
  ) => {
    const series = priceRef.current;
    if (!series) return;
    const x1 = xOfTime(drawing.from.time);
    const y1 = series.priceToCoordinate(drawing.from.price);
    const x2 = xOfTime(drawing.to.time);
    const y2 = series.priceToCoordinate(drawing.to.price);
    if (x1 === null || y1 === null || x2 === null || y2 === null) return;
    if (Math.abs(x1) > 1e5 || Math.abs(x2) > 1e5) return;
    context.lineWidth = 1.6;
    context.setLineDash(preview ? [5, 4] : []);
    if (drawing.kind === "trend") {
      const color = hot ? HOT_COLOR : TREND_COLOR;
      context.strokeStyle = color;
      context.beginPath();
      context.moveTo(x1, y1);
      context.lineTo(x2, y2);
      context.stroke();
      context.setLineDash([]);
      context.fillStyle = color;
      for (const [x, y] of [
        [x1, y1],
        [x2, y2],
      ]) {
        context.beginPath();
        context.arc(x, y, 3, 0, Math.PI * 2);
        context.fill();
      }
      return;
    }
    const left = Math.min(x1, x2);
    const top = Math.min(y1, y2);
    const width = Math.abs(x2 - x1);
    const height = Math.abs(y2 - y1);
    context.fillStyle = hot ? HOT_FILL : ZONE_FILL;
    context.fillRect(left, top, width, height);
    context.strokeStyle = hot ? HOT_STROKE : ZONE_STROKE;
    context.strokeRect(
      Math.round(left) + 0.5,
      Math.round(top) + 0.5,
      Math.round(width),
      Math.round(height),
    );
    context.setLineDash([]);
  };

  const draw = () => {
    frameRef.current = 0;
    const chart = chartRef.current;
    const series = priceRef.current;
    const container = containerRef.current;
    const bg = bgRef.current;
    const fg = fgRef.current;
    if (!chart || !series || !container || !bg || !fg) return;
    const width = container.clientWidth;
    const height = container.clientHeight;
    const bgContext = resizeCanvas(bg, width, height);
    const fgContext = resizeCanvas(fg, width, height);
    const times = timesRef.current;
    if (!bgContext || !fgContext || !times.length || !width || !height) return;
    const paneWidth = width - chart.priceScale("right").width();
    const paneHeight = height - chart.timeScale().height();
    const rawPriceHeight = chart.paneSize(0).height;
    const pricePaneHeight =
      rawPriceHeight > 0 ? Math.min(paneHeight, rawPriceHeight) : paneHeight;
    for (const context of [bgContext, fgContext]) {
      context.save();
      context.beginPath();
      context.rect(0, 0, paneWidth, paneHeight);
      context.clip();
    }
    const spacing = barSpacing();
    const state = propsRef.current;

    if (state.band) {
      const first = floorIndex(times, toTimestamp(state.band.from));
      const last = floorIndex(times, toTimestamp(state.band.to));
      const a = first >= 0 ? xOfLogical(first) : null;
      const b = last >= 0 ? xOfLogical(last) : null;
      if (a !== null && b !== null) {
        const left = a - spacing / 2;
        const right = b + spacing / 2;
        const gradient = bgContext.createLinearGradient(0, 0, 0, paneHeight);
        gradient.addColorStop(0, BAND_TOP);
        gradient.addColorStop(1, BAND_BOTTOM);
        bgContext.fillStyle = gradient;
        bgContext.fillRect(left, 0, right - left, paneHeight);
        bgContext.fillStyle = BAND_EDGE;
        bgContext.fillRect(left, 0, 1, paneHeight);
        bgContext.fillRect(right - 1, 0, 1, paneHeight);
      }
    }

    const sync = syncRef.current;
    if (sync) {
      const targetSpan =
        state.pane === "D1"
          ? 86400
          : state.pane === "H1"
            ? 3600
            : state.badge === "M15"
              ? 900
              : state.badge === "M5"
                ? 300
                : 60;
      const rangeStart = times[0];
      const rangeEnd = times[times.length - 1] + targetSpan;
      if (sync.time < rangeEnd && sync.time + sync.span > rangeStart) {
        const first = floorIndex(times, sync.time);
        const last = floorIndex(times, sync.time + sync.span - 1);
        const a = last >= 0 ? xOfLogical(Math.max(first, 0)) : null;
        const b = last >= 0 ? xOfLogical(last) : null;
        if (a !== null && b !== null) {
          const left = a - spacing / 2;
          const right = b + spacing / 2;
          bgContext.fillStyle = SYNC_FILL;
          bgContext.fillRect(left, 0, Math.max(1, right - left), paneHeight);
          fgContext.strokeStyle = SYNC_LINE;
          fgContext.setLineDash([3, 3]);
          fgContext.lineWidth = 1;
          const lineX = Math.round(left) + 0.5;
          fgContext.beginPath();
          fgContext.moveTo(lineX, 0);
          fgContext.lineTo(lineX, paneHeight);
          fgContext.stroke();
          fgContext.setLineDash([]);
        }
      }
    }

    fgContext.save();
    fgContext.beginPath();
    fgContext.rect(0, 0, paneWidth, pricePaneHeight);
    fgContext.clip();

    const hover = hoverRef.current;
    const hotId =
      state.tool === "eraser" && hover ? hitTest(hover.x, hover.y) : null;

    // Crisp 2D Canvas rendering for Krechetov / wave segments:
    // Draws exact diagonal lines (p1-p2 entry line, p1-n2 neck line, zigzag p1-n1-p2-n2,
    // trigger line, and pivot labels) without distorting LightweightCharts's time axis.
    const drawWaveCanvasLine = (
      points: WavePoint[],
      color: string,
      lineWidth: number,
      dash: number[],
      drawDots: boolean,
      labels?: string[],
    ) => {
      if (points.length < 2) return;
      const minBarTime = times[0];
      const maxBarTime = times[times.length - 1];
      const raw: Array<{ t: number; p: number; label?: string }> = [];
      for (let i = 0; i < points.length; i += 1) {
        const t = toTimestamp(points[i].time);
        const p = points[i].price;
        if (!Number.isFinite(t) || !Number.isFinite(p)) continue;
        raw.push({ t, p, label: labels?.[i] });
      }
      if (raw.length < 2) return;
      fgContext.save();
      fgContext.strokeStyle = color;
      fgContext.lineWidth = lineWidth;
      fgContext.setLineDash(dash);
      for (let i = 0; i + 1 < raw.length; i += 1) {
        let t0 = raw[i].t;
        let p0 = raw[i].p;
        let t1 = raw[i + 1].t;
        let p1 = raw[i + 1].p;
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
        const x0 = l0 !== null ? xOfLogical(l0) : null;
        const x1 = l1 !== null ? xOfLogical(l1) : null;
        const y0 = series.priceToCoordinate(p0);
        const y1 = series.priceToCoordinate(p1);
        if (x0 === null || x1 === null || y0 === null || y1 === null) continue;
        fgContext.beginPath();
        fgContext.moveTo(x0, y0);
        fgContext.lineTo(x1, y1);
        fgContext.stroke();
      }
      fgContext.setLineDash([]);
      if (drawDots) {
        fgContext.fillStyle = color;
        fgContext.font = "600 10px ui-monospace, SFMono-Regular, Menlo, monospace";
        for (const pt of raw) {
          if (pt.t < minBarTime || pt.t > maxBarTime) continue;
          const logical = timeToLogical(times, pt.t);
          const x = logical !== null ? xOfLogical(logical) : null;
          const y = series.priceToCoordinate(pt.p);
          if (x === null || y === null) continue;
          fgContext.beginPath();
          fgContext.arc(x, y, 3.2, 0, Math.PI * 2);
          fgContext.fill();
          if (pt.label) {
            fgContext.fillStyle = "#ffffff";
            fgContext.fillText(pt.label, x + 5, y - 5);
            fgContext.fillStyle = color;
          }
        }
      }
      fgContext.restore();
    };

    for (const render of state.graphSeries) {
      if (!render.segments.length) continue;
      for (const segment of parseWaveSegments(render.segments).slice(-60)) {
        const lines = waveLines(segment);
        const isShort = segment.side === "short";
        const waveColor = isShort ? "#ff9f0a" : "#0a84ff";
        const neckColor = "#32d2ff";
        const zigColor = "rgba(180, 192, 212, 0.75)";
        // Zigzag p1 → n1 → p2 → n2 with pivot markers & labels.
        const zigLabels = [
          segment.p1,
          segment.n1,
          segment.p2,
          segment.n2,
        ].map((_, i) => (["p1", "n1", "p2", "n2"][i]));
        drawWaveCanvasLine(lines.zigzag, zigColor, 1.4, [], true, zigLabels);
        // Entry line p1 → p2 → ended_at (bold dashed).
        drawWaveCanvasLine(lines.wave, waveColor, 2.2, [6, 4], false);
        // Neck / beak target line p1 → n2 → ended_at (bold dotted).
        drawWaveCanvasLine(lines.neck, neckColor, 2.0, [3, 3], false);
        // Trigger level (if break mode).
        if (lines.trigger.length >= 2) {
          drawWaveCanvasLine(lines.trigger, "#ffd60a", 1.5, [2, 3], false);
        }
      }
    }

    // Generic indicator drawings (e.g. Krechetov beak rays & zigzag from indicator-runtime).
    const minBarTime = times[0];
    const maxBarTime = times[times.length - 1];
    for (const render of state.graphSeries) {
      const items = render.drawings ?? [];
      if (!items.length) continue;
      const visibleItems = items.filter((item) => {
        if (!Number.isFinite(item.t1_ms) || !Number.isFinite(item.p1)) return false;
        if (!Number.isFinite(item.t2_ms) || !Number.isFinite(item.p2)) return false;
        const tMin = Math.min(item.t1_ms, item.t2_ms) / 1000;
        const tMax = Math.max(item.t1_ms, item.t2_ms) / 1000;
        return tMax >= minBarTime && tMin <= maxBarTime;
      });
      for (const item of visibleItems.slice(-400)) {
        const dash =
          item.style === "dashed"
            ? [6, 4]
            : item.style === "dotted"
              ? [3, 3]
              : [];
        const color = item.color || "#64d2ff";
        const width = item.style === "dashed" ? 2.2 : item.style === "dotted" ? 2.0 : 1.5;
        const t1Iso = new Date(item.t1_ms).toISOString();
        const t2Iso = new Date(item.t2_ms).toISOString();
        const showLabel = Boolean(item.label);
        drawWaveCanvasLine(
          [
            { time: t1Iso, price: item.p1 },
            { time: t2Iso, price: item.p2 },
          ],
          color,
          width,
          dash,
          showLabel,
          showLabel ? [item.label ?? "", ""] : undefined,
        );
      }
    }

    for (const drawing of state.drawings) {
      if (drawing.kind === "level") continue;
      drawSegment(fgContext, drawing, false, drawing.id === hotId);
    }
    if (hotId) {
      const level = levelDrawings().find((item) => item.id === hotId);
      const levelY = level ? series.priceToCoordinate(level.price) : null;
      if (levelY !== null) {
        fgContext.strokeStyle = HOT_COLOR;
        fgContext.lineWidth = 2;
        fgContext.beginPath();
        fgContext.moveTo(0, Math.round(levelY) + 0.5);
        fgContext.lineTo(paneWidth, Math.round(levelY) + 0.5);
        fgContext.stroke();
      }
    }

    const pending = pendingRef.current;
    if (pending) {
      if (hover && (state.tool === "trend" || state.tool === "zone")) {
        const target = pointAt(hover.x, hover.y);
        if (target)
          drawSegment(
            fgContext,
            { kind: state.tool, from: pending, to: target },
            true,
            false,
          );
      }
      const x = xOfTime(pending.time);
      const y = series.priceToCoordinate(pending.price);
      if (x !== null && y !== null) {
        fgContext.beginPath();
        fgContext.arc(x, y, 4, 0, Math.PI * 2);
        fgContext.fillStyle = state.tool === "zone" ? ZONE_STROKE : TREND_COLOR;
        fgContext.fill();
        fgContext.strokeStyle = PENDING_RING;
        fgContext.lineWidth = 1;
        fgContext.stroke();
      }
    }

    fgContext.restore();
    bgContext.restore();
    fgContext.restore();
  };

  const scheduleDraw = () => {
    if (frameRef.current) return;
    frameRef.current = requestAnimationFrame(() => handlersRef.current.draw());
  };

  const renderLegend = () => {
    const element = legendRef.current;
    if (!element) return;
    const state = propsRef.current;
    const bars = barsRef.current;
    if (!bars.length) {
      element.innerHTML = "";
      return;
    }
    const hovered = hoverIndexRef.current;
    const index =
      hovered !== null && hovered >= 0 && hovered < bars.length
        ? hovered
        : bars.length - 1;
    const bar = bars[index];
    const base = index > 0 ? bars[index - 1].close : bar.open;
    const change = base ? (bar.close / base - 1) * 100 : 0;
    const format = formatsRef.current;
    const tone = bar.close >= bar.open ? "pos" : "neg";
    const changeTone = change > 0 ? "pos" : change < 0 ? "neg" : "";
    const cells = (
      [
        ["O", bar.open],
        ["H", bar.high],
        ["L", bar.low],
        ["C", bar.close],
      ] as const
    )
      .map(
        ([label, value]) =>
          `<span>${label} <b class="${tone}">${escapeHtml(format.price(value))}</b></span>`,
      )
      .join("");
    const volume = volumeVisibleRef.current
      ? `<span>V <b>${escapeHtml(format.volume.format(bar.volume))}</b></span>`
      : "";
    let html = `<div class="lg-row">${cells}<span class="${changeTone}">${escapeHtml(
      `${format.percent.format(change)}%`,
    )}</span>${volume}</div>`;
    const time = timesRef.current[index];
    const pills: string[] = [];
    for (const source of state.graphSeries) {
      const render: BadgeRender = source;
      const badgeClass =
        render.badgeState === "pinned"
          ? "is-pinned"
          : render.badgeState === "warn"
            ? "is-warn"
            : render.badgeState === "muted"
              ? "is-muted"
              : "auto-ghost";
      const badge = render.badge
        ? `<span class="lg-tf ${badgeClass}">${escapeHtml(render.badge)}</span>`
        : "";
      const attrs = render.badge
        ? ` data-ind="${escapeHtml(render.instanceId)}"${
            render.badgeTitle ? ` title="${escapeHtml(render.badgeTitle)}"` : ""
          }`
        : "";
      const entries = render.histogram
        ? [...render.lines, render.histogram]
        : render.lines;
      if (!entries.length) {
        if (!badge) continue;
        pills.push(
          `<span class="lg-ind is-tf is-off"${attrs}>${badge}${escapeHtml(
            render.label,
          )} <b>${escapeHtml(render.valueText ?? "—")}</b></span>`,
        );
        continue;
      }
      entries.forEach((line, lineIndex) => {
        const value = graphMapsRef.current
          .get(`${render.instanceId}:${line.key}`)
          ?.get(time);
        const label =
          line.label === render.label ? render.label : `${render.label} ${line.label}`;
        const first = lineIndex === 0;
        pills.push(
          `<span class="lg-ind${first && badge ? " is-tf" : ""}"${
            first ? attrs : ""
          }><i style="background:${escapeHtml(
            line.color,
          )}"></i>${first ? badge : ""}${escapeHtml(label)} <b>${
            value === undefined ? "—" : escapeHtml(format.price(value))
          }</b></span>`,
        );
      });
    }
    if (pills.length) {
      html += `<div class="lg-row">${pills.join("")}</div>`;
    }
    element.innerHTML = html;
  };

  const applyView = () => {
    const chart = chartRef.current;
    const state = propsRef.current;
    const count = timesRef.current.length;
    if (!chart || !count) return;
    const timeScale = chart.timeScale();
    if (state.view.kind === "fit") {
      timeScale.fitContent();
      return;
    }
    if (state.view.kind === "last") {
      timeScale.setVisibleLogicalRange({
        from: Math.max(-2, count - state.view.bars),
        to: count - 1 + 4,
      });
      return;
    }
    const start = state.view.time
      ? floorIndex(timesRef.current, toTimestamp(state.view.time))
      : -1;
    if (start < 0) {
      timeScale.fitContent();
      return;
    }
    timeScale.setVisibleLogicalRange({ from: start - 1, to: count - 1 + 4 });
  };

  const syncSeries = () => {
    const chart = chartRef.current;
    const series = priceRef.current;
    if (!chart || !series) return;
    const state = propsRef.current;
    const bars = normalizeBars(state.quotes);

    barsRef.current = bars.map((entry) => entry.quote);
    timesRef.current = bars.map((entry) => entry.time);
    series.applyOptions({
      priceFormat: {
        type: "price",
        precision: state.precision,
        minMove: 1 / 10 ** state.precision,
      },
    });
    chart.applyOptions({
      localization: { priceFormatter: formatsRef.current.price },
    });

    if (settings.chartStyle === "line") {
      series.setData(
        bars.map(({ time, quote }) => ({
          time,
          value: quote.close,
        })),
      );
    } else {
      series.setData(
        bars.map(({ time, quote }) => ({
          time,
          open: quote.open,
          high: quote.high,
          low: quote.low,
          close: quote.close,
        })),
      );
    }

    volumeRef.current?.setData(
      bars.map(({ time, quote }) => ({
        time,
        value: quote.volume,
        color: volumeColor(settings.candlePalette, quote.close >= quote.open),
      })),
    );

    const wantedGraph = new Set<string>();
    const paneByInstance = paneAssignments(state.graphSeries);
    const graphMaps = new Map<string, Map<number, number>>();
    const applyPoints = (line: GraphLine) => {
      const values = new Map<number, number>();
      for (const point of line.points) {
        const time = toTimestamp(point.datetime);
        if (!Number.isFinite(time) || !Number.isFinite(point.value)) continue;
        values.set(time, point.value);
      }
      const data = [...values.entries()]
        .sort(([left], [right]) => left - right)
        .map(([time, value]) => ({ time: time as UTCTimestamp, value }));
      return { values, data };
    };
    for (const render of state.graphSeries) {
      const paneIndex = paneByInstance.get(render.instanceId) ?? 0;
      for (const line of render.lines) {
        const id = `${render.instanceId}:${line.key}`;
        wantedGraph.add(id);
        let target = graphLineRefs.current.get(id);
        if (!target) {
          target = chart.addSeries(
            LineSeries,
            {
              color: line.color,
              lineWidth: 1,
              lineType: render.step ? LineType.WithSteps : LineType.Simple,
              priceLineVisible: false,
              lastValueVisible: false,
              crosshairMarkerVisible: false,
            },
            paneIndex,
          );
          graphLineRefs.current.set(id, target);
        } else {
          target.applyOptions({
            color: line.color,
            lineType: render.step ? LineType.WithSteps : LineType.Simple,
          });
          if (target.getPane().paneIndex() !== paneIndex)
            target.moveToPane(paneIndex);
        }
        const { values, data } = applyPoints(line);
        target.setData(data);
        graphMaps.set(id, values);
      }
      if (render.histogram) {
        const id = `${render.instanceId}:${render.histogram.key}`;
        wantedGraph.add(id);
        let target = graphHistogramRefs.current.get(id);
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
          graphHistogramRefs.current.set(id, target);
        } else {
          target.applyOptions({ color: render.histogram.color });
          if (target.getPane().paneIndex() !== paneIndex)
            target.moveToPane(paneIndex);
        }
        const { values, data } = applyPoints(render.histogram);
        target.setData(data);
        graphMaps.set(id, values);
      }
    }
    for (const [id, target] of graphLineRefs.current) {
      if (!wantedGraph.has(id)) {
        chart.removeSeries(target);
        graphLineRefs.current.delete(id);
      }
    }
    for (const [id, target] of graphHistogramRefs.current) {
      if (!wantedGraph.has(id)) {
        chart.removeSeries(target);
        graphHistogramRefs.current.delete(id);
      }
    }
    // Wave segments are rendered directly on the 2D foreground canvas (`draw()`),
    // so clean up any legacy wave LineSeries if present, and record visible wave
    // prices so the price scale autoscale keeps both entry and neck lines in view.
    for (const [id, target] of waveLineRefs.current) {
      chart.removeSeries(target);
      waveLineRefs.current.delete(id);
    }
    const wavePrices: number[] = [];
    if (timesRef.current.length) {
      const minBarTime = timesRef.current[0];
      const maxBarTime = timesRef.current[timesRef.current.length - 1];
      for (const render of state.graphSeries) {
        if (!render.segments.length) continue;
        for (const segment of parseWaveSegments(render.segments).slice(-60)) {
          const lines = waveLines(segment);
          for (const poly of [lines.wave, lines.neck]) {
            for (let i = 0; i + 1 < poly.length; i += 1) {
              let t0 = Number(toTimestamp(poly[i].time));
              let p0 = poly[i].price;
              let t1 = Number(toTimestamp(poly[i + 1].time));
              let p1 = poly[i + 1].price;
              if (!Number.isFinite(t0) || !Number.isFinite(t1) || !Number.isFinite(p0) || !Number.isFinite(p1)) {
                continue;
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
              wavePrices.push(p0, p1);
            }
          }
        }
      }
    }
    visibleWavePricesRef.current = wavePrices;
    if (wavePrices.length) {
      series.priceScale().applyOptions({ autoScale: true });
    }
    const oscillatorCount = [...paneByInstance.values()].filter(
      (index) => index > 0,
    ).length;
    const paneHeight = oscillatorPaneHeight(
      containerRef.current?.clientHeight ?? 0,
      oscillatorCount,
    );
    const panes = chart.panes();
    if (paneHeight > 0) {
      for (let index = 1; index < panes.length; index += 1)
        panes[index].setHeight(paneHeight);
    }
    graphMapsRef.current = graphMaps;

    for (const line of priorLinesRef.current) series.removePriceLine(line);
    priorLinesRef.current = [];
    if (state.priorLevels) {
      for (const [key, color] of PRIOR_LEVELS) {
        priorLinesRef.current.push(
          series.createPriceLine({
            price: state.priorLevels[key],
            color,
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            title: key.toUpperCase(),
          }),
        );
      }
    }

    for (const line of tradeLinesRef.current) series.removePriceLine(line);
    tradeLinesRef.current = [];
    if (state.tradeLevels?.length) {
      for (const level of state.tradeLevels) {
        if (!Number.isFinite(level.price)) continue;
        const lineStyle =
          level.lineStyle === "solid"
            ? LineStyle.Solid
            : level.lineStyle === "dotted"
              ? LineStyle.Dotted
              : LineStyle.Dashed;
        tradeLinesRef.current.push(
          series.createPriceLine({
            price: level.price,
            color: level.color,
            lineWidth: 1,
            lineStyle,
            axisLabelVisible: true,
            axisLabelColor: level.color,
            axisLabelTextColor: AXIS_LABEL_TEXT,
            title: level.title,
          }),
        );
      }
    }

    if (state.markers?.length && timesRef.current.length) {
      const barTimes = timesRef.current;
      const firstBar = barTimes[0];
      const lastBar = barTimes[barTimes.length - 1];
      const snapped: SeriesMarker<Time>[] = [];
      for (const marker of state.markers) {
        const target = toTimestamp(marker.time);
        if (!Number.isFinite(target)) continue;
        let idx = floorIndex(barTimes, target);
        if (idx < 0) {
          // If the marker falls inside the day/hour of the first bar, snap to it;
          // otherwise skip markers outside this pane's loaded range.
          if (firstBar - target <= 86400) idx = 0;
          else continue;
        }
        if (target - lastBar > 86400) continue;
        snapped.push({
          time: barTimes[idx] as UTCTimestamp,
          position: marker.position,
          shape: marker.shape,
          color: marker.color,
          text: marker.text,
        });
      }
      snapped.sort((a, b) => Number(a.time) - Number(b.time));
      if (!markersPluginRef.current) {
        markersPluginRef.current = createSeriesMarkers(series, snapped);
      } else {
        markersPluginRef.current.setMarkers(snapped);
      }
    } else if (markersPluginRef.current) {
      markersPluginRef.current.setMarkers([]);
    }

    const levels = levelDrawings();
    const wanted = new Map(levels.map((level) => [level.id, level]));
    for (const [id, line] of levelLinesRef.current) {
      if (!wanted.has(id)) {
        series.removePriceLine(line);
        levelLinesRef.current.delete(id);
      }
    }
    for (const level of levels) {
      if (levelLinesRef.current.has(level.id)) continue;
      levelLinesRef.current.set(
        level.id,
        series.createPriceLine({
          price: level.price,
          color: LEVEL_COLOR,
          lineWidth: 1,
          lineStyle: LineStyle.LargeDashed,
          axisLabelVisible: true,
          axisLabelColor: LEVEL_COLOR,
          axisLabelTextColor: AXIS_LABEL_TEXT,
          title: "",
        }),
      );
    }

    if (!bars.length) {
      appliedViewRef.current = "";
    } else if (appliedViewRef.current !== state.view.key) {
      appliedViewRef.current = state.view.key;
      applyView();
    }
    renderLegend();
    scheduleDraw();
  };

  const handleClick = (param: MouseEventParams) => {
    const state = propsRef.current;
    if (!param.point) return;
    if (state.tool === "cursor") {
      if (state.pane === "D1" && state.onOpenBar) {
        const index = indexOf(param);
        if (index !== null && barsRef.current[index])
          state.onOpenBar(barsRef.current[index].datetime);
      }
      return;
    }
    if (param.paneIndex !== undefined && param.paneIndex !== 0) return;
    const series = priceRef.current;
    if (!series) return;
    const { x, y } = param.point;
    if (state.tool === "eraser") {
      const hit = hitTest(x, y);
      if (hit) state.onErase(hit);
      return;
    }
    if (state.tool === "level") {
      const price = series.coordinateToPrice(y);
      if (price !== null)
        state.onAddLevel(roundToPrecision(price, state.precision));
      return;
    }
    const point = pointAt(x, y);
    if (!point) return;
    if (!pendingRef.current) {
      pendingRef.current = point;
      scheduleDraw();
      return;
    }
    state.onAddSegment({
      id: createDrawingId(),
      kind: state.tool,
      from: pendingRef.current,
      to: point,
    });
    pendingRef.current = null;
    scheduleDraw();
  };

  const indexOf = (param: MouseEventParams): number | null => {
    const count = timesRef.current.length;
    if (!param.point || param.logical === undefined || !count) return null;
    const index = Math.round(param.logical);
    return index >= 0 && index < count ? index : null;
  };

  const handleDoubleClick = (param: MouseEventParams) => {
    const state = propsRef.current;
    if (state.tool !== "cursor") return;
    if (state.pane === "D1" && state.onOpenBar) {
      const index = indexOf(param);
      if (index !== null && barsRef.current[index])
        state.onOpenBar(barsRef.current[index].datetime);
      return;
    }
    chartRef.current?.timeScale().fitContent();
  };

  const handleMove = (param: MouseEventParams) => {
    const onPricePane =
      param.point !== undefined &&
      (param.paneIndex === undefined || param.paneIndex === 0);
    hoverRef.current = onPricePane
      ? { x: param.point!.x, y: param.point!.y }
      : null;
    const index = indexOf(param);
    hoverIndexRef.current = index;
    renderLegend();
    propsRef.current.onHover(index === null ? null : timesRef.current[index]);
    if (pendingRef.current || propsRef.current.tool === "eraser")
      scheduleDraw();
  };

  const handlersRef = useRef({
    draw,
    syncSeries,
    handleClick,
    handleDoubleClick,
    handleMove,
  });
  handlersRef.current = {
    draw,
    syncSeries,
    handleClick,
    handleDoubleClick,
    handleMove,
  };

  useImperativeHandle(
    ref,
    () => ({
      setSync: (sync: ChartSync | null) => {
        syncRef.current = sync;
        if (!frameRef.current) {
          frameRef.current = requestAnimationFrame(() =>
            handlersRef.current.draw(),
          );
        }
      },
    }),
    [],
  );

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    const chart = createThemedChart(container, {
      grid: settings.grid,
      crosshair: settings.crosshair,
      display: { locale, timeZone: chartTimeZone, intraday: pane !== "D1" },
    });
    chartRef.current = chart;
    priceRef.current = addPriceSeries(
      chart,
      settings.chartStyle,
      settings.candlePalette,
    );
    priceRef.current.applyOptions({
      autoscaleInfoProvider: (baseImpl: () => { priceRange: { minValue: number; maxValue: number } } | null) => {
        const base = baseImpl();
        if (!base || !base.priceRange) return base;
        let { minValue, maxValue } = base.priceRange;
        const span = Math.max(maxValue - minValue, Math.abs(maxValue) * 0.01);
        for (const price of visibleWavePricesRef.current) {
          if (price >= minValue - span * 1.5 && price <= maxValue + span * 1.5) {
            if (price < minValue) minValue = price;
            if (price > maxValue) maxValue = price;
          }
        }
        return { ...base, priceRange: { minValue, maxValue } };
      },
    });
    priceRef.current
      .priceScale()
      .applyOptions({ scaleMargins: { top: 0.14, bottom: 0.18 } });

    if (settings.volume) {
      volumeRef.current = chart.addSeries(HistogramSeries, {
        priceFormat: { type: "volume" },
        priceScaleId: "volume",
        priceLineVisible: false,
        lastValueVisible: false,
      });
      chart
        .priceScale("volume")
        .applyOptions({ scaleMargins: { top: 0.86, bottom: 0 } });
    }

    chart.subscribeClick((param) => handlersRef.current.handleClick(param));
    chart.subscribeDblClick((param) =>
      handlersRef.current.handleDoubleClick(param),
    );
    chart.subscribeCrosshairMove((param) =>
      handlersRef.current.handleMove(param),
    );
    chart.timeScale().subscribeVisibleLogicalRangeChange(() => {
      if (!frameRef.current)
        frameRef.current = requestAnimationFrame(() =>
          handlersRef.current.draw(),
        );
    });

    const resize = () => {
      chart.applyOptions({
        width: container.clientWidth,
        height: container.clientHeight,
      });
      const panes = chart.panes();
      const paneHeight = oscillatorPaneHeight(
        container.clientHeight,
        Math.max(0, panes.length - 1),
      );
      if (paneHeight > 0) {
        for (let index = 1; index < panes.length; index += 1) {
          panes[index].setHeight(paneHeight);
        }
      }
      if (!frameRef.current)
        frameRef.current = requestAnimationFrame(() =>
          handlersRef.current.draw(),
        );
    };
    const observer = new ResizeObserver(resize);
    observer.observe(container);
    resize();
    handlersRef.current.syncSeries();

    const graphLines = graphLineRefs.current;
    const graphHistograms = graphHistogramRefs.current;
    const waveLinesMap = waveLineRefs.current;
    const levelLines = levelLinesRef.current;
    return () => {
      observer.disconnect();
      if (frameRef.current) cancelAnimationFrame(frameRef.current);
      frameRef.current = 0;
      chart.remove();
      chartRef.current = null;
      priceRef.current = null;
      volumeRef.current = null;
      barsRef.current = [];
      timesRef.current = [];
      graphLines.clear();
      graphHistograms.clear();
      waveLinesMap.clear();
      graphMapsRef.current.clear();
      levelLines.clear();
      priorLinesRef.current = [];
      tradeLinesRef.current = [];
      markersPluginRef.current = null;
      appliedViewRef.current = "";
    };
  }, [
    settings.chartStyle,
    settings.volume,
    settings.grid,
    settings.crosshair,
    settings.candlePalette,
    locale,
    chartTimeZone,
    pane,
  ]);

  useEffect(() => {
    handlersRef.current.syncSeries();
  }, [
    quotes,
    graphSeries,
    priorLevels,
    sharedLevels,
    drawings,
    markers,
    tradeLevels,
    precision,
    view.key,
    band,
    formats,
  ]);

  useEffect(() => {
    pendingRef.current = null;
    if (!frameRef.current)
      frameRef.current = requestAnimationFrame(() =>
        handlersRef.current.draw(),
      );
  }, [tool, view.key]);

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || !pendingRef.current) return;
      event.preventDefault();
      pendingRef.current = null;
      if (!frameRef.current)
        frameRef.current = requestAnimationFrame(() =>
          handlersRef.current.draw(),
        );
    };
    document.addEventListener("keydown", handleKeyDown);
    return () => document.removeEventListener("keydown", handleKeyDown);
  }, []);

  useEffect(() => {
    const element = legendRef.current;
    if (!element) return;
    const handleClick = (event: MouseEvent) => {
      const target = (event.target as HTMLElement).closest("[data-ind]");
      if (!target) return;
      event.stopPropagation();
      propsRef.current.onIndicatorMenu?.(
        (target as HTMLElement).dataset.ind ?? "",
        target as HTMLElement,
      );
    };
    element.addEventListener("click", handleClick);
    return () => element.removeEventListener("click", handleClick);
  }, []);

  const drawing = tool === "level" || tool === "trend" || tool === "zone";
  const bodyClass = `pane-body${drawing ? " is-drawing" : ""}${tool === "eraser" ? " is-erasing" : ""}`;
  const showState =
    status === "error" || (!quotes.length && status !== "ready");

  const totalWaveSegments = props.graphSeries.reduce(
    (sum, item) => sum + item.segments.length,
    0,
  );

  return (
    <section
      className={`pane glass pane-${pane}${expanded ? " is-max" : ""}`}
      data-pane={pane}
      data-wave-segments={totalWaveSegments}
      data-indicator-codes={props.graphSeries.map((item) => item.code).join(",")}
    >
      <header
        className="pane-head"
        onDoubleClick={(event) => {
          if (!(event.target as HTMLElement).closest("button"))
            onToggleExpand();
        }}
      >
        <span className="pane-title">{title}</span>
        <span className="tf-badge">{badge}</span>
        <span className="pane-sub" title={caption}>
          {caption}
        </span>
        <div className="pane-actions">
          {headerExtra}
          <button
            type="button"
            className="btn plain sm icon"
            aria-label={t("day.resetZoom")}
            title={t("day.resetZoom")}
            onClick={() => chartRef.current?.timeScale().fitContent()}
          >
            <FitIcon size={14} />
          </button>
          <button
            type="button"
            className="btn plain sm icon"
            aria-label={expanded ? t("day.collapse") : t("day.expand")}
            title={expanded ? t("day.collapse") : t("day.expand")}
            aria-pressed={expanded}
            onClick={onToggleExpand}
          >
            {expanded ? <MinimizeIcon size={14} /> : <MaximizeIcon size={14} />}
          </button>
        </div>
      </header>
      <div className={bodyClass}>
        <canvas className="pane-canvas pane-bg" ref={bgRef} />
        <div className="lwc-host" ref={containerRef} />
        <canvas className="pane-canvas pane-fg" ref={fgRef} />
        <div className="legend" ref={legendRef} />
        {showState ? (
          <div
            className={`pane-state${status === "error" ? " is-error" : ""}${status === "loading" ? " is-loading" : ""}`}
            role={status === "error" ? "alert" : "status"}
            aria-live="polite"
          >
            <span className="pane-state-inner">
              {status === "loading" ? (
                <span className="day-spinner" aria-hidden="true" />
              ) : null}
              <span>{statusText}</span>
            </span>
          </div>
        ) : null}
      </div>
    </section>
  );
}
