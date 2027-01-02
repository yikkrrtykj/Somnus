import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Plus } from "lucide-react";
import { INK, SERIES } from "@/lib/palette";
import { liveSelection } from "@/lib/select";
import { cn } from "@/lib/utils";
import { align, flatten, smoke, useHistory, useHistoryMany, windowOf, MAX_TARGETS, type Flat, type HistorySeries, type Smoke } from "@/live/history";
import { bare, dash, neverAnswered, pingState, type PingResult, type PingView as PingBody } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { routeHref, routeKeyOf, TRACED_GROUPS } from "@/live/routes";
import { Chart } from "../Chart";
import { PingChart } from "../PingChart";
import { fmtMs, fmtPct } from "../format";
import { setParam, useHashRoute, useTime } from "../time";
import { Panel, StatePill } from "../ui";
import { DataState } from "./Bigscreen";
import { pingCSVHref } from "@/live/wanHistory";
import type { TopoPublished } from "@/live/topology";
import { useSignedIn } from "@/lib/session";
import { SignIn } from "@/pages/Login";
import { askedOf, CustomForm, EditButton, IdleCard, isService, useCanAdd, useIdleReason, type CustomRow } from "./PingCustom";

// D2 Ping on the real ping domain and Ping history: fixed groups and a
// responsive wall (5 / 4 / 3 / 2 / 1 columns), current reading per target
// with its RTT + loss history (real timestamps, LIVE / HISTORY from the
// global time context), multi-target compare (at most 4, the server
// bound). A device can be added on the page itself (PingCustom.tsx).
// Missing, lost, unknown and a true zero are distinct readings.

export const MAX_COMPARE = MAX_TARGETS;

// The group order and the label keys; players belong to the tournament.
const GROUPS: [string, string][] = [
  ["core", "Core"],
  ["firewall_vip", "FW"],
  ["firewall_unit", "FWUnit"],
  ["isp", "ISP"],
  ["wan", "WAN"],
  ["stage", "Stage"],
  ["distribution", "Dist"],
  ["access", "Access"],
  ["server", "Server"],
  ["ap_icmp", "AP"],
  ["custom", "Custom"],
];
const label = (g: string) => GROUPS.find(([c]) => c === g)?.[1] ?? "Custom";

export type Reading = "ok" | "lost" | "missing" | "noPing" | "unknown";

// VB-13: the job infra-dist-ping probes distribution and access
// switches alike. Its targets are shown as access switches when their
// device's own role (identity, from the topology domain) says so; the
// Ping contract (jobs, groups, series) is unchanged.
export function displayGroup(p: PingResult, roles: Map<string, string>): string {
  if (p.group === "distribution" && p.device_id) {
    const r = roles.get(p.device_id);
    if (r === "access" || r === "stage") return "access";
  }
  return p.group;
}

// Columns of the wall at the current width (the .ping-wall breakpoints).
function useWallCols(): number {
  const of = () => {
    const w = window.innerWidth;
    return w >= 1600 ? 5 : w >= 1051 ? 4 : w >= 721 ? 3 : w >= 481 ? 2 : 1;
  };
  const [cols, setCols] = useState(of);
  useEffect(() => {
    const on = () => setCols(of());
    window.addEventListener("resize", on);
    return () => window.removeEventListener("resize", on);
  }, []);
  return cols;
}

function reading(p: PingResult): Reading {
  if (neverAnswered(p)) return "noPing";
  if (p.state === "unknown") return "unknown";
  if (p.state === "stale" || p.state === "expired" || !p.sample_at) return "missing";
  if (p.state === "down") return "lost";
  return "ok";
}

// Two and more pings lost in a row lately, told on when it answers again: one
// is what the loss says already, and a device that is down has its own word.
export function MostLost({ p }: { p: { most_lost?: number; state: string } }) {
  const { t } = useTranslation();
  if (!p.most_lost || p.most_lost < 2 || !["up", "degraded"].includes(p.state)) return null;
  return (
    <span className="whitespace-nowrap text-state-degraded" title={t("proto.ping.mostLostHint")} data-testid="most-lost">
      {t("proto.ping.mostLost", { n: p.most_lost })}
    </span>
  );
}

