import { useLayoutEffect, useRef, useState, type PointerEvent } from "react";
import { shortNames } from "@/live/ports";
import type { ReportChart, ReportSection, ReportSpan, ReportTable, ReportText } from "@/live/incidents";
import { cn } from "@/lib/utils";

// A report as a document on white paper, in either theme: what is printed or
// passed on as a Word file looks the same (internal/incident/word.go, with the
// colours of picture.go). Colour stands in the charts only.

const PAPER = { grid: "#E4E7EC", axis: "#98A0AC", quiet: "#6B7280", down: "#D03B3B", shade: "#FBE9E9", gap: "#B4BAC4", mist: "#EEF0F3", track: "#F3F4F6", lines: ["#2A78D6", "#EB6834"] } as const;
const lineColor = (i: number) => PAPER.lines[i % PAPER.lines.length] as string;

const FONT = '"Microsoft YaHei", "PingFang SC", "Noto Sans CJK SC", sans-serif';

function useWidth(): [React.RefObject<HTMLDivElement>, number] {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const o = new ResizeObserver(() => setWidth(el.clientWidth));
    setWidth(el.clientWidth);
    o.observe(el);
    return () => o.disconnect();
  }, []);
  return [box, width];
}

function Caption({ children }: { children: string }) {
  return <figcaption className="mt-1.5 text-center text-[13px] font-semibold">{children}</figcaption>;
}

// The labels of the time axis: every one, or every second and so on where they
// would touch.
function Times({ ticks, x0, x1, y, width }: { ticks: ReportChart["ticks"]; x0: number; x1: number; y: number; width: number }) {
  const size = Math.max(0, ...ticks.map((k) => k.label.length)) * 6.2;
  const apart = ((ticks[1]?.at ?? 1) - (ticks[0]?.at ?? 0)) * (x1 - x0);
  // The first and the last stand a little inwards.
  const each = Math.max(1, Math.ceil((size * 1.5 + 8) / Math.max(1, apart)));
  return (
    <>
      {ticks.map((k, i) => {
        const w = k.label.length * 6.2;
        const at = Math.min(Math.max(0, x0 + k.at * (x1 - x0) - w / 2), width - w);
        if (i % each) return null;
        return (
          <text key={k.at} x={at} y={y} fontSize="11" fill={PAPER.quiet}>
            {k.label}
          </text>
        );
      })}
    </>
  );
}

