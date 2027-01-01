import { useEffect, useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { INK, STATE } from "@/lib/palette";
import { cn } from "@/lib/utils";
import type { Smoke } from "@/live/history";
import { bitScale } from "./format";
import { useTime } from "./time";
import { useScale } from "./scale";

// uPlot time-series chart (UI-DESIGN-SYSTEM 5): real time scale, one value
// axis with explicit units, box zoom → HISTORY range, null gaps drawn as gaps (never as zero). A
// collection failure is an overlay over the plot, not a flat line. The large
// charts of one page share the cursor; a compact one, of which a page has
// many, answers only for itself.

// count: whole things per point (packets, devices); its bars stand on the
// value axis.
export type Unit = "bps" | "ms" | "pct" | "ratio" | "count";

export interface ChartSeries {
  label: string;
  color: string;
  // undefined: no moment of this series, but of another one on the same axis.
  values: (number | null | undefined)[];
  // bars: drawn as pulses (e.g. loss) on a 0..1 scale on the right; with
  // the unit count, on the value axis.
  bars?: boolean;
  dash?: boolean;
  // told: what the legend says where nothing is drawn (no loss is 0%, not a
  // missing value).
  told?: (number | null)[];
  // The line is a median: where the other values of each step (seconds) lay,
  // drawn faint behind it (live/history.ts smoke).
  smoke?: Pick<Smoke, "step" | "lo" | "hi" | "p10" | "p90">;
  // The line is the mean of each step (seconds): the highest reading of the
  // step, shaded above it, so that a burst is not lost.
  peak?: Peak;
  // The line is a median: every value itself, as faint points.
  dots?: (number | null | undefined)[];
}

export interface Peak {
  step: number;
  values: (number | null)[];
}

const SYNC = "somnus";

const bits = (v: number) => {
  const { div, unit } = bitScale(Math.abs(v));
  return `${(v / div).toFixed(2)} ${unit}`;
};

function axisValues(unit: Unit) {
  return (_u: uPlot, splits: number[]) => {
    if (unit === "bps") {
      const { div, unit: u } = bitScale(Math.max(...splits.map(Math.abs), 1));
      return splits.map((v) => `${+(v / div).toFixed(1)} ${u}`);
    }
    if (unit === "ms") return splits.map((v) => `${+v.toFixed(1)} ms`);
    if (unit === "pct") return splits.map((v) => `${+v.toFixed(0)}%`);
    if (unit === "count") return splits.map((v) => (Number.isInteger(v) ? v.toLocaleString("en-US") : ""));
    return splits.map((v) => `${+(v * 100).toFixed(0)}%`);
  };
}

export function Chart({
  t,
  series,
  unit,
  height,
  failed,
  failedText,
  waiting,
  range,
  testId,
  compact,
  yFloor,
  yAxis,
  axisFont,
  tight,
  yMax,
  thresholds,
  lossAt,
  missingAt,
  offAt,
  tooltip = compact,
  bands,
  moment,
  legendList,
}: {
  t: number[];
  series: ChartSeries[];
  unit: Unit;
  height: number;
  failed?: boolean;
  // failedText: why there are no samples, when it is known (default: the
  // collection failed).
  failedText?: string;
  // waiting: there will be samples soon, so it is no failure.
  waiting?: boolean;
  // range: the time window the data was read for (history charts show the
  // whole window, gaps included); default: the data's own extent.
  range?: [number, number];
  testId?: string;
  compact?: boolean;
  // yFloor: the least top of the value axis (so a quiet line does not
  // look alarming); never a cap — larger values always scale the axis.
  yFloor?: number;
  // yAxis: a compact chart still shows its value axis (UX-12: the big
  // screen's seat trends need a scale to mean anything), in a font that
  // grows with the screen.
  yAxis?: boolean;
  // axisFont: the size of that axis' labels in px, before the display scale
  // (default: follows the window width).
  axisFont?: number;
  // tight: a low chart that uses its whole height.
  tight?: boolean;
  // UI-R2 (O1): yMax fixes the value axis top (the event's shared ladder
  // step). Values above it are clipped and marked: a ▲ at the top with the
  // real value at the peak of each run over the top.
  yMax?: number;
  // Reference lines (the product's latency levels), dashed.
  thresholds?: { value: number; color: string }[];
  // Per time index: real loss (a red tick on the time axis, taller the more
  // was lost, 0 to 1) and missing
  // samples (a grey band). Missing is never drawn as loss.
  lossAt?: number[];
  missingAt?: boolean[];
  // Per time index: a port without a link. It says so instead of a value.
  offAt?: boolean[];
  // The values under the cursor in a tooltip (a large chart has them in its
  // legend).
  tooltip?: boolean;
  // Periods to point out, shaded.
  bands?: [number, number][];
  // moment: the time the page is about, in a colour that says nothing is wrong.
  moment?: [number, number];
  // The legend gives every series a place of its own (several long names).
  legendList?: boolean;
}) {
  const { t: tr, i18n } = useTranslation();
  const time = useTime();
  // Fullscreen infra / Ping screens: pixel heights and fonts follow the
  // display scale (1 everywhere else).
  const k = useScale();
  height = Math.round(height * k);
  const box = useRef<HTMLDivElement>(null);
  const plot = useRef<uPlot | null>(null);
  const zoomRef = useRef(time.setRange);
  zoomRef.current = time.setRange;
  const rangeRef = useRef(range);
  rangeRef.current = range;
  const yMaxRef = useRef(yMax);
  yMaxRef.current = yMax;
  const marksRef = useRef({ thresholds, lossAt, missingAt, offAt, bands, moment });
  marksRef.current = { thresholds, lossAt, missingAt, offAt, bands, moment };
  const smokeRef = useRef(series);
  smokeRef.current = series;
  const tip = useRef<HTMLDivElement>(null);
  const shape = `${series.map((s) => `${s.label}|${s.bars ? 1 : 0}`).join(",")}|${unit}|${compact ? 1 : 0}|${height}|${i18n.language}|${yFloor ?? ""}|${yAxis ? 1 : 0}|${axisFont ?? ""}|${tight ? 1 : 0}|${k}|${tooltip ? 1 : 0}|${yMax === undefined ? 0 : 1}`;

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    // A small curve beside its number is as narrow as its cell.
    const least = compact ? 24 : 120;
    const onLoss = (s: ChartSeries) => !!s.bars && unit !== "count";
    const hasBars = series.some(onLoss);
    const axisPx = axisFont ? Math.round(axisFont * k) : Math.round(Math.min(28, Math.max(10, window.innerWidth * 0.0055)));
    // The ticks are in the grey of the page they are on.
    const tick = `rgb(${getComputedStyle(el).getPropertyValue("--grey-400")})`;
    const opts: uPlot.Options = {
      width: Math.max(el.clientWidth, least),
      height,
      // No more room above and below than half a label needs.
      ...(tight ? { padding: [Math.ceil(axisPx * 0.6), null, Math.ceil(axisPx * 0.6), null] as uPlot.Padding } : {}),
      legend: { show: !compact },
      cursor: {
        sync: compact ? undefined : { key: SYNC, setSeries: false },
        drag: { x: !compact && !time.locked, y: false, setScale: false },
        points: { size: 5 },
      },
      select: { show: !compact && !time.locked, left: 0, top: 0, width: 0, height: 0 },
      scales: {
        // A short extent (one sample) still gets a readable minute axis.
        x: { time: true, range: (_u, min, max) => rangeRef.current ?? (max - min < 60 ? [max - 60, max] : [min, max]) },
        y: { range: (_u, min, max) => (yMaxRef.current !== undefined ? [0, yMaxRef.current] : [Math.min(0, min ?? 0), Math.max(max ?? 1, top(smokeRef.current), yFloor ?? (unit === "ms" ? 10 : unit === "count" ? 4 : 1)) * 1.1]) },
        loss: { range: [0, 1] },
      },
      axes: [
        {
          stroke: tick,
          grid: { stroke: INK.grid, width: 1 },
          ticks: { stroke: INK.grid },
          font: `${Math.round(11 * k)}px system-ui`,
          size: Math.round(50 * k),
          // Ticks stand a label-width apart at any scale; less than a minute
          // apart they say the seconds, so no two read the same.
          space: Math.round(64 * k),
          show: !compact,
          values: (_u, splits) => {
            const second = splits.some((v) => v % 60 !== 0) ? ("2-digit" as const) : undefined;
            return splits.map((v) => new Date(v * 1000).toLocaleTimeString(i18n.language, { hour: "2-digit", minute: "2-digit", second, hour12: false }));
          },
        },
        compact && yAxis
          ? {
              stroke: `rgb(${getComputedStyle(el).getPropertyValue("--grey-500")})`,
              grid: { stroke: INK.grid, width: 1 },
              ticks: { show: false },
              font: `${axisPx}px system-ui`,
              // Width from the drawn labels ("100 ms" or "500 Mbps"), never less
              // than the short label width, so a label is never cut.
              size: (_u: uPlot, values: string[] | null) => Math.max(axisPx * 4.6, Math.ceil(Math.max(0, ...(values ?? []).map((v) => String(v).length)) * axisPx * 0.62) + 6),
              gap: 2,
              space: axisPx * (tight && height < 110 ? 1.6 : 2.4),
              values: axisValues(unit),
            }
          : {
              stroke: tick,
              grid: { stroke: INK.grid, width: 1 },
              ticks: { stroke: INK.grid },
              font: `${Math.round(11 * k)}px system-ui`,
              size: Math.round(72 * k),
              show: !compact,
              values: axisValues(unit),
            },
        ...(hasBars && !compact && unit !== "ratio" ? [{ scale: "loss", side: 1 as const, stroke: INK.quiet, grid: { show: false }, font: `${Math.round(11 * k)}px system-ui`, size: Math.round(44 * k), values: axisValues("ratio") }] : []),
      ],
      series: [
        { label: tr("proto.chart.time"), value: (_u, v) => (v === null ? "—" : new Date(v * 1000).toLocaleTimeString(i18n.language, { hour12: false })) },
        ...series.map((s, si) => ({
          label: s.label,
          class: onLoss(s) ? "u-loss" : undefined,
          stroke: s.color,
          width: (compact ? 1.25 : 1.5) * k,
          scale: onLoss(s) ? "loss" : "y",
          dash: s.dash ? [4, 3] : undefined,
          spanGaps: false,
          fill: s.bars ? `${s.color}AA` : undefined,
          paths: s.bars ? uPlot.paths.bars?.({ size: [0.9, 6] }) : undefined,
          points: { show: false },
          value: (_u: uPlot, drawn: number | null, _s: number, i: number | null) => {
            const v = drawn ?? (i === null ? null : smokeRef.current[si]?.told?.[i]);
            if (v === null || v === undefined) return i !== null && marksRef.current.offAt?.[i] ? tr("proto.chart.off") : "—";
            const spread = i === null ? "" : spreadOf(smokeRef.current[si], i);
            if (spread) return `${unit === "bps" ? bits(v) : `${v.toFixed(1)} ms`}（${spread}）`;
            if (onLoss(s)) return `${(v * 100).toFixed(0)}%`;
            if (unit === "count") return v.toLocaleString("en-US");
            if (unit === "bps") return bits(v);
            return unit === "ms" ? `${v.toFixed(1)} ms` : `${v.toFixed(1)}%`;
          },
        })),
      ],
      hooks: {
        drawAxes: [(u) => drawSmoke(u, smokeRef.current)],
        draw: [(u) => drawMarks(u, marksRef.current, yMaxRef.current, series, k, tr("proto.chart.off"))],
        setCursor: [
          (u) => {
            const el = tip.current;
            if (!el) return;
            const i = u.cursor.idx;
            if (i === null || i === undefined || u.cursor.left === undefined || u.cursor.left < 0) {
              el.style.display = "none";
              return;
            }
            const ts = u.data[0][i];
            const rows = series
              .map((s, j) => {
                const v = u.data[j + 1]?.[i] ?? smokeRef.current[j]?.told?.[i];
                const txt = v === null || v === undefined ? "—" : onLoss(s) ? `${(v * 100).toFixed(0)}%` : unit === "count" ? v.toLocaleString("en-US") : unit === "ms" ? `${v.toFixed(1)} ms` : unit === "bps" ? bits(v) : `${v.toFixed(1)}%`;
                const spread = spreadOf(smokeRef.current[j], i);
                return `<div><span style="color:${s.color}">■</span> ${escapeHtml(s.label)} <b>${txt}</b></div>${spread ? `<div style="color:${INK.quiet}">${escapeHtml(spread)}</div>` : ""}`;
              })
              .join("");
            const m = marksRef.current;
            const note = m.lossAt?.[i] ? `<div style="color:${STATE.critical}">${escapeHtml(tr("proto.chart.loss"))}</div>` : m.missingAt?.[i] ? `<div style="color:${INK.quiet}">${escapeHtml(tr("proto.chart.missing"))}</div>` : m.offAt?.[i] ? `<div style="color:${INK.quiet}">${escapeHtml(tr("proto.chart.off"))}</div>` : "";
            el.innerHTML = `<div style="color:${INK.quiet}">${ts === undefined ? "" : new Date(ts * 1000).toLocaleTimeString(i18n.language, { hour12: false })}</div>${rows}${note}`;
            el.style.display = "block";
            const box = u.over.getBoundingClientRect();
            const wrap = el.parentElement?.getBoundingClientRect();
            const x = box.left - (wrap?.left ?? 0) + u.cursor.left;
            const flip = x > (wrap?.width ?? 0) / 2;
            el.style.left = flip ? "" : `${x + 8}px`;
            el.style.right = flip ? `${(wrap?.width ?? 0) - x + 8}px` : "";
          },
        ],
        setSelect: [
          (u) => {
            if (u.select.width < 4) return;
            const from = u.posToVal(u.select.left, "x");
            const to = u.posToVal(u.select.left + u.select.width, "x");
            u.setSelect({ left: 0, top: 0, width: 0, height: 0 }, false);
            zoomRef.current({ mode: "history", from: Math.floor(from), to: Math.ceil(to) });
          },
        ],
      },
    };
    // The lowest and the highest value of the step under the cursor.
    function spreadOf(s: ChartSeries | undefined, i: number): string {
      const own = s?.dots?.[i];
      if (typeof own === "number") return tr("proto.chart.own", { own: `${own.toFixed(1)} ms` });
      const most = s?.peak?.values[i];
      if (typeof most === "number") return tr("proto.chart.peak", { v: bits(most) });
      const [lo, hi] = [s?.smoke?.lo[i], s?.smoke?.hi[i]];
      return typeof lo === "number" && typeof hi === "number" ? tr("proto.chart.spread", { lo: lo.toFixed(1), hi: `${hi.toFixed(1)} ms` }) : "";
    }
    const u = new uPlot(opts, [t, ...series.map((s) => s.values)] as uPlot.AlignedData, el);
    plot.current = u;
    // A narrow chart whose legend has more than fits on one line gets two.
    const long = !legendList && (series.some((s) => s.smoke || s.dots || s.peak) || series.length > 2);
    const lines = () => el.toggleAttribute("data-two-lines", long && el.clientWidth < NARROW * k);
    lines();
    const ro = new ResizeObserver(() => {
      const w = Math.max(el.clientWidth, least);
      lines();
      if (w !== u.width) u.setSize({ width: w, height });
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
      u.destroy();
      plot.current = null;
    };
    // The plot is rebuilt only when its shape changes; data updates below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shape, time.locked]);

  // Drawn before the browser paints: the numbers around the chart change in
  // the same picture. Another set of series gets a new plot above.
  useLayoutEffect(() => {
    const u = plot.current;
    if (u?.series.length === series.length + 1) u.setData([t, ...series.map((s) => s.values)] as uPlot.AlignedData);
  }, [t, series, yMax, lossAt, missingAt, offAt, bands, moment]);

  return (
    <div className="relative min-w-0" data-testid={testId} data-failed={failed ? "true" : "false"} data-legend={legendList ? "list" : undefined}>
      <div ref={box} className="min-w-0" style={{ minHeight: height }} />
      {tooltip ? <div ref={tip} className="pointer-events-none absolute top-0 z-10 hidden whitespace-nowrap rounded border border-bg-3 bg-bg-2 px-1.5 py-1 text-left font-normal leading-tight text-slate-200 shadow" style={{ fontSize: Math.round((axisFont ?? 12) * k) }} data-testid={testId ? `tooltip-${testId}` : undefined} /> : null}
      {failed ? (
        <div className={cn("absolute inset-0 flex items-center justify-center bg-bg-0/70 text-xs font-medium", waiting ? "text-slate-400" : "text-state-critical")} data-testid={testId ? `${testId}-failed` : undefined} data-waiting={waiting ? "true" : undefined}>
          {failedText ?? tr("proto.common.collectionFailed")}
        </div>
      ) : null}
    </div>
  );
}

// Below this width (px) time, latency with its spread and loss do not fit on
// one line.
const NARROW = 480;

// The highest value of the smoke or the points: it always fits on the axis.
const top = (series: ChartSeries[]) => {
  let max = 0;
  for (const s of series) for (const v of s.peak?.values ?? s.smoke?.hi ?? s.dots ?? []) if (typeof v === "number" && v > max) max = v;
  return max;
};

// The smoke of each line: every answer of the step faint, eight of ten
// stronger, or each as a point. Drawn under the lines, on the axes.
function drawSmoke(u: uPlot, series: ChartSeries[]) {
  const { left, top: y0, width, height } = u.bbox;
  const shown = series.filter((s) => s.smoke?.step || s.dots || s.peak);
  if (!shown.length) return;
  const ctx = u.ctx;
  const dpr = devicePixelRatio || 1;
  ctx.save();
  ctx.beginPath();
  ctx.rect(left, y0, width, height);
  ctx.clip();
  const xs = u.data[0];
  for (const s of shown) {
    if (u.series[series.indexOf(s) + 1]?.show === false) continue;
    ctx.fillStyle = s.color;
    if (s.dots) {
      ctx.globalAlpha = 0.55;
      const r = (height < 80 * dpr ? 1 : 1.5) * dpr;
      s.dots.forEach((v, i) => {
        if (typeof v !== "number") return;
        ctx.beginPath();
        ctx.arc(u.valToPos(xs[i] ?? 0, "x", true), u.valToPos(v, "y", true), r, 0, 2 * Math.PI);
        ctx.fill();
      });
    }
    if (s.peak) {
      const line = u.data[series.indexOf(s) + 1];
      // Over a day a burst is two pixels wide: strong enough to see.
      ctx.globalAlpha = 0.5;
      s.peak.values.forEach((v, i) => {
        const [x, mean] = [xs[i], line?.[i]];
        if (typeof v !== "number" || typeof mean !== "number" || x === undefined) return;
        const x0 = Math.round(u.valToPos(x - (s.peak?.step ?? 0), "x", true));
        const top = u.valToPos(v, "y", true);
        ctx.fillRect(x0, top, Math.max(dpr, Math.round(u.valToPos(x, "x", true)) - x0), Math.max(0, u.valToPos(mean, "y", true) - top));
      });
    }
    const k = s.smoke;
    if (!k?.step) continue;
    for (const [lo, hi, alpha] of [
      [k.lo, k.hi, shown.length > 1 ? 0.18 : 0.3],
      [k.p10, k.p90, shown.length > 1 ? 0.15 : 0.25],
    ] as const) {
      ctx.globalAlpha = alpha;
      for (let i = 0; i < xs.length; i++) {
        const [a, b, x] = [lo[i], hi[i], xs[i]];
        if (typeof a !== "number" || typeof b !== "number" || x === undefined) continue;
        const x0 = Math.round(u.valToPos(x - k.step / 2, "x", true));
        const x1 = Math.max(x0 + dpr, Math.round(u.valToPos(x + k.step / 2, "x", true)));
        const yb = u.valToPos(b, "y", true);
        ctx.fillRect(x0, yb, x1 - x0, Math.max(dpr, u.valToPos(a, "y", true) - yb));
      }
    }
  }
  ctx.restore();
}

function escapeHtml(x: string): string {
  return x.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c] ?? c);
}

