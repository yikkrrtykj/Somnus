import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Play, RefreshCw, Square } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { NumberBox } from "@/components/NumberBox";
import { ApiError } from "@/lib/api";
import { roleFor, useSession } from "@/lib/session";
import { dhcpCooldownUntil, secondsLeft } from "@/lib/cooldown";
import { cn } from "@/lib/utils";
import { iperfActive, useDHCP, useDHCPActions, useIPerf, useIPerfActions, type DHCPBinding, type DHCPLeases, type DHCPPool, type IPerfTask } from "@/live/diagnostics";
import { MAP_LIMIT, activeLease, addressBlocks, addressState, comparePools, compressRanges, ipNum, poolBounds, sameScope, summaryUnknown, type AddrState } from "@/live/dhcpMap";
import { fmtBytes, fmtDateTime, fmtPct } from "../format";
import { Panel } from "../ui";

// V2.0-D F01: the V1 /dhcp pool view and iPerf3, on the Go runtimes (never
// simulated data). Pools are a metrics read; leases (addresses and MAC),
// the login test, a forced refresh and iPerf need Admin / Operator.

const btn = "inline-flex h-7 items-center gap-1 rounded border border-bg-3 bg-bg-2 px-2 text-xs text-slate-200 hover:bg-bg-3 disabled:opacity-50";
const levelText: Record<string, string> = { good: "text-state-normal", warn: "text-state-degraded", bad: "text-state-critical", unknown: "text-slate-400" };

function useCanRun(ws: string | undefined): boolean {
  const s = useSession();
  const r = roleFor(s.data, ws);
  return r === "admin" || r === "operator";
}

function useCode() {
  const { t, i18n } = useTranslation();
  return (code: string | undefined | null) => {
    if (!code) return "";
    const k = `live.code.${code}`;
    return i18n.exists(k) ? t(k as "live.code.dhcp_timeout") : code;
  };
}

const unknownOf = (p: DHCPPool, k: string) => (p.unknown ?? []).includes(k);

// Capacity as one segmented bar: leased, excluded, free, in the colours of the
// address map. Unknown parts are not drawn.
function CapacityBar({ p }: { p: DHCPPool }) {
  const { t } = useTranslation();
  const known = !unknownOf(p, "total") && !unknownOf(p, "leased") && !unknownOf(p, "excluded") && p.total > 0;
  if (!known) return <span className="text-slate-500">—</span>;
  const pc = (n: number) => `${Math.max(0, Math.min(100, (n / p.total) * 100))}%`;
  return (
    <span className="relative flex h-2 w-full min-w-[6rem] overflow-hidden rounded-sm bg-bg-3" role="img" aria-label={`${t("live.dhcp.segLeased")} ${p.leased} · ${t("live.dhcp.segExcluded")} ${p.excluded} · ${t("live.dhcp.segFree")} ${p.available}`} data-testid={`dhcp-bar-${p.name}`}>
      <span className={cn("h-full", p.level === "bad" ? "bg-state-critical" : p.level === "warn" ? "bg-state-degraded" : "bg-inuse")} style={{ width: pc(p.leased) }} />
      <span className="h-full bg-slate-700" style={{ width: pc(p.excluded) }} />
    </span>
  );
}

// In use is filled: green for a lease, blue for an excluded address somebody
// has all the same (V1); in use without a lease is only outlined in green.
// What nobody uses stays dark, excluded or not.
const cellTone: Record<AddrState, string> = {
  pool: "border-bg-3 bg-bg-0 text-slate-400",
  used: "border-inuse bg-inuse/70 font-semibold text-white",
  arp: "border-inuse bg-bg-0 font-semibold text-inuse",
  excluded: "border-transparent bg-bg-2 text-slate-600 line-through",
  "reserved-used": "border-sky-400 bg-sky-600 font-semibold text-white",
  conflict: "border-state-critical bg-state-critical/30 text-white font-semibold",
  inactive: "border-dotted border-slate-400 bg-transparent text-slate-300",
  unknown: "border-dashed border-slate-600 bg-transparent text-slate-500",
};

const filters = ["all", "attention", "active", "excluded"] as const;
type PoolFilter = (typeof filters)[number];
function matchesFilter(p: DHCPPool, f: PoolFilter): boolean {
  if (f === "active") return p.leased > 0;
  if (f === "excluded") return p.excluded > 0;
  if (f === "attention") return p.level === "warn" || p.level === "bad" || (p.conflicts ?? []).length > 0;
  return true;
}

