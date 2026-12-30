import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "@/lib/api";
import { roleFor, useSession } from "@/lib/session";
import { ask } from "@/components/Ask";
import { ErrorText } from "@/components/ErrorText";
import { Button } from "@/components/ui/button";
import type { State } from "@/live/state";
import { fmtStampDateTime } from "../format";
import { Panel, StatePill } from "../ui";

// Which program reads the switches and firewalls: the SNMP Exporter, with
// Somnus itself for all but the ports, or somnus-snmp for everything. The one not in use is asked beside the other and
// compared; when they agree a click changes over, and another one back.

const PATH = "/api/v2/system/snmp-reader";
type Reader = "exporter" | "somnus";
type DeviceState = "waiting" | "same" | "differs" | "unread" | "alone" | "silent";

interface Difference {
  metric: string;
  port?: string;
  stored: (number | string | boolean)[];
  read: number | string | boolean | null;
}
interface Device {
  name: string;
  address: string;
  state: DeviceState;
  values: number;
  once: number;
  missed: number;
  why?: string;
  differences?: Difference[];
}
interface Report {
  running: boolean;
  from: string;
  to?: string;
  verdict: "waiting" | "same" | "differs" | "none";
  progress: number;
  values: number;
  once: number;
  missed: number;
  devices: Device[];
}
export interface ReaderStatus {
  reader: Reader;
  /** somnus-snmp reads the ports only: it was changed over before 2.3.2. */
  partly?: boolean;
  since?: string;
  programs: Record<string, boolean>;
  agreed: boolean;
  stale?: { reason: "changed" | "old" | "unknown" | "more"; devices?: { name: string; address: string }[] };
  reading: { known: boolean; total: number; ok: number; failing: { name: string; address: string }[] };
  comparison?: Report;
  compared?: Reader;
  last?: { reader: Reader; from: string; to: string; verdict: Report["verdict"]; devices: number; values: number; once: number; missed: number };
}

const NAME: Record<Reader, string> = { exporter: "SNMP Exporter", somnus: "somnus-snmp" };
const other = (r: Reader): Reader => (r === "somnus" ? "exporter" : "somnus");
const STATE: Record<DeviceState, State> = { waiting: "unknown", same: "normal", differs: "critical", unread: "critical", alone: "degraded", silent: "unconfigured" };
const VERDICT: Record<Report["verdict"], State> = { waiting: "unknown", same: "normal", differs: "critical", none: "unconfigured" };