function Lines({ c, title, names }: { c: ReportChart; title: string; names: string[] }) {
  const [box, width] = useWidth();
  const [at, setAt] = useState<number | null>(null);
  const [h, top, bottom, left, right] = [170, 8, 24, 44, 8];
  const [x0, x1, y0, y1] = [left, Math.max(left + 1, width - right), top, h - bottom];
  const max = c.top || 1;
  const values = c.values ?? [];
  const n = values[0]?.length ?? 0;
  const x = (i: number) => x0 + ((i + 0.5) / Math.max(1, n)) * (x1 - x0);
  const y = (v: number) => y1 - (v / max) * (y1 - y0);
  const path = (l: (number | null)[]) => {
    let d = "";
    let up = true;
    l.forEach((v, i) => {
      if (v === null) up = true;
      else {
        d += `${up ? "M" : "L"}${x(i).toFixed(1)} ${y(v).toFixed(1)}`;
        // One value alone is a dot.
        if (up && (l[i + 1] ?? null) === null) d += "h0.1";
        up = false;
      }
    });
    return d;
  };
  const move = (e: PointerEvent<SVGSVGElement>) => {
    const p = (e.clientX - e.currentTarget.getBoundingClientRect().left - x0) / (x1 - x0);
    setAt(p < 0 || p > 1 || !n ? null : Math.min(n - 1, Math.floor(p * n)));
  };
  const clock = at === null ? "" : new Date(Date.parse(c.from) + (c.offset_s + at * (c.step_s ?? 0)) * 1000).toISOString().slice(11, (c.step_s ?? 60) < 60 ? 19 : 16);
  return (
    <figure className="mt-4 break-inside-avoid" data-testid="report-chart" data-chart={c.id}>
      <p className="flex h-5 flex-wrap items-baseline justify-center gap-x-5 text-xs">
        {values.length > 1 || at !== null
          ? names.map((name, i) => (
              <span key={name} className="inline-flex items-center gap-1.5">
                <span className="inline-block h-0.5 w-4 self-center" style={{ background: lineColor(i) }} aria-hidden />
                {name}
                {at !== null ? <b className="font-semibold tabular-nums">{values[i]?.[at] ?? "—"}</b> : null}
              </span>
            ))
          : null}
        {at !== null ? <span className="tabular-nums">{clock}</span> : null}
      </p>
      <div ref={box} className="mt-1">
        {width ? (
          <svg width={width} height={h} role="img" aria-label={title} onPointerMove={move} onPointerLeave={() => setAt(null)} className="block touch-pan-y">
            {(c.down ?? []).map((s, i) => (
              <rect key={i} x={x0 + s.a * (x1 - x0)} y={y0} width={Math.max(1.5, (s.b - s.a) * (x1 - x0))} height={y1 - y0} fill={s.kind === "gap" ? PAPER.mist : PAPER.shade} />
            ))}
            {(c.marks ?? []).map((m) => (
              <g key={m}>
                <line x1={x0} x2={x1} y1={y(m)} y2={y(m)} stroke={m ? PAPER.grid : PAPER.axis} strokeWidth="1" shapeRendering="crispEdges" />
                <text x={x0 - 6} y={y(m) + 4} fontSize="11" textAnchor="end" fill={PAPER.quiet}>
                  {m}
                </text>
              </g>
            ))}
            {values.map((l, i) => (
              <path key={i} d={path(l)} fill="none" stroke={lineColor(i)} strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" />
            ))}
            {at !== null ? <line x1={x(at)} x2={x(at)} y1={y0} y2={y1} stroke={PAPER.axis} strokeWidth="1" /> : null}
            <Times ticks={c.ticks} x0={x0} x1={x1} y={h - 6} width={width} />
          </svg>
        ) : null}
      </div>
      <Caption>{`${title}${c.unit ? ` (${c.unit})` : ""}`}</Caption>
    </figure>
  );
}

function Strip({ c, row }: { c: ReportChart; row: ReportSpan[] }) {
  const [box, width] = useWidth();
  return (
    <div ref={box} className="min-w-0">
      {width ? (
        <svg width={width} height={18} className="block" aria-hidden>
          <rect y={4} width={width} height={10} fill={PAPER.track} />
          {c.ticks.map((k) => (
            <line key={k.at} x1={k.at * width} x2={k.at * width} y1={0} y2={18} stroke={PAPER.grid} />
          ))}
          {row.map((s, i) => {
            const w = Math.max(2, (s.b - s.a) * width);
            return <rect key={i} x={Math.min(s.a * width, width - w)} y={4} width={w} height={10} fill={s.kind === "gap" ? PAPER.gap : PAPER.down} />;
          })}
        </svg>
      ) : null}
    </div>
  );
}

function StripTimes({ c }: { c: ReportChart }) {
  const [box, width] = useWidth();
  return (
    <div ref={box} className="min-w-0">
      {width ? (
        <svg width={width} height={14} className="block" aria-hidden>
          <Times ticks={c.ticks} x0={0} x1={width} y={11} width={width} />
        </svg>
      ) : null}
    </div>
  );
}

function Strips({ c, title, names }: { c: ReportChart; title: string; names: string[] }) {
  return (
    <figure className="mt-4 break-inside-avoid" data-testid="report-chart" data-chart={c.id}>
      <div className="mt-1 grid grid-cols-[minmax(5rem,10rem)_minmax(0,1fr)] items-center gap-x-3">
        {(c.strips ?? []).map((row, i) => (
          <div key={i} className="contents">
            <span className="truncate text-xs" title={names[i]}>
              {names[i]}
            </span>
            <Strip c={c} row={row ?? []} />
          </div>
        ))}
        <span />
        <StripTimes c={c} />
      </div>
      <Caption>{title}</Caption>
    </figure>
  );
}