// The pool directory (V1 layout, left column): name, range, leased count
// and utilisation; a search and a filter above it.
function PoolDirectory({ pools, selected, onSelect }: { pools: DHCPPool[]; selected: string | null; onSelect: (name: string) => void }) {
  const { t } = useTranslation();
  const [q, setQ] = useState("");
  const [f, setF] = useState<PoolFilter>("all");
  const needle = q.trim().toLowerCase();
  const visible = pools.filter((p) => matchesFilter(p, f) && (!needle || `${p.name} ${p.range} ${p.interface ?? ""}`.toLowerCase().includes(needle)));
  return (
    <aside className="flex min-h-0 flex-col gap-1" data-testid="dhcp-pools" data-visible={visible.length}>
      <div className="flex gap-1">
        <input className="h-7 min-w-0 flex-1 rounded border border-bg-3 bg-bg-0 px-2 text-slate-200" placeholder={t("live.dhcp.poolSearch")} aria-label={t("live.dhcp.poolSearch")} value={q} onChange={(e) => setQ(e.target.value)} data-testid="dhcp-pool-search" />
        <select className="h-7 rounded border border-bg-3 bg-bg-1 px-1 text-slate-200" value={f} onChange={(e) => setF(e.target.value as PoolFilter)} aria-label={t("live.dhcp.poolFilter")} data-testid="dhcp-pool-filter">
          {filters.map((x) => (
            <option key={x} value={x}>
              {t(`live.dhcp.filter.${x}` as "live.dhcp.filter.all")}
            </option>
          ))}
        </select>
      </div>
      <p className="text-xs text-slate-500">{t("live.dhcp.poolCount", { visible: visible.length, total: pools.length })}</p>
      <div className="flex max-h-[70vh] flex-col gap-1 overflow-y-auto pr-0.5">
        {visible.map((p) => {
          const on = p.name === selected;
          return (
            <button
              key={p.name}
              type="button"
              onClick={() => onSelect(p.name)}
              className={cn(
                "grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2 rounded border px-2 py-1 text-left hover:bg-bg-2",
                on ? "border-sky-500 bg-sky-950/40 shadow-[inset_3px_0_0_theme(colors.sky.400)]" : p.level === "bad" ? "border-state-critical/60" : p.level === "warn" ? "border-state-degraded/50" : "border-bg-3",
              )}
              aria-pressed={on}
              data-testid={`dhcp-pool-${p.name}`}
              data-level={p.level}
              data-vlan={p.vlan ?? ""}
            >
              <span className="min-w-0" data-testid={`dhcp-pool-open-${p.name}`}>
                <strong className="block truncate text-sm text-slate-100">{p.name}</strong>
                <small className="block truncate font-mono text-xs text-slate-500">{p.range || t("live.dhcp.noRange")}</small>
              </span>
              <span className="text-right tabular-nums">
                <b className={cn("block text-xs", levelText[p.level])}>{unknownOf(p, "leased") ? "—" : t("live.dhcp.usedN", { n: p.leased })}</b>
                <small className="block text-xs text-slate-400">{unknownOf(p, "utilization") ? "—" : fmtPct(p.utilization, 1)}</small>
              </span>
            </button>
          );
        })}
        {!visible.length ? <p className="text-slate-500">{t("live.dhcp.noMatch")}</p> : null}
      </div>
    </aside>
  );
}

// The IP address map of one pool (V1 layout): one cell per address of the
// range, by /24, coloured by lease, ARP, exclusion and conflict evidence.
function AddressMap({ p, leases, note }: { p: DHCPPool; leases: DHCPLeases | null; note: string }) {
  const { t } = useTranslation();
  const blocks = addressBlocks(p.range);
  const bind = new Map((leases?.bindings ?? []).map((b) => [b.ip, b]));
  const arpBy = new Map((leases?.arp ?? []).map((a) => [a.ip, a]));
  // R02: only active leases are leases; what was not read stays unknown.
  const active = [...bind.values()].filter((b) => activeLease(b.state)).map((b) => b.ip);
  const inactive = new Set([...bind.values()].filter((b) => !activeLease(b.state)).map((b) => b.ip));
  const known = { leases: !!leases, excluded: !unknownOf(p, "excluded_addresses"), conflicts: !unknownOf(p, "conflicts"), arp: !!leases && !leases.arp_warning };
  const sets = { conflicts: new Set(p.conflicts ?? []), excluded: new Set(p.excluded_addresses ?? []), leased: new Set(active), arp: new Set(arpBy.keys()), inactive, known };
  if (!blocks)
    return (
      <p className="text-slate-500" data-testid="dhcp-address-map-none">
        {poolBounds(p.range) ? t("live.dhcp.mapTooLarge", { n: MAP_LIMIT }) : t("live.dhcp.noRange")}
      </p>
    );
  const count: Record<AddrState, number> = { pool: 0, used: 0, arp: 0, excluded: 0, "reserved-used": 0, conflict: 0, inactive: 0, unknown: 0 };
  const cells = blocks.map((bl) => ({
    prefix: bl.prefix,
    cells: bl.ips.map((ip) => {
      const s = addressState(ip, sets);
      count[s]++;
      return { ip, s };
    }),
  }));
  const title = (ip: string, s: AddrState) => {
    const b = bind.get(ip);
    const a = arpBy.get(ip);
    const who = b ? [b.mac ?? b.client_id, b.expires].filter(Boolean).join(" · ") : a ? [a.mac, a.interface].filter(Boolean).join(" · ") : "";
    const what = s === "unknown" && !leases ? t("live.dhcp.cell.wait") : t(`live.dhcp.cell.${s}` as "live.dhcp.cell.pool");
    return `${ip} · ${what}${who ? ` · ${who}` : ""}`;
  };
  return (
    <section className="space-y-1" data-testid="dhcp-address-map" data-cells={JSON.stringify(count)}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-slate-400">
        {/* The last two are named only where the map has them. */}
        {(["pool", "used", "arp", "excluded", "reserved-used", "conflict", "inactive", "unknown"] as const).filter((s) => count[s] > 0 || (s !== "inactive" && s !== "unknown")).map((s) => (
          <span key={s} className="inline-flex items-center gap-1">
            <i className={cn("inline-block h-2.5 w-2.5 rounded-sm border", cellTone[s])} aria-hidden />
            {t(`live.dhcp.legend.${s}` as "live.dhcp.legend.pool")}
            <span className="tabular-nums text-slate-500">{count[s]}</span>
          </span>
        ))}
        {!leases ? <span className="text-slate-300">{note}</span> : null}
        {leases?.arp_warning ? (
          <span className="text-state-degraded" data-testid="dhcp-map-arp-warning">
            {t(`live.code.${leases.arp_warning}` as "live.code.arp_unsupported")}
          </span>
        ) : null}
      </div>
      {cells.map((bl) => (
        <div key={bl.prefix} className="grid grid-cols-[5.5rem_1fr] gap-2">
          <strong className="pt-0.5 font-mono text-xs text-slate-400">{`${bl.prefix}.0/24`}</strong>
          <div className="grid grid-cols-[repeat(auto-fill,minmax(2.1rem,1fr))] gap-[3px]">
            {bl.cells.map(({ ip, s }) => (
              <span key={ip} className={cn("rounded-sm border py-[1px] text-center font-mono text-xs leading-4", cellTone[s])} title={title(ip, s)} data-testid={`dhcp-ip-${ip}`} data-state={s}>
                {ip.slice(ip.lastIndexOf("."))}
              </span>
            ))}
          </div>
        </div>
      ))}
    </section>
  );
}