const troubled = (p: PingResult) => ["critical", "degraded"].includes(pingState(p.state));

export function flatStats(f: Flat) {
  const r = f.rtt.filter((x): x is number => x !== null);
  const l = f.loss.filter((x): x is number => x !== null);
  const sorted = [...r].sort((a, b) => a - b);
  return {
    avg: r.length ? r.reduce((a, b) => a + b, 0) / r.length : null,
    p95: sorted.length ? (sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95))] ?? null) : null,
    max: sorted.length ? (sorted[sorted.length - 1] ?? null) : null,
    // loss over answered or lost probes; no probes → no value (not 0%).
    loss: l.length ? (l.reduce((a, b) => a + b, 0) / l.length) * 100 : null,
    samples: l.length,
    missing: f.loss.length - l.length,
  };
}

// A device added by its domain name shows both the name and the address
// that is pinged now.
const addressOf = (p: PingResult, own?: CustomRow) => (own?.kind === "dns" ? `${askedOf(own)} (${dash(p.address)})` : own ? askedOf(own) : dash(p.address));

interface Item {
  p: PingResult;
  hist?: HistorySeries;
  range?: [number, number];
  selected: boolean;
  onToggle: () => void;
  disabled: boolean;
  // The entry of a device added on this page.
  own?: CustomRow;
  onEdit?: (id: string) => void;
}

function Card({ p, hist, range, selected, onToggle, disabled, own, onEdit }: Item) {
  const { t } = useTranslation();
  const r = reading(p);
  const state = pingState(p.state);
  const f = useMemo(() => flatten(hist), [hist]);
  // A service that does not answer lost no packet.
  const lost = isService(own) ? "proto.ping.failed" : "proto.ping.loss";
  const card = (
    <button
      type="button"
      onClick={onToggle}
      disabled={disabled && !selected}
      aria-pressed={selected}
      className={cn(
        "w-full min-w-0 border p-2 text-left transition-colors hover:bg-bg-2 disabled:cursor-not-allowed disabled:opacity-60",
        selected ? "border-sky-400/80 ring-1 ring-sky-400/50" : state === "critical" ? "border-state-critical/70" : state === "degraded" ? "border-state-degraded/60" : "border-transparent border-t-bg-3",
      )}
      data-testid={`ping-card-${p.id}`}
      data-reading={r}
      data-state={state}
      data-history-points={f.t.length}
    >
      <div className={cn("flex items-start justify-between gap-1", own && onEdit ? "pr-7" : "")}>
        <div className="min-w-0">
          <div className="truncate text-sm font-semibold text-slate-100">{bare(p.name) || "—"}</div>
          <div className="truncate text-xs tabular-nums text-slate-500">
            {addressOf(p, own)}
            {own?.wall ? ` · ${t("proto.ping.add.onWall")}` : ""}
          </div>
        </div>
        <StatePill state={state} device hideText />
      </div>
      <div className="mt-1 flex flex-wrap items-baseline gap-x-3 text-xs tabular-nums">
        <span className="text-sm font-semibold text-slate-100" data-testid={`ping-card-${p.id}-rtt`}>
          {r === "ok" ? fmtMs(p.rtt_ms) : t(`proto.ping.reading.${r}`)}
        </span>
        <span className="text-slate-400">
          {t(lost)} {fmtPct(p.loss === null ? null : p.loss * 100, 1)}
        </span>
        <MostLost p={p} />
      </div>
      <PingChart hist={hist} window={range} height={58} compact service={isService(own)} />
    </button>
  );
  if (!own || !onEdit) return card;
  return (
    <div className="relative min-w-0">
      {card}
      <EditButton row={own} onEdit={onEdit} corner />
    </div>
  );
}