// The time without a link is grey, and says so where there is room.
function drawOff(u: uPlot, offAt: boolean[], word: string, px: number) {
  const ctx = u.ctx;
  const { left, top, width, height } = u.bbox;
  const xs = u.data[0];
  const at = (i: number) => Math.min(left + width, Math.max(left, u.valToPos(xs[i] ?? 0, "x", true)));
  ctx.font = `${px}px system-ui`;
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  const wide = ctx.measureText(word).width + px;
  for (let i = 0; i < xs.length; i++) {
    if (!offAt[i]) continue;
    const from = i;
    while (offAt[i + 1]) i++;
    const [x0, x1] = [at(Math.max(0, from - 1)), at(i)];
    ctx.fillStyle = "rgba(140,140,140,0.16)";
    ctx.fillRect(x0, top, Math.max(x1 - x0, 2), height);
    if (x1 - x0 < wide) continue;
    ctx.fillStyle = INK.quiet;
    ctx.fillText(word, (x0 + x1) / 2, top + height / 2);
  }
  ctx.textAlign = "start";
}

// Reference lines, loss ticks, missing bands and over-the-top markers,
// drawn over the plot (canvas pixels).
function drawMarks(
  u: uPlot,
  m: { thresholds?: { value: number; color: string }[]; lossAt?: number[]; missingAt?: boolean[]; offAt?: boolean[]; bands?: [number, number][]; moment?: [number, number] },
  yMax: number | undefined,
  series: ChartSeries[],
  k: number,
  off: string,
) {
  const ctx = u.ctx;
  const { left, top, width, height } = u.bbox;
  const dpr = devicePixelRatio || 1;
  ctx.save();
  if (m.offAt?.includes(true)) drawOff(u, m.offAt, off, Math.round(11 * k * dpr));
  for (const [i, [a, b]] of [...(m.moment ? [m.moment] : []), ...(m.bands ?? [])].entries()) {
    const x0 = Math.max(left, u.valToPos(a, "x", true));
    const x1 = Math.min(left + width, u.valToPos(b, "x", true));
    if (x1 <= x0) continue;
    ctx.fillStyle = m.moment && !i ? `${INK.strong}1A` : `${STATE.critical}1F`;
    ctx.fillRect(x0, top, Math.max(x1 - x0, 2 * dpr), height);
  }
  for (const th of m.thresholds ?? []) {
    if (yMax !== undefined && th.value > yMax) continue;
    const y = Math.round(u.valToPos(th.value, "y", true)) + 0.5;
    if (y < top || y > top + height) continue;
    ctx.strokeStyle = th.color;
    ctx.globalAlpha = 0.55;
    ctx.lineWidth = dpr;
    ctx.setLineDash([4 * dpr, 4 * dpr]);
    ctx.beginPath();
    ctx.moveTo(left, y);
    ctx.lineTo(left + width, y);
    ctx.stroke();
  }
  ctx.setLineDash([]);
  ctx.globalAlpha = 1;
  const xs = u.data[0];
  const half = xs.length > 1 ? Math.max(1, (u.valToPos(xs[1] ?? 0, "x", true) - u.valToPos(xs[0] ?? 0, "x", true)) / 2) : 2 * dpr;
  const band = Math.max(3 * dpr, Math.round(height * 0.06));
  for (let i = 0; i < xs.length; i++) {
    const x = u.valToPos(xs[i] ?? 0, "x", true);
    if (m.missingAt?.[i]) {
      ctx.fillStyle = "rgba(140,140,140,0.35)";
      ctx.fillRect(x - half, top, half * 2, height);
    }
    const lost = m.lossAt?.[i];
    if (lost) {
      const tall = Math.max(2 * dpr, Math.round(band * (0.4 + 0.6 * Math.min(1, lost))));
      ctx.fillStyle = STATE.critical;
      ctx.fillRect(x - Math.max(dpr, half * 0.8), top + height - tall, Math.max(2 * dpr, half * 1.6), tall);
    }
  }
  // One lost probe of thirty is a bar of nothing: every loss is seen.
  series.forEach((s, j) => {
    if (!s.bars || !u.series[j + 1]?.show || u.series[j + 1]?.scale !== "loss") return;
    ctx.fillStyle = s.color;
    const least = Math.max(5 * dpr, height * 0.12);
    (u.data[j + 1] ?? []).forEach((v, i) => {
      if (!v || u.valToPos(0, "loss", true) - u.valToPos(v, "loss", true) >= least) return;
      const w = Math.max(2 * dpr, Math.min(6 * dpr, half * 1.8));
      ctx.fillRect(u.valToPos(xs[i] ?? 0, "x", true) - w / 2, top + height - least, w, least);
    });
  });
  if (yMax !== undefined) {
    ctx.font = `${Math.round(10 * k * dpr)}px system-ui`;
    ctx.textBaseline = "top";
    // The peak of each run over the top, per series: a marker in the
    // series' colour; its real value as a label. Several series (a team's
    // shared trend) peaking at one moment share the space: the largest
    // value is labelled first and a label never covers another one.
    const peaks: { x: number; v: number; color: string }[] = [];
    series.forEach((s, j) => {
      if (s.bars) return;
      const vs = u.data[j + 1] ?? [];
      let peak = -1;
      const flush = () => {
        if (peak >= 0) peaks.push({ x: u.valToPos(xs[peak] ?? 0, "x", true), v: vs[peak] as number, color: s.color });
        peak = -1;
      };
      for (let i = 0; i < vs.length; i++) {
        const v = vs[i];
        if (v !== null && v !== undefined && v > yMax) {
          if (peak < 0 || v > (vs[peak] as number)) peak = i;
        } else flush();
      }
      flush();
    });
    const sz = 4 * dpr * k;
    for (const p of peaks) {
      ctx.fillStyle = p.color;
      ctx.beginPath();
      ctx.moveTo(p.x, top);
      ctx.lineTo(p.x - sz, top + sz * 1.6);
      ctx.lineTo(p.x + sz, top + sz * 1.6);
      ctx.closePath();
      ctx.fill();
    }
    // Beside its mark: the plot may have left another alignment.
    ctx.textAlign = "left";
    const placed: [number, number][] = [];
    for (const p of [...peaks].sort((a, b) => b.v - a.v)) {
      const label = `${Math.round(p.v)}`;
      const tw = ctx.measureText(label).width;
      const tx = Math.min(Math.max(p.x + sz + dpr, left), left + width - tw);
      const x0 = tx - dpr;
      const x1 = tx + tw + dpr;
      if (placed.some(([a, b]) => x0 < b + 2 * dpr && x1 > a - 2 * dpr)) continue;
      placed.push([x0, x1]);
      ctx.fillStyle = INK.page;
      ctx.fillRect(x0, top, tw + 2 * dpr, 11 * k * dpr);
      ctx.fillStyle = INK.strong;
      ctx.fillText(label, tx, top);
    }
  }
  ctx.restore();
}