// The selected pool (V1 layout, right column): capacity card, the SVI
// evidence, excluded ranges and conflicts, the address map, then (once
// leases were read) its leases and the ARP entries of its range.
function PoolDetail({ p, leases, cooling, left, note }: { p: DHCPPool; leases: DHCPLeases | null; cooling: boolean; left: number; note: string }) {
  const { t } = useTranslation();
  const b = poolBounds(p.range);
  const inPool = (ip: string) => {
    const v = ipNum(ip);
    return !!b && v != null && v >= b[0] && v <= b[1];
  };
  const ex = compressRanges(p.excluded_addresses ?? []);
  const cf = p.conflicts ?? [];
  const bindings = (leases?.bindings ?? []).filter((x) => inPool(x.ip));
  const num = (k: string, v: number) => (unknownOf(p, k) ? "—" : v);
  return (
    <section className="min-w-0 space-y-2 border-t border-bg-3 p-2" data-testid="dhcp-pool-detail" data-pool={p.name}>
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h4 className="text-sm font-semibold text-slate-100">{p.name}</h4>
        <span className="font-mono text-xs text-slate-400">{p.range}</span>
        <span className="text-slate-300">
          {t("live.dhcp.vlan")}: {p.vlan ? `${p.interface} · ${t("live.dhcp.sviAddr")} ${p.interface_address}` : <span className="text-slate-500" title={t("live.dhcp.vlanUnverifiedNote")}>{t("live.dhcp.vlanUnverified")}</span>}
        </span>
        <b className={cn("ml-auto text-lg tabular-nums", levelText[p.level])}>{unknownOf(p, "utilization") ? "—" : fmtPct(p.utilization, 1)}</b>
      </header>
      <CapacityBar p={p} />
      <dl className="grid grid-cols-5 gap-x-3 tabular-nums">
        {(
          [
            ["total", t("live.dhcp.total"), num("total", p.total)],
            ["leased", t("live.dhcp.kLeased"), num("leased", p.leased)],
            ["free", t("live.dhcp.kFree"), num("available", p.available)],
            ["excluded", t("live.dhcp.kExcluded"), num("excluded", p.excluded)],
            ["conflicts", t("live.dhcp.kConflicts"), unknownOf(p, "conflicts") ? "—" : cf.length],
          ] as const
        ).map(([k, label, v]) => (
          <div key={k} data-testid={`dhcp-detail-${k}`}>
            <dt className="text-xs text-slate-400">{label}</dt>
            <dd className={cn("text-sm font-semibold text-slate-100", k === "conflicts" && cf.length ? "text-state-critical" : k === "excluded" ? "text-slate-300" : "")}>{v}</dd>
          </div>
        ))}
      </dl>
      <div className="grid gap-x-4 gap-y-1 text-xs lg:grid-cols-2">
        <p className="font-mono text-slate-300" data-testid="dhcp-detail-excluded">
          <span className="font-sans text-slate-400">{t("live.dhcp.excludedRanges", { n: (p.excluded_addresses ?? []).length })}: </span>
          {unknownOf(p, "excluded_addresses") ? t("live.dhcp.notGiven") : ex.length ? ex.join(", ") : t("live.dhcp.noExcluded")}
        </p>
        <p className={cn("font-mono", cf.length ? "text-state-critical" : "text-slate-300")} data-testid="dhcp-detail-conflicts">
          <span className="font-sans text-slate-400">{t("live.dhcp.conflictList", { n: cf.length })}: </span>
          {unknownOf(p, "conflicts") ? t("live.dhcp.notGiven") : cf.length ? cf.join(", ") : t("live.dhcp.noConflicts")}
        </p>
      </div>
      <AddressMap p={p} leases={leases} note={note} />
      {leases ? (
        <div>
          <p className="text-slate-400" data-testid="dhcp-detail-leases" data-leases={bindings.length}>
            {t("live.dhcp.leasesInPool", { n: bindings.length })}
          </p>
          <LeaseTables l={{ ...leases, bindings, arp: (leases.arp ?? []).filter((x) => inPool(x.ip)) }} cooling={cooling} left={left} />
        </div>
      ) : (
        <p className="text-slate-500" data-testid="dhcp-detail-no-leases">
          {note}
        </p>
      )}
    </section>
  );
}