export function SnmpReader() {
  const { t, i18n } = useTranslation();
  const session = useSession();
  const admin = roleFor(session.data, undefined) === "admin";
  const qc = useQueryClient();
  const [all, setAll] = useState(false);
  const q = useQuery({
    queryKey: ["snmp-reader"],
    enabled: admin,
    retry: false,
    queryFn: ({ signal }) => api<ReaderStatus>("GET", PATH, undefined, signal),
    refetchInterval: (x) => (x.state.data?.comparison?.running ? 5000 : 15000),
  });
  const took = { onSuccess: (s: ReaderStatus) => qc.setQueryData(["snmp-reader"], s), onError: () => void qc.invalidateQueries({ queryKey: ["snmp-reader"] }) };
  const compare = useMutation({ mutationFn: (running: boolean) => api<ReaderStatus>("POST", `${PATH}/comparison`, { running }), ...took });
  const use = useMutation({ mutationFn: (b: { reader: Reader; force: boolean }) => api<ReaderStatus>("PUT", PATH, b), ...took });
  // An installation beside V1 reads nothing itself: there is no choice.
  if (!admin || (q.error instanceof ApiError && q.error.status === 404)) return null;
  const s = q.data;
  if (!s) return q.error ? <Panel title={t("proto.reader.title")}><ErrorText error={q.error} /></Panel> : null;

  const lang = i18n.language;
  const time = (x: string) => fmtStampDateTime(x, lang);
  const n = (x: number) => x.toLocaleString(lang);
  const next = s.partly ? "somnus" : other(s.reader);
  const busy = compare.isPending || use.isPending;
  const c = s.comparison;
  const change = async (to: Reader) => {
    const force = to === "somnus" && !s.agreed;
    const text = to === "exporter" ? t("proto.reader.askBack") : s.stale ? t("proto.reader.askStale") : force ? t("proto.reader.askForce") : t("proto.reader.askUse");
    if (await ask({ text, yes: t("proto.reader.use", { name: NAME[to] }) })) use.mutate({ reader: to, force });
  };
  // How many devices are in the way, and why.
  const bad = (["differs", "unread"] as const)
    .map((k) => ({ k, n: c?.devices.filter((d) => d.state === k).length ?? 0 }))
    .filter((x) => x.n > 0)
    .map((x) => t(`proto.reader.verdict.${x.k}`, { n: x.n }))
    .join(t("proto.reader.comma"));
  // It agreed, and has to be made again before it lets the other one take over.
  const names = s.stale?.devices ?? [];
  const stale = s.stale && !c?.running ? t(`proto.reader.stale.${s.stale.reason}`, { n: names.length, names: names.slice(0, 5).map((d) => d.name).join(t("proto.reader.comma")) + (names.length > 5 ? "…" : "") }) : "";
  const verdict = !c ? "" : c.verdict === "differs" ? bad : c.verdict === "waiting" ? t(c.running ? "proto.reader.verdict.waiting" : "proto.reader.verdict.unfinished", { pct: c.progress }) : c.verdict === "same" ? stale || t(s.agreed && next === "somnus" ? "proto.reader.verdict.ready" : "proto.reader.verdict.same") : t("proto.reader.verdict.none");
  const rows = c ? (all ? c.devices : c.devices.filter((d) => d.state !== "same" && d.state !== "waiting").slice(0, 20)) : [];
  const word = (k: string, or: string) => (i18n.exists(k) ? t(k as "proto.reader.metric.sysName") : or);
  // What Somnus itself reads has the part of the device before a dot.
  const what = (x: Difference) => {
    const [part = "", column] = x.metric.split(".");
    if (column) return [word(`proto.reader.part.${part}`, part), part === "sections" ? word(`proto.reader.part.${x.port}`, x.port ?? "") : x.port, part === "sections" ? "" : word(`proto.reader.column.${column}`, column)].filter(Boolean).join(" ");
    const name = word(`proto.reader.metric.${x.metric}`, x.metric);
    return x.port ? t("proto.reader.ofPort", { port: x.port, metric: name }) : name;
  };
  const program = (r: Reader, x: Difference) => (r === "exporter" && x.metric.includes(".") ? "Somnus" : NAME[r]);
  const told = (v: number | string | boolean) => (v === "" ? t("proto.reader.empty") : String(v));

  return (
    <Panel
      title={t("proto.reader.title")}
      testId="snmp-reader"
      extra={
        <>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => compare.mutate(!c?.running)} data-testid="reader-compare">
            {c?.running ? t("proto.reader.stop") : t("proto.reader.start")}
          </Button>
          <Button size="sm" variant={s.agreed && next === "somnus" ? "default" : "outline"} disabled={busy} onClick={() => void change(next)} data-testid="reader-use">
            {t("proto.reader.use", { name: NAME[next] })}
          </Button>
          {s.partly ? (
            <Button size="sm" variant="outline" disabled={busy} onClick={() => void change("exporter")} data-testid="reader-back">
              {t("proto.reader.use", { name: NAME.exporter })}
            </Button>
          ) : null}
        </>
      }
    >
      <div className="grid gap-2 text-xs" data-testid="reader-body" data-reader={s.reader} data-verdict={c?.verdict}>
        <div className="flex flex-wrap items-center gap-x-6 gap-y-1">
          <span className="text-slate-400">
            {t("proto.reader.now")} <strong className="font-semibold text-slate-100" data-testid="reader-now">{NAME[s.reader]}</strong>
            {s.reader === "exporter" || s.partly ? <span className="ml-1.5" data-testid="reader-rest">{t("proto.reader.rest")}</span> : null}
            {s.since ? <span className="ml-1.5">{t("proto.reader.since", { time: time(s.since) })}</span> : null}
          </span>
          {s.reading.known ? (
            <span className="tabular-nums text-slate-400" data-testid="reader-reading">
              {t("proto.reader.answering", { ok: s.reading.ok, n: s.reading.total })}
              {s.reading.failing.length ? <span className="ml-1.5 text-slate-300">{t("proto.reader.failing", { names: s.reading.failing.slice(0, 5).map((d) => d.name).join(t("proto.reader.comma")), n: s.reading.failing.length })}</span> : null}
            </span>
          ) : null}
          {(["exporter", "somnus"] as Reader[]).map((r) =>
            s.programs[r] === false ? (
              <StatePill key={r} state={r === s.reader ? "critical" : "degraded"} text={t("proto.reader.down", { name: NAME[r] })} testId={`reader-down-${r}`} />
            ) : null,
          )}
        </div>
        <ErrorText error={compare.error ?? use.error} />
        {c ? (
          <>
            <div className="flex flex-wrap items-center gap-x-6 gap-y-1 border-t border-bg-3 pt-2 tabular-nums">
              <span className="[&_span]:text-sm" data-testid="reader-verdict">
                <StatePill state={c.verdict === "same" && stale ? "degraded" : VERDICT[c.verdict]} text={verdict} />
              </span>
              <span className="text-slate-400" data-testid="reader-figures">{t("proto.reader.figures", { values: n(c.values), once: n(c.once), missed: n(c.missed) })}</span>
              <span className="text-slate-400">{c.to ? t("proto.reader.span", { from: time(c.from), to: time(c.to) }) : t("proto.reader.from", { from: time(c.from) })}</span>
              <button type="button" className="text-sky-300 hover:underline" onClick={() => setAll(!all)} data-testid="reader-all">
                {all ? t("proto.reader.fewer") : t("proto.reader.all", { n: c.devices.length })}
              </button>
            </div>
            {rows.length ? (
              <div className="max-h-96 overflow-auto">
                <table className="w-full tabular-nums" data-testid="reader-devices">
                  <thead className="text-slate-400">
                    <tr>
                      <th className="py-0.5 text-left font-normal">{t("proto.reader.device")}</th>
                      <th className="text-left font-normal">{t("proto.reader.result")}</th>
                      <th className="px-3 text-right font-normal">{t("proto.reader.values")}</th>
                      <th className="px-3 text-right font-normal">{t("proto.reader.once")}</th>
                      <th className="text-left font-normal">{t("proto.reader.detail")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((d) => (
                      <tr key={d.address} className="border-t border-bg-3 align-top text-slate-200" data-testid={`reader-device-${d.address}`} data-state={d.state}>
                        <td className="py-1 pr-3">
                          {d.name} {d.name !== d.address ? <span className="text-slate-500">{d.address}</span> : null}
                        </td>
                        <td className="whitespace-nowrap py-1 pr-3">
                          <StatePill state={STATE[d.state]} text={t(`proto.reader.state.${d.state}`)} />
                        </td>
                        <td className="px-3 py-1 text-right">{n(d.values)}</td>
                        <td className="px-3 py-1 text-right">{n(d.once)}</td>
                        <td className="py-1 text-slate-400">
                          {d.why ? t(`proto.reader.why.${d.why}` as "proto.reader.why.timeout") : null}
                          {d.differences?.map((x) => (
                            <div key={`${x.metric} ${x.port ?? ""}`}>
                              {t("proto.reader.difference", {
                                what: what(x),
                                a: program(s.partly ? "exporter" : s.reader, x),
                                stored: x.stored.length ? [...new Set(x.stored)].map(told).join(" → ") : t("proto.reader.nothing"),
                                b: program(s.compared ?? next, x),
                                read: x.read == null ? t("proto.reader.nothing") : told(x.read),
                              })}
                            </div>
                          ))}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : null}
          </>
        ) : s.last ? (
          <p className="border-t border-bg-3 pt-2 tabular-nums text-slate-400" data-testid="reader-last">
            {t("proto.reader.last", { from: time(s.last.from), to: time(s.last.to), n: s.last.devices, values: n(s.last.values), result: t(`proto.reader.lastResult.${s.last.verdict}`) })}
            {stale ? <span className="ml-3"><StatePill state="degraded" text={stale} testId="reader-stale" /></span> : null}
          </p>
        ) : null}
        {c?.running || !c ? <p className="text-slate-500">{t("proto.reader.hint")}</p> : null}
      </div>
    </Panel>
  );
}