function TableRow({ p, g, hist, range, selected, onToggle, disabled, own, onEdit }: Item & { g: string }) {
  const { t } = useTranslation();
  const r = reading(p);
  const state = pingState(p.state);
  return (
    <tr className={cn("border-t border-bg-3", state === "critical" ? "bg-state-critical/10" : state === "degraded" ? "bg-state-degraded/5" : "")} data-testid={`ping-row-${p.id}`} data-state={state} data-reading={r}>
      <td className="py-0.5 pl-1">
        <input type="checkbox" checked={selected} disabled={disabled && !selected} onChange={onToggle} aria-label={t("proto.ping.compare")} data-testid={`ping-row-${p.id}-select`} />
      </td>
      <td className="whitespace-nowrap text-slate-400">{t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core")}</td>
      <td className="max-w-[16rem] truncate font-medium text-slate-100" title={p.name}>
        {p.name}
      </td>
      <td className="w-8">{own && onEdit ? <EditButton row={own} onEdit={onEdit} /> : null}</td>
      <td className="whitespace-nowrap tabular-nums text-slate-400">{addressOf(p, own)}</td>
      <td>
        <StatePill state={state} device />
      </td>
      <td className="whitespace-nowrap text-right font-semibold tabular-nums text-slate-100">{r === "ok" ? fmtMs(p.rtt_ms) : t(`proto.ping.reading.${r}`)}</td>
      <td className="whitespace-nowrap text-right tabular-nums text-slate-400">
        <span className="mr-2">
          <MostLost p={p} />
        </span>
        {fmtPct(p.loss === null ? null : p.loss * 100, 1)}
      </td>
      <td className="w-[38%] min-w-[12rem] py-0.5 pr-1">
        <PingChart hist={hist} window={range} height={30} compact service={isService(own)} />
      </td>
    </tr>
  );
}

// What a target is, beside its name: a line's gateway and its outside address
// carry the name of the line both.
function Compare({ ws, targets, gOf, ownOf }: { ws?: string; targets: PingResult[]; gOf: (p: PingResult) => string; ownOf: (p: PingResult) => CustomRow | undefined }) {
  const { t } = useTranslation();
  const kind = (p: PingResult) => t(`proto.ping.group.${label(gOf(p))}` as "proto.ping.group.Core");
  const told = (p: PingResult) => `${bare(p.name)} ${kind(p)} ${addressOf(p, ownOf(p))}`;
  const time = useTime();
  const keys = targets.map((p) => p.key);
  const hist = useHistory(ws, keys, time.from, time.to, time.range.mode === "live");
  const all = useMemo(() => targets.map((p) => ({ p, f: flatten(hist.data?.series.find((s) => s.key === p.key)) })), [targets, hist.data]);
  const window = windowOf(hist.data);
  const drawn = useMemo(() => targets.map((p) => ({ p, s: smoke(hist.data?.series.find((x) => x.key === p.key), windowOf(hist.data)) })), [targets, hist.data]);
  // One time axis: the union of every target's own times.
  const tt = [...new Set(drawn.flatMap(({ s }) => s.t))].sort((a, b) => a - b);
  const on = (s: Smoke, v: (number | null)[]) => align(tt, s.t, v);
  const band = (s: Smoke, v: (number | null)[]) => on(s, v).map((x) => x ?? null);
  const spread = (s: Smoke) => (s.step ? { step: s.step, lo: band(s, s.lo), hi: band(s, s.hi), p10: band(s, s.p10), p90: band(s, s.p90) } : undefined);
  return (
    // At the bottom of the window as long as the page goes on below, so that
    // a click on any card is answered where it is made.
    <Panel
      testId="ping-compare"
      className="sticky bottom-0 z-20 max-h-[55vh] overflow-y-auto border-sky-400/60 bg-bg-1 shadow-[0_-8px_24px_rgba(0,0,0,0.5)]"
      title={
        <>
          {targets.length === 1 && targets[0] ? told(targets[0]) : t("proto.ping.compare")}
          <span className="ml-2 text-xs font-normal text-slate-400" data-testid="ping-compare-count">
            {targets.length < MAX_COMPARE ? t("proto.ping.pickMore", { n: MAX_COMPARE - targets.length }) : t("proto.ping.pickFull", { n: MAX_COMPARE })}
          </span>
        </>
      }
      extra={
        <>
          <span>{t(time.range.mode === "live" ? "proto.ping.modeLive" : "proto.ping.modeHistory")}</span>
          {targets.length === 1 && targets[0] && TRACED_GROUPS.includes(targets[0].group) ? (
            <a className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300" href={routeHref(routeKeyOf(targets[0]))} data-testid="ping-route">
              {t("proto.ping.route")}
            </a>
          ) : null}
          {ws ? (
            <a className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300" href={pingCSVHref(ws, keys, time.range, time.now)} download data-testid="ping-export-csv">
              {t("proto.ping.exportCsv")}
            </a>
          ) : null}
          <button type="button" className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300" onClick={() => setParam("sel", undefined)} data-testid="ping-compare-clear">
            {t("proto.ping.clear")}
          </button>
        </>
      }
    >
      {!hist.data ? (
        <DataState status={hist.isLoading ? "loading" : hist.error ? "error" : "loading"} testId="ping-compare-state" />
      ) : (
        <>
          <div className="grid grid-cols-1 gap-2 xl:grid-cols-2">
            <div className="min-w-0">
              <h3 className="mb-1 text-xs text-slate-400">{t("proto.ping.rttTrend")}</h3>
              <Chart testId="ping-compare-rtt" t={tt} range={window} unit="ms" height={150} legendList series={drawn.map(({ p, s }, i) => ({ label: told(p), color: SERIES[i] ?? INK.quiet, values: on(s, s.mid), smoke: spread(s), dots: s.step ? undefined : on(s, s.own) }))} />
            </div>
            <div className="min-w-0">
              <h3 className="mb-1 text-xs text-slate-400">{t("proto.ping.lossPulses")}</h3>
              <Chart
                testId="ping-compare-loss"
                t={tt}
                range={window}
                unit="ratio"
                height={150}
                legendList
                series={drawn.map(({ p, s }, i) => ({ label: `${told(p)} ${t("proto.ping.loss")}`, color: SERIES[i] ?? INK.quiet, values: on(s, s.loss), bars: true }))}
              />
            </div>
          </div>
          <div className="relative mt-2 overflow-x-auto">
            <table className="w-full min-w-[720px] text-xs tabular-nums [&_td]:pr-3 [&_th]:pr-3" data-testid="ping-stats">
              <thead className="text-slate-400">
                <tr>
                  <th className="py-1 text-left font-normal">{t("proto.ping.target")}</th>
                  <th className="text-left font-normal">{t("proto.ping.groupCol")}</th>
                  <th className="text-left font-normal">{t("proto.ping.address")}</th>
                  <th className="text-right font-normal">{t("proto.ping.avg")}</th>
                  <th className="text-right font-normal">{t("proto.ping.p95")}</th>
                  <th className="text-right font-normal">{t("proto.ping.max")}</th>
                  <th className="text-right font-normal">{t("proto.ping.loss")}</th>
                  <th className="text-right font-normal">{t("proto.ping.samples")}</th>
                  <th className="text-right font-normal">{t("proto.ping.missing")}</th>
                </tr>
              </thead>
              <tbody>
                {all.map(({ p, f }, i) => {
                  const st = flatStats(f);
                  return (
                    <tr key={p.key} className="border-t border-bg-3">
                      <td className="py-1">
                        <span className="mr-1 inline-block h-2 w-2 rounded-full" style={{ background: SERIES[i] }} aria-hidden />
                        {bare(p.name)}
                      </td>
                      <td className="text-slate-400">{kind(p)}</td>
                      <td className="text-slate-400">{addressOf(p, ownOf(p))}</td>
                      <td className="text-right">{fmtMs(st.avg)}</td>
                      <td className="text-right">{fmtMs(st.p95)}</td>
                      <td className="text-right">{fmtMs(st.max)}</td>
                      <td className="text-right">{fmtPct(st.loss, 2)}</td>
                      <td className="text-right">{st.samples}</td>
                      <td className="text-right">{st.missing}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Panel>
  );
}

export function PingView({ ws, screen }: { ws?: string; screen?: boolean }) {
  const { t } = useTranslation();
  const now = useNow();
  const time = useTime();
  const live = useLive(ws);
  const view = domainView<Omit<PingBody, "custom"> & { custom?: CustomRow[] | null }>(live, "ping", now);
  const topo = domainView<TopoPublished>(live, "topology", now);
  const roles = useMemo(() => new Map((topo.body?.nodes ?? []).map((n) => [n.id, n.role])), [topo.body]);
  const { params } = useHashRoute();
  const group = params.get("group") ?? "";
  const asTable = !screen && params.get("view") === "table";
  const cols = useWallCols();
  // Only where the server publishes such devices to the prober.
  // A visitor is asked to sign in first, and finds the form open then.
  const visitor = useSignedIn() === false;
  const mayAdd = !screen && !!view.body?.custom_enabled;
  const canAdd = useCanAdd(ws) && mayAdd;
  // The form: "new", the id of the device being changed, or closed.
  const [form, setForm] = useState<string | null>(null);
  const idleReason = useIdleReason();
  const targets = (view.body?.targets ?? []).filter((p) => p.group !== "player");
  const custom = view.body?.custom ?? [];
  const idle = screen ? [] : custom.filter((c) => !c.key);
  const ownOf = (p: PingResult) => (p.custom_id ? custom.find((c) => c.id === p.custom_id) : undefined);
  const gOf = (p: PingResult) => displayGroup(p, roles);
  // UX-14: keys of targets that no longer exist neither count nor block.
  const { selected, dropped } = liveSelection(params.get("sel"), targets.map((p) => p.key), MAX_COMPARE);
  const count = (g: string) => targets.filter((p) => !g || gOf(p) === g).length + (!g || g === "custom" ? idle.length : 0);
  const groups = GROUPS.map(([g]) => g).filter((g) => count(g) > 0);
  // The search and "only problems" narrow what is shown, never the counts.
  const [query, setQuery] = useState("");
  const onlyBad = !screen && params.get("bad") === "1";
  const needle = screen ? "" : query.trim().toLowerCase();
  const found = (...texts: (string | null | undefined)[]) => !needle || texts.some((x) => x?.toLowerCase().includes(needle));
  const inGroup = targets.filter((p) => !group || gOf(p) === group);
  const visible = inGroup.filter((p) => found(p.name, p.address, ownOf(p)?.address) && (!onlyBad || troubled(p)));
  // Not probed though it should be (its name does not resolve) is a problem too.
  const idleShown = idle.filter((c) => found(c.name, c.address) && (!onlyBad || c.enabled));
  const hist = useHistoryMany(ws, visible.map((p) => p.key), time.from, time.to, time.range.mode === "live");
  const toggle = (key: string) => {
    const next = selected.includes(key) ? selected.filter((x) => x !== key) : [...selected, key].slice(0, MAX_COMPARE);
    setParam("sel", next.join(","));
  };
  if (!view.body)
    return (
      <div className={cn("grid gap-2", screen ? "p-2" : "")} data-testid="view-ping">
        <DataState status={view.status} testId="ping-state" />
      </div>
    );
  const filtering = !!needle || onlyBad;
  const shown = (group ? [group] : groups).filter((g) => !filtering || visible.some((p) => gOf(p) === g) || (g === "custom" && idleShown.length > 0));
  const edit = canAdd
    ? (id: string) => {
        setForm(id);
        window.scrollTo({ top: 0 });
      }
    : undefined;
  const editing = custom.find((c) => c.id === form);
  const bad = inGroup.filter((p) => pingState(p.state) === "critical").length;
  const warn = inGroup.filter((p) => pingState(p.state) === "degraded").length;
  return (
    <div className={cn("flex flex-col gap-2", screen ? "p-2" : "")} data-testid="view-ping" data-status={view.status} data-layout={asTable ? "table" : "cards"}>
      {!screen ? (
        <div className="flex flex-wrap items-center gap-1">
          <div className="flex flex-wrap items-center gap-1" role="tablist" aria-label={t("proto.ping.groups")}>
            {["", ...groups].map((g) => (
              <button
                key={g || "all"}
                type="button"
                role="tab"
                aria-selected={group === g}
                className={cn("h-7 rounded px-2 text-xs", group === g ? "bg-bg-3 text-slate-100" : "text-slate-400 hover:bg-bg-2")}
                onClick={() => setParam("group", g || undefined)}
                data-testid={`ping-group-${g ? label(g) : "all"}`}
              >
                {g ? t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core") : t("proto.ping.all")}
                <span className="ml-1 tabular-nums text-slate-500">{count(g)}</span>
              </button>
            ))}
          </div>
          <span className="ml-2 text-xs tabular-nums" data-testid="ping-anomalies">
            {bad ? <span className="mr-2 text-state-critical">{t("proto.ping.countDown", { n: bad })}</span> : null}
            {warn ? <span className="text-state-degraded">{t("proto.ping.countWarn", { n: warn })}</span> : null}
          </span>
          <label className="flex h-7 cursor-pointer items-center gap-1.5 text-xs text-slate-300">
            <input type="checkbox" checked={onlyBad} onChange={() => setParam("bad", onlyBad ? undefined : "1")} data-testid="ping-only-bad" />
            {t("proto.ping.onlyBad")}
          </label>
          <input
            type="search"
            className="h-7 w-full rounded border border-bg-3 bg-bg-0 px-2 text-xs text-slate-100 sm:w-44"
            value={query}
            placeholder={t("proto.ping.search")}
            aria-label={t("proto.ping.search")}
            onChange={(e) => setQuery(e.target.value)}
            data-testid="ping-search"
          />
          {view.status === "stale" ? <StatePill state="stale" /> : null}
          {canAdd || (visitor && mayAdd) ? (
            <button
              type="button"
              className="ml-auto inline-flex h-8 items-center gap-1 rounded border border-bg-3 px-2.5 text-xs text-slate-100 hover:bg-bg-2"
              aria-expanded={form === "new"}
              onClick={() => setForm(form === "new" ? null : "new")}
              data-testid="ping-add"
            >
              <Plus size={14} aria-hidden />
              {t("proto.ping.add.open")}
            </button>
          ) : null}
          <div className={cn("flex items-center rounded border border-bg-3 p-0.5", canAdd || (visitor && mayAdd) ? "" : "ml-auto")} role="group" aria-label={t("proto.ping.layout")}>
            {(["cards", "table"] as const).map((m) => (
              <button
                key={m}
                type="button"
                aria-pressed={asTable === (m === "table")}
                className={cn("h-6 rounded px-2 text-xs", asTable === (m === "table") ? "bg-bg-3 text-slate-100" : "text-slate-400 hover:text-slate-200")}
                onClick={() => setParam("view", m === "table" ? "table" : undefined)}
                data-testid={`ping-view-${m}`}
              >
                {t(`proto.ping.view.${m}` as "proto.ping.view.cards")}
              </button>
            ))}
          </div>
        </div>
      ) : null}
      {visitor && mayAdd && form ? <SignIn /> : null}
      {canAdd && ws && (form === "new" || editing) ? <CustomForm key={`${ws}:${form}`} ws={ws} row={editing} onClose={() => setForm(null)} /> : null}
      {targets.length + idle.length === 0 ? (
        <p className="text-xs text-slate-400" data-testid="ping-empty">
          {t("proto.ping.noTargets")}
        </p>
      ) : null}
      {filtering && targets.length + idle.length > 0 && !shown.length ? (
        <p className="text-xs text-slate-400" data-testid="ping-none-found">
          {t(needle ? "proto.ping.noneFound" : "proto.ping.noneBad")}
        </p>
      ) : null}
      {hist.failed ? (
        <p className="text-xs text-slate-500" data-testid="ping-history-unavailable">
          {t("proto.ping.historyUnavailable")}
        </p>
      ) : null}
      {!screen && dropped > 0 ? (
        <p className="flex flex-wrap items-center gap-2 text-xs text-slate-400" data-testid="ping-sel-dropped">
          {t("proto.ping.selDropped", { n: dropped })}
          <button type="button" className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300 hover:bg-bg-2" onClick={() => setParam("sel", selected.join(",") || undefined)} data-testid="ping-sel-clean">
            {t("proto.ping.selClean")}
          </button>
        </p>
      ) : null}
      {asTable ? (
        <div className="overflow-x-auto border-t border-bg-3">
          <table className="w-full min-w-[760px] text-xs" data-testid="ping-table">
            <thead className="text-slate-400">
              <tr>
                <th className="w-6" />
                <th className="py-1 text-left font-normal">{t("proto.ping.groupCol")}</th>
                <th className="text-left font-normal">{t("proto.ping.target")}</th>
                <th className="w-8" />
                <th className="text-left font-normal">{t("proto.ping.address")}</th>
                <th className="text-left font-normal">{t("proto.ping.state")}</th>
                <th className="text-right font-normal">{t("proto.ping.rtt")}</th>
                <th className="text-right font-normal">{t("proto.ping.loss")}</th>
                <th className="pl-2 text-left font-normal">{t("proto.ping.rttTrend")}</th>
              </tr>
            </thead>
            <tbody>
              {shown.flatMap((g) =>
                visible
                  .filter((p) => gOf(p) === g)
                  .map((p) => (
                    <TableRow key={p.key} p={p} g={g} hist={hist.byKey.get(p.key)} range={hist.window} selected={selected.includes(p.key)} disabled={selected.length >= MAX_COMPARE} onToggle={() => toggle(p.key)} own={ownOf(p)} onEdit={edit} />
                  )),
              )}
              {shown.includes("custom")
                ? idleShown.map((c) => (
                    <tr key={c.id} className="border-t border-bg-3" data-testid={`ping-custom-idle-${c.id}`}>
                      <td />
                      <td className="whitespace-nowrap text-slate-400">{t("proto.ping.group.Custom")}</td>
                      <td className="max-w-[16rem] truncate font-medium text-slate-100">{c.name}</td>
                      <td className="w-8">{edit ? <EditButton row={c} onEdit={edit} /> : null}</td>
                      <td className="whitespace-nowrap tabular-nums text-slate-400">{askedOf(c)}</td>
                      <td colSpan={4} className="text-slate-400">
                        {idleReason(c)}
                      </td>
                    </tr>
                  ))
                : null}
            </tbody>
          </table>
        </div>
      ) : (
        // UI-R2 (O7): groups share the wall's rows; a small group takes the
        // columns it needs, never a whole row.
        <div className="ping-wall grid gap-x-2 gap-y-1.5" style={{ gridAutoFlow: "row dense" }}>
          {shown.map((g) => {
            const items = visible.filter((p) => gOf(p) === g);
            const waiting = g === "custom" ? idleShown : [];
            const span = Math.max(1, Math.min(items.length + waiting.length, cols));
            return (
              <section key={g} className="min-w-0" style={{ gridColumn: `span ${span} / span ${span}` }} aria-label={t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core")} data-testid={`ping-section-${label(g)}`}>
                <h2 className="mb-0.5 truncate text-xs font-semibold text-slate-400">
                  {t(`proto.ping.group.${label(g)}` as "proto.ping.group.Core")}
                  <span className="ml-1 font-normal tabular-nums text-slate-500">{items.length + waiting.length}</span>
                </h2>
                <div className="grid gap-2" style={{ gridTemplateColumns: `repeat(${span}, minmax(0, 1fr))` }}>
                  {items.map((p) => (
                    <Card key={p.key} p={p} hist={hist.byKey.get(p.key)} range={hist.window} selected={selected.includes(p.key)} disabled={selected.length >= MAX_COMPARE} onToggle={() => toggle(p.key)} own={ownOf(p)} onEdit={edit} />
                  ))}
                  {waiting.map((c) => (
                    <IdleCard key={c.id} row={c} onEdit={edit} />
                  ))}
                </div>
              </section>
            );
          })}
        </div>
      )}
      {!screen && selected.length ? <Compare ws={ws} gOf={gOf} ownOf={ownOf} targets={selected.map((k) => targets.find((p) => p.key === k)).filter((p): p is PingResult => !!p)} /> : null}
    </div>
  );
}