// Leases and ARP as tables (UI-R2-E): searchable by IP, MAC or client
// identifier; a MAC only where the device gave evidence for one; the L3
// interface is not a switch port (shown as unknown). The rows as read stay
// available as technical detail.
function LeaseTables({ l, cooling, left }: { l: DHCPLeases; cooling: boolean; left: number }) {
  const { t, i18n } = useTranslation();
  const code = useCode();
  const [tab, setTab] = useState<"leases" | "arp">("leases");
  const [q, setQ] = useState("");
  const [type, setType] = useState("");
  const bindings = l.bindings ?? [];
  const arp = l.arp ?? [];
  const arpBy = new Map(arp.map((a) => [a.ip, a]));
  const needle = q.trim().toLowerCase().replace(/[.:-]/g, "");
  const hit = (b: DHCPBinding) => {
    if (!needle) return true;
    const hay = [b.ip, b.mac, b.client_id, arpBy.get(b.ip)?.mac].filter(Boolean).map((x) => (x as string).toLowerCase().replace(/[.:-]/g, ""));
    return hay.some((h) => h.includes(needle)) || b.ip.includes(q.trim());
  };
  const types = [...new Set(bindings.map((b) => b.type).filter(Boolean))] as string[];
  const rows = (tab === "leases" ? bindings : arp).filter((b) => hit(b) && (tab === "arp" || !type || b.type === type));
  const LIMIT = 500;
  const th = "px-1.5 py-1 text-left font-normal";
  const at = fmtDateTime(Math.floor(Date.parse(l.captured_at) / 1000), i18n.language);
  return (
    <div className="mt-1 space-y-1" data-testid="dhcp-lease-table" data-rows={rows.length}>
      <div className="flex flex-wrap items-center gap-2">
        <div className="flex rounded border border-bg-3 p-0.5" role="tablist">
          {(["leases", "arp"] as const).map((x) => (
            <button key={x} type="button" role="tab" aria-selected={tab === x} className={cn("h-6 rounded px-2", tab === x ? "bg-bg-3 text-slate-100" : "text-slate-400")} onClick={() => setTab(x)} data-testid={`dhcp-tab-${x}`}>
              {x === "leases" ? t("live.dhcp.bindingsN", { n: bindings.length }) : t("live.dhcp.arpN", { n: arp.length })}
            </button>
          ))}
        </div>
        <input className="h-7 w-56 rounded border border-bg-3 bg-bg-0 px-2 text-slate-200" placeholder={t("live.dhcp.search")} aria-label={t("live.dhcp.search")} value={q} onChange={(e) => setQ(e.target.value)} data-testid="dhcp-search" />
        {tab === "leases" && types.length > 1 ? (
          <select className="h-7 rounded border border-bg-3 bg-bg-1 px-1 text-slate-200" value={type} onChange={(e) => setType(e.target.value)} aria-label={t("live.dhcp.type")} data-testid="dhcp-type-filter">
            <option value="">{t("live.dhcp.allTypes")}</option>
            {types.map((x) => (
              <option key={x} value={x}>
                {x}
              </option>
            ))}
          </select>
        ) : null}
        <span className="text-slate-400" data-testid="dhcp-leases-at">
          {t("live.dhcp.leasesAt", { time: at })}
          {cooling ? ` · ${t("live.dhcp.keptDuringCooldown", { s: left })}` : ""}
        </span>
      </div>
      <div className="relative max-h-[28rem] overflow-auto rounded border border-bg-3">
        <table className="w-full min-w-[44rem] text-xs tabular-nums">
          <thead className="sticky top-0 bg-bg-2 text-xs text-slate-400">
            {tab === "leases" ? (
              <tr>
                <th className={th}>{t("live.dhcp.ip")}</th>
                <th className={th}>{t("live.dhcp.mac")}</th>
                <th className={th}>{t("live.dhcp.clientId")}</th>
                <th className={th}>{t("live.dhcp.expires")}</th>
                <th className={th}>{t("live.dhcp.type")}</th>
                <th className={th}>{t("live.dhcp.leaseState")}</th>
                <th className={th}>{t("live.dhcp.iface")}</th>
                <th className={th}>{t("live.dhcp.arpMac")}</th>
              </tr>
            ) : (
              <tr>
                <th className={th}>{t("live.dhcp.ip")}</th>
                <th className={th}>{t("live.dhcp.mac")}</th>
                <th className={th}>{t("live.dhcp.age")}</th>
                <th className={th}>{t("live.dhcp.iface")}</th>
                <th className={th}>{t("live.dhcp.port")}</th>
                <th className={th}>{t("live.dhcp.lease")}</th>
              </tr>
            )}
          </thead>
          <tbody className="text-slate-200">
            {rows.slice(0, LIMIT).map((b) => {
              const a = arpBy.get(b.ip);
              const mismatch = tab === "leases" && !!b.mac && !!a?.mac && a.mac !== b.mac;
              return tab === "leases" ? (
                <tr key={b.ip} className="border-t border-bg-3" data-testid={`dhcp-lease-${b.ip}`} title={b.detail}>
                  <td className="px-1.5 py-0.5">{b.ip}</td>
                  <td className="px-1.5 font-mono">{b.mac ?? <span className="font-sans text-slate-500" title={t("live.dhcp.macUnknownNote")}>{t("live.dhcp.unknown")}</span>}</td>
                  <td className="max-w-[14rem] truncate px-1.5 font-mono text-xs text-slate-400" title={b.client_id}>
                    {b.client_id ?? "—"}
                  </td>
                  <td className="whitespace-nowrap px-1.5">{b.expires ? (b.expires === "Infinite" ? t("live.dhcp.infinite") : b.expires) : "—"}</td>
                  <td className="px-1.5">{b.type ?? "—"}</td>
                  <td className="px-1.5">{b.state ?? "—"}</td>
                  <td className="px-1.5">{b.interface ?? "—"}</td>
                  <td className={cn("px-1.5 font-mono", mismatch ? "text-state-degraded" : "text-slate-400")} title={mismatch ? t("live.dhcp.arpMismatch") : undefined} data-mismatch={mismatch || undefined}>
                    {a?.mac ?? "—"}
                  </td>
                </tr>
              ) : (
                <tr key={b.ip} className="border-t border-bg-3" data-testid={`dhcp-arp-${b.ip}`} title={b.detail}>
                  <td className="px-1.5 py-0.5">{b.ip}</td>
                  <td className="px-1.5 font-mono">{b.mac ?? "—"}</td>
                  <td className="px-1.5">{b.age_minutes === undefined ? t("live.dhcp.ownEntry") : t("live.dhcp.ageMin", { n: b.age_minutes })}</td>
                  <td className="px-1.5">{b.interface ?? "—"}</td>
                  <td className="px-1.5 text-slate-500" title={t("live.dhcp.portUnknownNote")}>
                    {t("live.dhcp.unknown")}
                  </td>
                  <td className="px-1.5 text-slate-400">{bindings.some((x) => x.ip === b.ip) ? t("live.dhcp.hasLease") : "—"}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {rows.length > LIMIT ? <p className="text-slate-400">{t("live.dhcp.limited", { n: LIMIT, total: rows.length })}</p> : null}
      {l.arp_warning ? <p className="text-state-degraded">{code(l.arp_warning)}</p> : null}
      <details className="text-xs text-slate-500" data-testid="dhcp-raw">
        <summary className="cursor-pointer">{t("live.dhcp.raw")}</summary>
        <pre className="max-h-48 overflow-auto whitespace-pre-wrap font-mono">{rows.slice(0, LIMIT).map((b) => `${b.ip}  ${b.detail}`).join("\n")}</pre>
      </details>
    </div>
  );
}

export function DHCPPanel({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const code = useCode();
  const can = useCanRun(ws);
  const q = useDHCP(ws);
  const act = useDHCPActions(ws);
  const v = q.data;
  const d = v?.dashboard;
  // UX-10: the per-device cooldown is a wait, not a failure: the last data
  // and the actions stay, the actions are disabled with a live countdown,
  // and the panel re-reads by itself when it ends.
  const ends = [
    dhcpCooldownUntil(q.error, q.errorUpdatedAt, v, q.dataUpdatedAt),
    dhcpCooldownUntil(null, 0, act.leases.data, act.leases.submittedAt),
    ...[act.refresh, act.leases, act.test, act.probeHostKey].map((m) => dhcpCooldownUntil(m.error, m.submittedAt, undefined, 0)),
  ].filter((x): x is number => x !== null);
  const cooldownUntil = ends.length ? Math.max(...ends) : null;
  const actionError = [act.refresh.error, act.leases.error, act.test.error, act.probeHostKey.error].find((e) => e && !(e instanceof ApiError && e.status === 429));
  const rateLimited = q.error instanceof ApiError && q.error.status === 429;
  const [now, setNow] = useState(() => Date.now());
  const cooling = cooldownUntil !== null && cooldownUntil > now;
  useEffect(() => {
    if (cooldownUntil === null || cooldownUntil <= Date.now()) return;
    setNow(Date.now());
    const id = setInterval(() => {
      const n = Date.now();
      setNow(n);
      if (n >= cooldownUntil) {
        clearInterval(id);
        void q.refetch();
      }
    }, 1000);
    return () => clearInterval(id);
    // q.refetch is stable for the query.
  }, [cooldownUntil]);
  const left = secondsLeft(cooldownUntil, now);
  // VB-21 / UX-10: the last good lease read stays on screen through the
  // device cooldown and through a refused (429) or failed later read.
  const [leases, setLeases] = useState<DHCPLeases | null>(null);
  useEffect(() => {
    if (act.leases.data) setLeases(act.leases.data);
  }, [act.leases.data]);
  // RC.4: the pool shown in the drill-down (kept across refreshes by name).
  const [pool, setPool] = useState<string | null>(null);
  // V1: pools by first address; the first is selected by default.
  const pools = [...(d?.pools ?? [])].sort(comparePools);
  const selected = pools.find((p) => p.name === pool) ?? pools[0] ?? null;
  // R02: leases join the pool picture only from the same read scope
  // (configuration and device); otherwise the map stays unconfirmed.
  const poolLeases = leases && sameScope(leases.scope, v?.scope) ? leases : null;
  const gapMin = poolLeases && v?.captured_at ? Math.round(Math.abs(Date.parse(poolLeases.captured_at) - Date.parse(v.captured_at)) / 60000) : 0;
  const su = (k: string) => summaryUnknown(d?.summary.unknown, k);
  const state = rateLimited ? (v ? (v.state ?? "unknown") : "cooldown") : q.error ? "error" : (v?.state ?? "unknown");
  const busy = act.refresh.isPending || act.leases.isPending || act.test.isPending || act.probeHostKey.isPending;
  const blocked = busy || cooling;
  const wait = cooling ? ` (${t("live.dhcp.waitS", { s: left })})` : "";
  const configured = !!v?.configured || rateLimited;
  // Which addresses are in use is what the page is for, so the leases are read
  // with the pools (V1), once for each read scope. The device may ask for a
  // pause first; a refused login is not tried again by itself.
  const asked = useRef<string>();
  const leasesRefused = act.leases.error instanceof ApiError && act.leases.error.status === 429;
  useEffect(() => {
    if (!can || blocked || poolLeases || v?.state !== "valid" || !v.scope || (asked.current === v.scope && !leasesRefused)) return;
    asked.current = v.scope;
    act.leases.mutate();
    // The mutation itself is stable.
  }, [can, blocked, poolLeases, v?.state, v?.scope, leasesRefused]);
  const leasesDue = !act.leases.error || leasesRefused;
  const leaseNote = !can ? t("live.dhcp.operatorOnly") : act.leases.isPending ? t("live.dhcp.readingLeases") : cooling && leasesDue ? t("live.dhcp.leasesIn", { s: left }) : t("live.dhcp.loadLeases");
  const hostKeyStatus = v?.ssh_host_key_status;
  const hostKeyTone = hostKeyStatus === "trusted" ? "text-state-normal" : hostKeyStatus === "mismatch" ? "text-state-critical" : "text-state-degraded";
  return (
    <Panel
      testId="diag-dhcp"
      title={t("proto.diag.dhcp")}
      state={state === "valid" ? "normal" : state === "stale" || state === "cooldown" ? "stale" : state === "unconfigured" ? "unconfigured" : state === "error" ? "critical" : "unknown"}
      extra={
        <>
          <span data-testid="dhcp-state" data-state={state}>
            {t(`live.dhcp.state.${state}` as "live.dhcp.state.valid")}
          </span>
          {can && configured ? (
            <>
              <button type="button" className={btn} disabled={blocked} onClick={() => act.refresh.mutate()} data-testid="dhcp-refresh" data-cooldown={cooling ? left : undefined}>
                <RefreshCw className="h-3.5 w-3.5" aria-hidden />
                {t("live.dhcp.refresh")}
                {wait}
              </button>
              <button type="button" className={btn} disabled={blocked} onClick={() => act.leases.mutate()} data-testid="dhcp-leases">
                {t("live.dhcp.leases")}
              </button>
              <button type="button" className={btn} disabled={blocked} onClick={() => act.test.mutate()} data-testid="dhcp-test">
                {t("live.dhcp.test")}
              </button>
              {v?.kind === "cisco_ssh" ? (
                <button type="button" className={btn} disabled={blocked} onClick={() => act.probeHostKey.mutate(undefined)} data-testid="dhcp-probe-hostkey">
                  {t("live.dhcp.probeHostKey")}
                </button>
              ) : null}
            </>
          ) : null}
        </>
      }
    >
      {q.error && !rateLimited ? (
        <ErrorText error={q.error} />
      ) : !v ? (
        rateLimited ? (
          <p className="text-xs text-state-stale" data-testid="dhcp-rate-limited" data-left={left}>
            {cooling ? t("live.dhcp.cooldownFirst", { s: left }) : t("live.dhcp.refreshing")}
          </p>
        ) : (
          <p className="text-xs text-slate-400">{t("live.status.loading")}</p>
        )
      ) : !v.configured ? (
        <p className="text-xs text-slate-400" data-testid="dhcp-unconfigured">
          {t("live.dhcp.unconfigured")}
        </p>
      ) : (
        <div className="space-y-1.5 text-xs">
          <p className="flex flex-wrap items-center gap-x-3 text-slate-400" data-testid="dhcp-freshness">
            <span data-testid="dhcp-kind">{t(`live.dhcp.kind.${v.kind ?? "kea"}` as "live.dhcp.kind.kea")}</span>
            {hostKeyStatus ? (
              <span className={hostKeyTone} data-testid="dhcp-ssh-hostkey-status" data-status={hostKeyStatus}>
                {t(`live.dhcp.hostKeyStatus.${hostKeyStatus}` as "live.dhcp.hostKeyStatus.trusted")}
                {v.ssh_host_key_fingerprint ? ` · ${v.ssh_host_key_fingerprint}` : ""}
              </span>
            ) : null}
            {v.captured_at ? <span>{t("live.dhcp.captured", { time: fmtDateTime(Math.floor(Date.parse(v.captured_at) / 1000), i18n.language), age: Math.round(v.cache_age_seconds) })}</span> : null}
            {v.refreshing ? <span className="text-sky-300">{t("live.dhcp.refreshing")}</span> : null}
          </p>
          {cooling ? (
            <p className="text-state-stale" data-testid="dhcp-rate-limited" data-left={left}>
              {t("live.dhcp.rateLimitedNotice", { s: left })}
            </p>
          ) : null}
          {v.error ? (
            <p className="text-state-critical" data-testid="dhcp-error" data-code={v.error}>
              {code(v.error)}
              {v.dashboard ? ` · ${t("live.dhcp.lastGood")}` : ""}
            </p>
          ) : null}
          {d ? (
            <>
              <dl className="grid grid-cols-3 gap-1.5 tabular-nums sm:grid-cols-6" data-testid="dhcp-summary" data-conflicts={d.summary.conflict_count} data-unknown={(d.summary.unknown ?? []).join(",")}>
                {(
                  [
                    [t("live.dhcp.kPools"), d.summary.pool_count, "", ""],
                    [t("live.dhcp.kAllocatable"), su("total") ? "—" : d.summary.total, su("excluded") ? "" : t("live.dhcp.excludedN", { n: d.summary.excluded }), ""],
                    [t("live.dhcp.kLeased"), su("leased") ? "—" : d.summary.leased, "", ""],
                    [t("live.dhcp.kFree"), su("available") ? "—" : d.summary.available, "", ""],
                    [t("live.dhcp.kUtil"), su("utilization") ? "—" : fmtPct(d.summary.utilization, 1), "", su("utilization") ? "" : d.summary.utilization >= 90 ? "text-state-critical" : d.summary.utilization >= 80 ? "text-state-degraded" : ""],
                    [t("live.dhcp.kConflicts"), su("conflict_count") ? "—" : d.summary.conflict_count, (d.conflicts ?? []).slice(0, 3).join(", "), d.summary.conflict_count ? "text-state-critical" : ""],
                  ] as const
                ).map(([label, value, note, tone]) => (
                  <div key={label} className="border-t border-bg-3 px-2 py-1">
                    <dt className="text-xs text-slate-400">{label}</dt>
                    <dd className={cn("text-lg font-semibold leading-6 text-slate-100", tone)}>{value}</dd>
                    {note ? <dd className="truncate text-xs text-slate-500">{note}</dd> : null}
                  </div>
                ))}
              </dl>
              {leases && !poolLeases ? (
                <p className="text-state-degraded" data-testid="dhcp-scope-changed">
                  {t("live.dhcp.scopeChanged")}
                </p>
              ) : gapMin >= 5 ? (
                <p className="text-state-stale" data-testid="dhcp-time-gap" data-minutes={gapMin}>
                  {t("live.dhcp.timeGap", { n: gapMin })}
                </p>
              ) : null}
              {pools.length ? (
                <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-2 lg:grid-cols-[16rem_minmax(0,1fr)]">
                  <PoolDirectory pools={pools} selected={selected?.name ?? null} onSelect={setPool} />
                  {selected ? <PoolDetail p={selected} leases={poolLeases} cooling={cooling} left={left} note={leaseNote} /> : <span />}
                </div>
              ) : (
                <p className="text-slate-400">{t("live.dhcp.noPools")}</p>
              )}
              {(d.warnings ?? []).map((w) => (
                <p key={w} className="text-state-degraded">
                  {w.startsWith("failed:") ? t("live.dhcp.warningFailed", { what: w.slice("failed:".length) }) : t("live.dhcp.warning", { what: w.replace(/^unsupported:/, "") })}
                </p>
              ))}
            </>
          ) : null}
          {actionError ? <ErrorText error={actionError} /> : null}
          {act.probeHostKey.data ? (
            <p className="font-mono text-xs text-sky-300" data-testid="dhcp-probe-result">
              {t("live.dhcp.probeResult", {
                keyType: act.probeHostKey.data.key_type,
                fingerprint: act.probeHostKey.data.fingerprint_sha256,
                status: t(`live.dhcp.probeStatus.${act.probeHostKey.data.status}` as "live.dhcp.probeStatus.untrusted"),
              })}
            </p>
          ) : null}
          {act.test.data ? (
            <p className="text-state-normal" data-testid="dhcp-test-result">
              {act.test.data.host_key_fingerprint
                ? t("live.dhcp.testOkSsh", { level: act.test.data.privilege_level ?? "—", ms: act.test.data.latency_ms, fingerprint: act.test.data.host_key_fingerprint })
                : t("live.dhcp.testOk", { level: act.test.data.privilege_level ?? "—", ms: act.test.data.latency_ms })}
            </p>
          ) : null}
          {leases && !selected ? <LeaseTables l={leases} cooling={cooling} left={left} /> : null}
          {!can && !selected ? <p className="text-xs text-slate-500">{t("live.dhcp.operatorOnly")}</p> : null}
        </div>
      )}
    </Panel>
  );
}

function TaskView({ task }: { task: IPerfTask }) {
  const { t } = useTranslation();
  const code = useCode();
  return (
    <div className="space-y-1" data-testid="iperf-task" data-state={task.state}>
      <p className="flex flex-wrap gap-x-3 text-slate-300">
        <span className="font-medium">{task.label || task.server}</span>
        <span>{t(`live.iperf.state.${task.state}` as "live.iperf.state.running")}</span>
        {iperfActive(task) ? (
          <span className="tabular-nums" data-testid="iperf-progress">
            {t("live.iperf.progress", { phase: t(`live.iperf.phase.${task.phase}` as "live.iperf.phase.upload"), port: task.current_port ?? "—", pct: Math.round(task.percent) })}
          </span>
        ) : null}
        {task.message && task.state !== "complete" ? <span className="text-state-degraded">{code(task.message)}</span> : null}
      </p>
      {iperfActive(task) ? (
        <div className="h-1.5 w-full overflow-hidden rounded bg-bg-3" aria-hidden>
          <div className="h-full bg-sky-500 transition-[width]" style={{ width: `${Math.min(100, Math.max(0, task.percent))}%` }} />
        </div>
      ) : null}
      {(task.results ?? []).length ? (
        <table className="w-full text-left tabular-nums" data-testid="iperf-results">
          <thead className="text-xs text-slate-500">
            <tr>
              <th className="pr-2 font-normal">{t("live.iperf.direction")}</th>
              <th className="pr-2 font-normal">{t("live.iperf.port")}</th>
              <th className="pr-2 text-right font-normal">{t("live.iperf.mbps")}</th>
              <th className="pr-2 text-right font-normal">{t("live.iperf.retransmits")}</th>
              <th className="text-right font-normal">{t("live.iperf.bytes")}</th>
            </tr>
          </thead>
          <tbody>
            {(task.results ?? []).map((r) => (
              <tr key={r.direction} className="border-t border-bg-3" data-testid={`iperf-result-${r.direction}`}>
                <td className="pr-2">{t(`live.iperf.dir.${r.direction}` as "live.iperf.dir.upload")}</td>
                <td className="pr-2">{r.port}</td>
                <td className="pr-2 text-right font-semibold text-slate-100">{r.mbps.toFixed(2)}</td>
                <td className="pr-2 text-right">{r.retransmits}</td>
                <td className="text-right">{fmtBytes(r.bytes)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : null}
    </div>
  );
}

export function IPerfPanel({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const can = useCanRun(ws);
  const q = useIPerf(can ? ws : undefined);
  const act = useIPerfActions(ws);
  const st = q.data;
  const [server, setServer] = useState("");
  const [custom, setCustom] = useState("");
  const [ports, setPorts] = useState("");
  const [duration, setDuration] = useState(10);
  const [parallel, setParallel] = useState(10);
  const [direction, setDirection] = useState<"both" | "upload" | "download">("both");
  const sel = "h-7 rounded border border-bg-3 bg-bg-1 px-1 text-xs text-slate-200";
  const current = st?.current ?? null;
  const running = iperfActive(current);
  const offered = [...(st?.servers ?? []), ...(st?.public ?? []).flatMap((r) => r.servers)];
  const target = server === "__custom" ? custom.trim() : server || offered[0]?.server || "";
  const lim = st?.limits ?? {};

  let body: React.ReactNode;
  if (!can) body = <p className="text-xs text-slate-400" data-testid="iperf-denied">{t("live.iperf.operatorOnly")}</p>;
  else if (q.error) body = q.error instanceof ApiError && q.error.status === 503 ? <p className="text-xs text-slate-400" data-testid="iperf-unavailable">{t("live.iperf.unavailable")}</p> : <ErrorText error={q.error} />;
  else if (!st) body = <p className="text-xs text-slate-400">{t("live.status.loading")}</p>;
  else
    body = (
      <div className="space-y-2 text-xs">
        <div className="flex flex-wrap items-end gap-2">
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.server")}
            <select className={sel} value={server || offered[0]?.server || ""} onChange={(e) => (setServer(e.target.value), setPorts(""))} data-testid="iperf-server" disabled={running}>
              {[{ name: "own", servers: st.servers }, ...st.public].map((r) =>
                r.servers.length ? (
                  <optgroup key={r.name} label={t(`live.iperf.region.${r.name}` as "live.iperf.region.own")}>
                    {r.servers.map((s) => (
                      <option key={s.server} value={s.server}>
                        {s.label || s.server}
                      </option>
                    ))}
                  </optgroup>
                ) : null,
              )}
              {st.allow_custom ? <option value="__custom">{t("live.iperf.custom")}</option> : null}
            </select>
          </label>
          {server === "__custom" ? (
            <label className="flex flex-col gap-0.5 text-slate-400">
              {t("live.iperf.host")}
              <input className={cn(sel, "w-44")} value={custom} onChange={(e) => setCustom(e.target.value)} data-testid="iperf-host" disabled={running} />
            </label>
          ) : null}
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.ports")}
            <input className={cn(sel, "w-24")} placeholder={offered.find((s) => s.server === target)?.ports ?? "5201-5210"} value={ports} onChange={(e) => setPorts(e.target.value)} data-testid="iperf-ports" disabled={running} />
          </label>
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.duration", { min: lim.min_duration ?? 3, max: lim.max_duration ?? 30 })}
            <NumberBox className={cn(sel, "w-16")} range={[lim.min_duration ?? 3, lim.max_duration ?? 30]} value={duration ? String(duration) : ""} onChange={(v) => setDuration(Number(v))} data-testid="iperf-duration" disabled={running} />
          </label>
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.parallel", { min: lim.min_parallel ?? 1, max: lim.max_parallel ?? 20 })}
            <NumberBox className={cn(sel, "w-16")} range={[lim.min_parallel ?? 1, lim.max_parallel ?? 20]} value={parallel ? String(parallel) : ""} onChange={(v) => setParallel(Number(v))} data-testid="iperf-parallel" disabled={running} />
          </label>
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.direction")}
            <select className={sel} value={direction} onChange={(e) => setDirection(e.target.value as "both")} data-testid="iperf-direction" disabled={running}>
              {(["both", "upload", "download"] as const).map((d) => (
                <option key={d} value={d}>
                  {t(`live.iperf.dir.${d}`)}
                </option>
              ))}
            </select>
          </label>
          {running && current ? (
            <button type="button" className={btn} onClick={() => act.stop.mutate(current.task_id)} disabled={act.stop.isPending} data-testid="iperf-stop">
              <Square className="h-3.5 w-3.5" aria-hidden />
              {t("live.iperf.stop")}
            </button>
          ) : (
            <button
              type="button"
              className={btn}
              disabled={!target || st.busy || act.start.isPending}
              onClick={() => act.start.mutate({ server: target, ports: ports || undefined, duration, parallel, direction })}
              data-testid="iperf-start"
            >
              <Play className="h-3.5 w-3.5" aria-hidden />
              {t("live.iperf.start")}
            </button>
          )}
        </div>
        <p className="text-xs text-slate-500">{t("live.iperf.note", { max: lim.max_seconds ?? 90 })}</p>
        {st.busy_elsewhere ? <p className="text-state-degraded" data-testid="iperf-busy-elsewhere">{t("live.iperf.busyElsewhere")}</p> : null}
        {act.start.error || act.stop.error ? <ErrorText error={act.start.error ?? act.stop.error} /> : null}
        {current ? <TaskView task={current} /> : null}
        {(st.history ?? []).filter((h) => h.task_id !== current?.task_id).length ? (
          <details>
            <summary className="cursor-pointer text-slate-400">{t("live.iperf.history")}</summary>
            <div className="mt-1 space-y-2">
              {(st.history ?? [])
                .filter((h) => h.task_id !== current?.task_id)
                .map((h) => (
                  <TaskView key={h.task_id} task={h} />
                ))}
            </div>
          </details>
        ) : null}
      </div>
    );
  return (
    <Panel testId="diag-iperf" title={t("proto.diag.iperf")} state={running ? "normal" : undefined}>
      {body}
    </Panel>
  );
}
