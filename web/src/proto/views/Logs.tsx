import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ErrorText } from "@/components/ErrorText";
import { ApiError } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { roleFor, useSession } from "@/lib/session";
import { cn } from "@/lib/utils";
import type { PingView } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { LOG_AROUND, logTone, SEVERITIES, severityKey, useSyslog, type SyslogFilter, type SyslogStatus } from "@/live/syslog";
import { fmtStampDateTime, localInput } from "../format";
import { setParam, useHashRoute } from "../time";
import { Panel } from "../ui";

// V2.1 device logs (Refs #231): the switch logs V2 received itself, newest
// first, replacing V1's Grafana/Loki log page. Searching the text and
// filtering by device need identity-value rights (Admin / Operator); a
// Viewer sees the logs with addresses tokenised and no such filters.

const sel = "h-7 rounded border border-bg-3 bg-bg-2 px-1.5 text-xs text-slate-200";
const btn = "shrink-0 whitespace-nowrap inline-flex h-7 items-center gap-1 rounded border border-bg-3 bg-bg-2 px-2 text-xs text-slate-200 hover:bg-bg-3 disabled:opacity-50";

function useIdentityRights(ws: string | undefined): boolean {
  const s = useSession();
  const r = roleFor(s.data, ws);
  return r === "admin" || r === "operator";
}

