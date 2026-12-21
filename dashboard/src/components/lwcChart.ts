import {
  ColorType,
  CrosshairMode,
  LineStyle,
  TickMarkType,
  createChart,
  type IChartApi,
  type ISeriesApi,
  type SeriesType,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";

export const LWC_GRID_COLOR = "rgba(255, 255, 255, 0.045)";
export const LWC_TEXT_COLOR = "rgba(235, 235, 245, 0.4)";
export const LWC_CROSSHAIR_COLOR = "rgba(255, 255, 255, 0.25)";
export const LWC_FONT =
  '-apple-system, BlinkMacSystemFont, "SF Pro Text", "Inter", "Segoe UI", Roboto, sans-serif';

export interface ChartDisplayOptions {
  locale: string;
  timeZone: string | undefined;
  intraday: boolean;
}

export interface ChartThemeOptions {
  grid: boolean;
  crosshair: boolean;
  display?: ChartDisplayOptions;
}

const formatterCache = new Map<string, Intl.DateTimeFormat>();

function dateFormatter(
  display: ChartDisplayOptions,
  kind: string,
  options: Intl.DateTimeFormatOptions,
): Intl.DateTimeFormat {
  const key = `${display.locale}|${display.timeZone ?? "local"}|${kind}`;
  let formatter = formatterCache.get(key);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(display.locale, {
      ...options,
      timeZone: display.timeZone,
    });
    formatterCache.set(key, formatter);
  }
  return formatter;
}

function timeToDate(time: Time): Date {
  if (typeof time === "number") return new Date(time * 1000);
  if (typeof time === "string") return new Date(`${time}T00:00:00Z`);
  return new Date(Date.UTC(time.year, time.month - 1, time.day));
}

function chartTimeLabel(time: Time, display: ChartDisplayOptions): string {
  const date = timeToDate(time);
  if (!display.intraday) {
    return dateFormatter(display, "label-day", {
      day: "numeric",
      month: "short",
      year: "numeric",
    }).format(date);
  }
  return dateFormatter(display, "label-time", {
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(date);
}

function chartTickLabel(
  time: Time,
  type: TickMarkType,
  display: ChartDisplayOptions,
): string {
  const date = timeToDate(time);
  if (type === TickMarkType.Year) {
    return dateFormatter(display, "tick-year", { year: "numeric" }).format(
      date,
    );
  }
  if (type === TickMarkType.Month) {
    return dateFormatter(display, "tick-month", { month: "short" }).format(
      date,
    );
  }
  if (type === TickMarkType.DayOfMonth || !display.intraday) {
    return dateFormatter(display, "tick-day", { day: "numeric" }).format(date);
  }
  if (type === TickMarkType.TimeWithSeconds) {
    return dateFormatter(display, "tick-seconds", {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hourCycle: "h23",
    }).format(date);
  }
  return dateFormatter(display, "tick-time", {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(date);
}

export function priceFormatterFor(
  locale: string,
  precision: number,
): (price: number) => string {
  const formatter = new Intl.NumberFormat(locale, {
    minimumFractionDigits: precision,
    maximumFractionDigits: precision,
    useGrouping: true,
  });
  return (price: number) => formatter.format(price);
}

export function createThemedChart(
  container: HTMLElement,
  options: ChartThemeOptions,
): IChartApi {
  const display = options.display;
  return createChart(container, {
    ...(display
      ? {
          localization: {
            locale: display.locale,
            timeFormatter: (time: Time) => chartTimeLabel(time, display),
          },
        }
      : {}),
    layout: {
      background: { type: ColorType.Solid, color: "transparent" },
      textColor: LWC_TEXT_COLOR,
      fontSize: 10,
      fontFamily: LWC_FONT,
      attributionLogo: false,
      panes: {
        separatorColor: "rgba(255, 255, 255, 0.08)",
        separatorHoverColor: "rgba(255, 255, 255, 0.16)",
        enableResize: false,
      },
    },
    grid: {
      vertLines: { color: LWC_GRID_COLOR, visible: options.grid },
      horzLines: { color: LWC_GRID_COLOR, visible: options.grid },
    },
    crosshair: {
      mode: options.crosshair ? CrosshairMode.Magnet : CrosshairMode.Normal,
      vertLine: {
        color: LWC_CROSSHAIR_COLOR,
        width: 1,
        style: LineStyle.Dotted,
        labelBackgroundColor: "#2a2b31",
      },
      horzLine: {
        color: LWC_CROSSHAIR_COLOR,
        width: 1,
        style: LineStyle.Dotted,
        labelBackgroundColor: "#2a2b31",
      },
    },
    rightPriceScale: {
      borderVisible: false,
      entireTextOnly: true,
    },
    timeScale: {
      borderVisible: false,
      timeVisible: display?.intraday ?? true,
      secondsVisible: false,
      rightOffset: 2,
      ...(display
        ? {
            tickMarkFormatter: (time: Time, type: TickMarkType) =>
              chartTickLabel(time, type, display),
          }
        : {}),
    },
    handleScale: {
      axisPressedMouseMove: true,
      mouseWheel: true,
      pinch: true,
    },
    handleScroll: {
      mouseWheel: true,
      pressedMouseMove: true,
      horzTouchDrag: true,
      vertTouchDrag: false,
    },
  });
}

export type PriceSeriesApi = ISeriesApi<SeriesType>;

export function toTimestamp(iso: string): UTCTimestamp {
  return Math.floor(new Date(iso).getTime() / 1000) as UTCTimestamp;
}

export function resizeCanvas(
  canvas: HTMLCanvasElement,
  width: number,
  height: number,
): CanvasRenderingContext2D | null {
  const context = canvas.getContext("2d");
  if (!context) return null;
  const ratio = window.devicePixelRatio || 1;
  canvas.width = Math.max(0, Math.floor(width * ratio));
  canvas.height = Math.max(0, Math.floor(height * ratio));
  canvas.style.width = `${width}px`;
  canvas.style.height = `${height}px`;
  context.setTransform(ratio, 0, 0, ratio, 0, 0);
  context.clearRect(0, 0, width, height);
  return context;
}