const CELL = "border border-black px-2 py-1.5 tabular-nums max-sm:px-1";
const LABEL = "bg-[#F2F2F2] text-center";

// wide is about how wide a text is, a Latin letter counting one.
const wide = (s: string) => [...s].reduce((n, c) => n + (c > "\u2e80" ? 2 : 1), 0);

function Sheet({ t }: { t: ReportTable }) {
  const rows = t.rows ?? [];
  if (!t.head) {
    // Pairs of a name and what it is; on a phone one pair below the other.
    return (
      <figure className="mt-4 text-[13px]" data-testid="report-table">
        {t.title ? <figcaption className="mb-1.5 text-center font-semibold">{t.title}</figcaption> : null}
        <table className="w-full table-fixed border-collapse max-sm:block">
          <tbody className="max-sm:block max-sm:border-b max-sm:border-black">
            {rows.map((r, i) => (
              <tr key={i} className="max-sm:grid max-sm:grid-cols-[7rem_minmax(0,1fr)]">
                {r.map((v, k) => (
                  <td key={k} className={cn(CELL, "max-sm:border-b-0", k % 2 ? "whitespace-pre-wrap break-words max-sm:border-l-0" : cn(LABEL, "w-[7.5rem] max-sm:w-auto"))}>
                    {v}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </figure>
    );
  }
  // As in the Word file: short columns are centred.
  const left = t.head.map((_, k) => rows.some((r) => wide(r[k] ?? "") > 24));
  return (
    <figure className="mt-4 text-[13px] max-sm:text-xs" data-testid="report-table">
      {t.title ? <figcaption className="mb-1.5 text-center text-[13px] font-semibold">{t.title}</figcaption> : null}
      <div className="overflow-x-auto">
        <table className="w-full border-collapse">
          <thead>
            <tr>
              {t.head.map((h) => (
                <th key={h} className={cn(CELL, LABEL, "font-semibold")}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => (
              <tr key={i} className="break-inside-avoid">
                {r.map((v, k) => (
                  <td key={k} className={cn(CELL, "break-words", !left[k] && "text-center")}>
                    {v}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </figure>
  );
}

function Part({ s, charts }: { s: ReportSection; charts: ReportChart[] }) {
  return (
    <section className="mt-7" data-testid="report-section">
      <h2 className="text-base font-bold">{s.title}</h2>
      {s.lines.map((l, i) => (
        <p key={i} className="mt-1 whitespace-pre-wrap break-words indent-[2em] text-sm leading-7">
          {shortNames(l)}
        </p>
      ))}
      {(s.tables ?? []).map((x, i) => (
        <Sheet key={i} t={x} />
      ))}
      {(s.plots ?? []).map((p) => {
        const c = charts.find((x) => x.id === p.chart);
        if (!c) return null;
        return c.kind === "strips" ? <Strips key={p.chart} c={c} title={p.title} names={p.names ?? []} /> : <Lines key={p.chart} c={c} title={p.title} names={p.names ?? []} />;
      })}
    </section>
  );
}

export function ReportDocument({ text, charts = [] }: { text: ReportText; charts?: ReportChart[] }) {
  return (
    <article className="mx-auto w-full max-w-[52rem] bg-white px-14 py-12 text-black shadow-lg max-md:px-4 max-md:py-6 print:max-w-none print:p-0 print:shadow-none" style={{ fontFamily: FONT }} data-testid="report">
      <h1 className="mb-6 text-center text-2xl font-bold">{shortNames(text.title)}</h1>
      {text.info ? <Sheet t={text.info} /> : null}
      {text.sections.map((s) => (
        <Part key={s.title} s={s} charts={charts} />
      ))}
    </article>
  );
}
