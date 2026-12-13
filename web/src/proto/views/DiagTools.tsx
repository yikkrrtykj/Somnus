import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Play, RefreshCw, Square } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { ApiError } from "@/lib/api";
import { roleFor, useSession } from "@/lib/session";
import { dhcpCooldownUntil, secondsLeft } from "@/lib/cooldown";
import { cn } from "@/lib/utils";
import { iperfActive, useDHCP, useDHCPActions, useIPerf, useIPerfActions, type DHCPBinding, type DHCPLeases, type DHCPPool, type IPerfTask } from "@/live/diagnostics";
import { fmtBytes, fmtDateTime, fmtPct } from "../format";
import { Panel } from "../ui";

// V2.0-D F01: the V1 /dhcp pool view and iPerf3, on the Go runtimes (never
// simulated data). Pools are a metrics read; leases (addresses and MAC),
// the login test, a forced refresh and iPerf need Admin / Operator.

const btn = "inline-flex h-7 items-center gap-1 rounded border border-bg-3 bg-bg-2 px-2 text-xs text-slate-200 hover:bg-bg-3 disabled:opacity-50";
const levelText: Record<string, string> = { good: "text-state-normal", warn: "text-state-degraded", bad: "text-state-critical" };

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

function PoolRow({ p }: { p: DHCPPool }) {
  const { t } = useTranslation();
  const conflicts = p.conflicts ?? [];
  return (
    <tr className="border-t border-bg-3" data-testid={`dhcp-pool-${p.name}`} data-level={p.level}>
      <td className="py-0.5 pr-2 font-medium text-slate-200">{p.name}</td>
      <td className="pr-2 font-mono text-[11px] text-slate-400">{p.subnet ?? "—"}</td>
      <td className="pr-2 font-mono text-[11px] text-slate-400">{p.range}</td>
      <td className="pr-2 text-right tabular-nums">{p.total}</td>
      <td className="pr-2 text-right tabular-nums">{p.leased}</td>
      <td className="pr-2 text-right tabular-nums">{p.excluded}</td>
      <td className="pr-2 text-right tabular-nums">{p.available}</td>
      <td className={cn("pr-2 text-right font-semibold tabular-nums", levelText[p.level])}>
        <span className="inline-flex items-center gap-1.5">
          <span className="relative h-1.5 w-16 overflow-hidden rounded bg-bg-3" aria-hidden>
            <span className={cn("absolute inset-y-0 left-0", p.level === "bad" ? "bg-state-critical" : p.level === "warn" ? "bg-state-degraded" : "bg-slate-400")} style={{ width: `${Math.min(100, Math.max(0, p.utilization))}%` }} />
          </span>
          {fmtPct(p.utilization, 1)}
        </span>
        <span className="sr-only">{t(`live.dhcp.level.${p.level}`)}</span>
      </td>
      <td className="text-[11px] text-state-degraded">{conflicts.length ? t("live.dhcp.conflictsN", { n: conflicts.length }) : ""}</td>
    </tr>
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
          <thead className="sticky top-0 bg-bg-2 text-[11px] text-slate-400">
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
                  <td className="max-w-[14rem] truncate px-1.5 font-mono text-[11px] text-slate-400" title={b.client_id}>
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
      <details className="text-[11px] text-slate-500" data-testid="dhcp-raw">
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
  const state = rateLimited ? (v ? (v.state ?? "unknown") : "cooldown") : q.error ? "error" : (v?.state ?? "unknown");
  const busy = act.refresh.isPending || act.leases.isPending || act.test.isPending || act.probeHostKey.isPending;
  const blocked = busy || cooling;
  const wait = cooling ? ` (${t("live.dhcp.waitS", { s: left })})` : "";
  const configured = !!v?.configured || rateLimited;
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
            <span>{t("live.dhcp.every", { s: v.refresh_seconds })}</span>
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
              <p className="tabular-nums text-slate-300" data-testid="dhcp-summary">
                {t("live.dhcp.summary", {
                  pools: d.summary.pool_count,
                  leased: d.summary.leased,
                  total: d.summary.total,
                  available: d.summary.available,
                  util: fmtPct(d.summary.utilization, 1),
                  conflicts: d.summary.conflict_count,
                  attention: d.summary.attention,
                })}
              </p>
              {(d.pools ?? []).length ? (
                <div className="relative overflow-x-auto">
                  <table className="w-full min-w-[34rem] text-left" data-testid="dhcp-pools">
                    <thead className="text-[11px] text-slate-500">
                      <tr>
                        <th className="pr-2 font-normal">{t("live.dhcp.pool")}</th>
                        <th className="pr-2 font-normal">{t("live.dhcp.subnet")}</th>
                        <th className="pr-2 font-normal">{t("live.dhcp.range")}</th>
                        <th className="pr-2 text-right font-normal">{t("live.dhcp.total")}</th>
                        <th className="pr-2 text-right font-normal">{t("live.dhcp.leased")}</th>
                        <th className="pr-2 text-right font-normal">{t("live.dhcp.excluded")}</th>
                        <th className="pr-2 text-right font-normal">{t("live.dhcp.available")}</th>
                        <th className="pr-2 text-right font-normal">{t("live.dhcp.utilization")}</th>
                        <th className="font-normal">{t("live.dhcp.conflicts")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(d.pools ?? []).map((p) => (
                        <PoolRow key={p.name} p={p} />
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p className="text-slate-400">{t("live.dhcp.noPools")}</p>
              )}
              {(d.warnings ?? []).map((w) => (
                <p key={w} className="text-state-degraded">
                  {t("live.dhcp.warning", { what: w.replace(/^unsupported:/, "") })}
                </p>
              ))}
            </>
          ) : null}
          {actionError ? <ErrorText error={actionError} /> : null}
          {act.probeHostKey.data ? (
            <p className="font-mono text-[11px] text-sky-300" data-testid="dhcp-probe-result">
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
          {leases ? <LeaseTables l={leases} cooling={cooling} left={left} /> : null}
          {!can ? <p className="text-[11px] text-slate-500">{t("live.dhcp.operatorOnly")}</p> : null}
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
          <thead className="text-[11px] text-slate-500">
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
  const target = server === "__custom" ? custom.trim() : server || st?.servers[0]?.server || "";
  const lim = st?.limits ?? {};

  let body: React.ReactNode;
  if (!can) body = <p className="text-xs text-slate-400" data-testid="iperf-denied">{t("live.iperf.operatorOnly")}</p>;
  else if (q.error) body = q.error instanceof ApiError && q.error.status === 503 ? <p className="text-xs text-slate-400" data-testid="iperf-unavailable">{t("live.iperf.unavailable")}</p> : <ErrorText error={q.error} />;
  else if (!st) body = <p className="text-xs text-slate-400">{t("live.status.loading")}</p>;
  else if (!st.enabled) body = <p className="text-xs text-slate-400" data-testid="iperf-disabled">{t("live.iperf.disabled")}</p>;
  else
    body = (
      <div className="space-y-2 text-xs">
        <div className="flex flex-wrap items-end gap-2">
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.server")}
            <select className={sel} value={server || st.servers[0]?.server || ""} onChange={(e) => setServer(e.target.value)} data-testid="iperf-server" disabled={running}>
              {st.servers.map((s) => (
                <option key={s.server} value={s.server}>
                  {s.label || s.server}
                </option>
              ))}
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
            <input className={cn(sel, "w-24")} placeholder={st.servers.find((s) => s.server === target)?.ports ?? "5201-5210"} value={ports} onChange={(e) => setPorts(e.target.value)} data-testid="iperf-ports" disabled={running} />
          </label>
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.duration", { min: lim.min_duration ?? 3, max: lim.max_duration ?? 30 })}
            <input type="number" className={cn(sel, "w-16")} min={lim.min_duration ?? 3} max={lim.max_duration ?? 30} value={duration} onChange={(e) => setDuration(Number(e.target.value))} data-testid="iperf-duration" disabled={running} />
          </label>
          <label className="flex flex-col gap-0.5 text-slate-400">
            {t("live.iperf.parallel", { min: lim.min_parallel ?? 1, max: lim.max_parallel ?? 20 })}
            <input type="number" className={cn(sel, "w-16")} min={lim.min_parallel ?? 1} max={lim.max_parallel ?? 20} value={parallel} onChange={(e) => setParallel(Number(e.target.value))} data-testid="iperf-parallel" disabled={running} />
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
        <p className="text-[11px] text-slate-500">{t("live.iperf.note", { max: lim.max_seconds ?? 90 })}</p>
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
