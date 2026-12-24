import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ACCENT, INK, STATE } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { roleFor, useSession } from "@/lib/session";
import type { PortState, Stay } from "@/live/ports";
import { dash } from "@/live/infra";

// Small pieces the port, device, alert and wireless pages share.

export const field = "h-7 rounded border border-bg-3 bg-bg-0 px-2 text-xs text-slate-200";

export function useCanWrite(ws?: string): boolean {
  const role = roleFor(useSession().data, ws);
  return role === "admin" || role === "operator";
}

// Bar shows a share (0..1) with its figure: amber from warn on, red from
// bad on.
export function Bar({ v, warn = 0.7, bad = 0.9, className }: { v: number | null | undefined; warn?: number; bad?: number; className?: string }) {
  if (v === null || v === undefined) return <span className="text-slate-500">—</span>;
  const tone = v >= bad ? "critical" : v >= warn ? "degraded" : null;
  return (
    <span className={cn("inline-flex items-center gap-1.5", className)}>
      <span className="inline-block h-2 w-14 shrink-0 bg-bg-3" aria-hidden>
        <span className="block h-full" style={{ width: `${Math.min(100, Math.max(v > 0 ? 3 : 0, v * 100))}%`, background: tone ? STATE[tone] : ACCENT }} />
      </span>
      <span className={cn("w-9 tabular-nums", tone === "critical" ? "font-semibold text-state-critical" : tone ? "font-semibold text-state-degraded" : "text-slate-300")}>{`${Math.round(v * 100)}%`}</span>
    </span>
  );
}

// Spark is the course of the latency in a list row: the median of each step,
// the slowest answers faint above it, and a red tick where answers were
// missing.
export function Spark({ rtt, loss, width = 150, height = 22 }: { rtt: (number | null)[]; loss: (number | null)[]; width?: number; height?: number }) {
  const n = Math.min(60, rtt.length);
  if (n < 2) return <svg width={width} height={height} aria-hidden />;
  const per = rtt.length / n;
  const pick = (v: (number | null)[], i: number) => v.slice(Math.floor(i * per), Math.max(Math.floor(i * per) + 1, Math.floor((i + 1) * per))).filter((x): x is number => x !== null);
  const points = Array.from({ length: n }, (_, i) => ({ v: pick(rtt, i).sort((a, b) => a - b), l: pick(loss, i) })).map((p) => ({ v: p.v[Math.ceil(p.v.length / 2) - 1] ?? null, hi: p.v[p.v.length - 1] ?? null, lost: p.l.some((x) => x > 0) }));
  const top = Math.max(4, ...points.map((p) => p.hi ?? 0)) * 1.1;
  const x = (i: number) => (i / (n - 1)) * (width - 2) + 1;
  const y = (v: number) => height - 1 - (v / top) * (height - 2);
  let d = "";
  points.forEach((p, i) => {
    if (p.v === null) return;
    const gap = i === 0 || points[i - 1]?.v === null;
    d += `${gap ? "M" : "L"}${x(i).toFixed(1)} ${y(p.v).toFixed(1)}`;
  });
  return (
    <svg width={width} height={height} className="block max-w-full" aria-hidden>
      <line x1={0} x2={width} y1={height - 0.5} y2={height - 0.5} stroke={INK.grid} />
      {points.map((p, i) => (p.v !== null && p.hi !== null && p.hi > p.v ? <rect key={`s${i}`} x={x(i) - 1.25} y={y(p.hi)} width={2.5} height={y(p.v) - y(p.hi)} fill={ACCENT} opacity={0.35} /> : null))}
      {points.map((p, i) => (p.lost ? <rect key={i} x={x(i) - 1} y={0} width={2} height={height} fill={STATE.critical} /> : null))}
      <path d={d} fill="none" stroke={ACCENT} strokeWidth={1.25} />
    </svg>
  );
}

// The power a port gives, "" when it gives none.
export function usePoE() {
  const { t } = useTranslation();
  return (p: PortState["poe"]): string => {
    if (p?.state === "fault") return t("ports.poe.fault");
    if (p?.state !== "on") return "";
    return p.watts === null ? t("ports.poe.on") : `${p.watts.toFixed(1)} W`;
  };
}

// Who is on a port: its addresses, or that there are many.
export function useWho() {
  const { t } = useTranslation();
  return (list: Stay[], more: number): string => {
    if (!list.length) return "";
    const names = list.map((s) => s.ip || dash(s.mac)).filter((x) => x !== "—");
    const rest = more + (list.length - names.length);
    return [names.join("、"), rest > 0 ? t("ports.moreDevices", { n: rest }) : ""].filter(Boolean).join(" ");
  };
}

// Pairs is a list of figures: the name on the left, the value on the right.
export function Pairs({ rows, testId }: { rows: { k: string; v: ReactNode; bad?: "critical" | "degraded" | false; id?: string }[]; testId?: string }) {
  return (
    <dl className="text-sm" data-testid={testId}>
      {rows.map((r) => (
        <div key={r.k} className="flex items-baseline justify-between gap-3 border-t border-bg-3 py-1.5" data-testid={r.id}>
          <dt className="shrink-0 text-xs text-slate-400">{r.k}</dt>
          <dd className={cn("min-w-0 text-right font-semibold tabular-nums", r.bad === "critical" ? "text-state-critical" : r.bad === "degraded" ? "text-state-degraded" : "text-slate-100")}>{r.v}</dd>
        </div>
      ))}
    </dl>
  );
}

// Sub is the title of a part of a panel.
export function Sub({ children, note }: { children: ReactNode; note?: ReactNode }) {
  return (
    <h3 className="mb-1 flex flex-wrap items-baseline gap-x-2 text-sm font-semibold text-slate-100">
      {children}
      {note ? <span className="text-xs font-normal text-slate-400">{note}</span> : null}
    </h3>
  );
}