export function LogsPanel({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const identity = useIdentityRights(ws);
  const now = useNow();
  const ping = domainView<PingView>(useLive(ws), "ping", now);
  const names = useMemo(() => {
    const m = new Map<string, string>();
    for (const r of ping.body?.targets ?? []) if (r.address && r.name) m.set(r.address, r.name);
    return m;
  }, [ping.body]);
  // The text box is applied on Enter or Search so each keystroke is not a
  // query; severity and device apply at once.
  const [draft, setDraft] = useState("");
  const [f, setF] = useState<Omit<SyslogFilter, "at">>({ q: "", severity: null, source: "" });
  const at = Number(useHashRoute().params.get("at") ?? 0) || 0;
  const filter = { ...(identity ? f : { ...f, q: "", source: "" }), at };
  const q = useSyslog(ws, filter);
  const pages = q.data?.pages ?? [];
  const rows = pages.flatMap((p) => p.messages ?? []);
  const status = pages[0]?.status;
  const sources = useMemo(() => [...new Set(rows.map((r) => r.source))].sort(), [rows]);
  const label = (src: string) => (names.get(src) ? `${names.get(src)} (${src})` : src);
  const unavailable = q.error instanceof ApiError && q.error.status === 503;

  return (
    <Panel
      testId="diag-logs"
      title={t("proto.diag.logs.title")}
      extra={
        <>
          <form
            key={at}
            className="flex items-center gap-1"
            onSubmit={(e) => {
              e.preventDefault();
              const s = Math.floor(new Date(String(new FormData(e.currentTarget).get("at"))).getTime() / 1000);
              if (s > 0) setParam("at", String(s));
            }}
          >
            <label className="flex items-center gap-1">
              {t("proto.diag.logs.around", { n: LOG_AROUND / 60 })}
              <input type="datetime-local" name="at" step={1} required className={sel} defaultValue={at ? localInput(at) : ""} max={localInput(serverNow() / 1000)} data-testid="logs-at" />
            </label>
            <button type="submit" className={btn} data-testid="logs-at-go">
              {t("incidents.open")}
            </button>
          </form>
          {at ? (
            <button type="button" className={btn} onClick={() => setParam("at", undefined)} data-testid="logs-newest">
              {t("proto.diag.logs.newest")}
            </button>
          ) : null}
          {identity ? (
            <form
              className="flex items-center gap-1"
              onSubmit={(e) => {
                e.preventDefault();
                setF({ ...f, q: draft });
              }}
            >
              <input
                className={cn(sel, "w-44")}
                value={draft}
                maxLength={128}
                placeholder={t("proto.diag.logs.search")}
                aria-label={t("proto.diag.logs.search")}
                onChange={(e) => setDraft(e.target.value)}
                data-testid="logs-search"
              />
              <button type="submit" className={btn} data-testid="logs-search-go">
                {t("proto.diag.logs.go")}
              </button>
            </form>
          ) : null}
          {identity ? (
            <label className="flex items-center gap-1">
              {t("proto.diag.logs.device")}
              <select className={sel} value={f.source} onChange={(e) => setF({ ...f, source: e.target.value })} data-testid="logs-device">
                <option value="">{t("proto.diag.logs.allDevices")}</option>
                {[...new Set([...sources, ...(f.source ? [f.source] : [])])].map((s) => (
                  <option key={s} value={s}>
                    {label(s)}
                  </option>
                ))}
              </select>
            </label>
          ) : null}
          <label className="flex items-center gap-1">
            {t("proto.diag.logs.severity")}
            <select
              className={sel}
              value={f.severity ?? ""}
              onChange={(e) => setF({ ...f, severity: e.target.value === "" ? null : Number(e.target.value) })}
              data-testid="logs-severity"
            >
              <option value="">{t("proto.diag.logs.allSeverities")}</option>
              {SEVERITIES.map((s) => (
                <option key={s} value={s}>
                  {t(severityKey(s))}
                </option>
              ))}
            </select>
          </label>
        </>
      }
    >
      {status ? <IntakeLine status={status} /> : null}
      {!identity ? <p className="mb-2 text-xs text-slate-400">{t("proto.diag.logs.redacted")}</p> : null}
      {unavailable ? (
        <p className="text-xs text-slate-400" data-testid="logs-off">
          {t("proto.diag.logs.off")}
        </p>
      ) : q.error ? (
        <ErrorText error={q.error} />
      ) : q.isPending ? (
        <p className="text-xs text-slate-400">{t("proto.diag.logs.loading")}</p>
      ) : rows.length === 0 ? (
        <p className="text-xs text-slate-400" data-testid="logs-empty">
          {t("proto.diag.logs.empty")}
        </p>
      ) : (
        <>
          <div className="max-h-[70vh] overflow-auto">
            {/* A phone has no room for four columns: the message takes its own line. */}
            <table className="w-full text-left text-xs tabular-nums max-md:block" data-testid="logs-table">
              <thead className="sticky top-0 bg-bg-1 text-slate-400 max-md:hidden">
                <tr>
                  <th className="px-1.5 py-1 font-normal">{t("proto.diag.logs.time")}</th>
                  <th className="px-1.5 py-1 font-normal">{t("proto.diag.logs.device")}</th>
                  <th className="px-1.5 py-1 font-normal">{t("proto.diag.logs.severity")}</th>
                  <th className="px-1.5 py-1 font-normal">{t("proto.diag.logs.message")}</th>
                </tr>
              </thead>
              <tbody className="max-md:block">
                {rows.map((r) => (
                  <tr key={r.id} className="border-t border-bg-3 align-top max-md:flex max-md:flex-wrap" data-testid="logs-row">
                    <td className="whitespace-nowrap px-1.5 py-1 text-slate-400">{fmtStampDateTime(r.received_at, i18n.language)}</td>
                    <td className="whitespace-nowrap px-1.5 py-1 text-slate-300">{label(r.source)}</td>
                    <td className={cn("whitespace-nowrap px-1.5 py-1", logTone(r))}>{t(severityKey(r.severity))}</td>
                    <td className="break-all px-1.5 py-1 font-mono text-slate-200 max-md:w-full max-md:pt-0">{r.text}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {q.hasNextPage ? (
            <button type="button" className={cn(btn, "mt-2")} disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()} data-testid="logs-more">
              {t("proto.diag.logs.more")}
            </button>
          ) : null}
        </>
      )}
    </Panel>
  );
}

// Intake health: where V2 listens and what it could not take in.
function IntakeLine({ status }: { status: SyslogStatus }) {
  const { t } = useTranslation();
  const r = status.receiver;
  const lost = status.store.dropped + status.tracker_dropped;
  return (
    <div className="mb-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-slate-400" data-testid="logs-intake">
      <span>{r.listening ? t("proto.diag.logs.listening", { addr: r.listening }) : t("proto.diag.logs.notListening")}</span>
      <span>{t("proto.diag.logs.accepted", { n: r.accepted })}</span>
      {r.unknown_source > 0 ? (
        <span className="text-state-degraded" title={(r.unknown_sources ?? []).join(", ")}>
          {t("proto.diag.logs.unknown", { n: r.unknown_source })}
        </span>
      ) : null}
      {lost > 0 ? <span className="text-state-degraded">{t("proto.diag.logs.dropped", { n: lost })}</span> : null}
      {r.error ? <span className="text-state-critical">{r.error}</span> : null}
    </div>
  );
}
