import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, Download } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { Button } from "@/components/ui/button";
import { useSignedIn } from "@/lib/session";
import { isAddress } from "@/pages/devices";
import { SignIn } from "@/pages/Login";
import type { AlertCategory } from "@/live/alerts";
import { packageHref, plain, useReport, useReportActions, useReports, useTimeline, wordHref, type FaultGroup, type FaultNote, type RecordGap, type ReportRef, type ReportText, type ReportView, type SavedReport, type TimelineEntry } from "@/live/incidents";
import { dash } from "@/live/infra";
import { useNow } from "@/live/live";
import { deviceHref, portHref, shortNames, shortPort } from "@/live/ports";
import { serverNow } from "@/lib/clock";
import { cn, copyText } from "@/lib/utils";
import { fmtDuration, fmtStampDateTime } from "../format";
import { ReportDocument } from "../Document";
import { field, useCanWrite } from "../parts";
import { setParam, useHashRoute, useTime } from "../time";
import { Panel } from "../ui";
import { AlertsPanel } from "./Alerts";

// The alert tool: the alerts, the timeline of everything that was recorded,
// and the reports made of it.

const VIEWS = ["alerts", "timeline", "reports"] as const;
type View = (typeof VIEWS)[number];

export const reportHref = (ref: ReportRef) => `#/diag?tool=alerts&view=reports&${new URLSearchParams(ref as Record<string, string>).toString()}`;
// A saved report has a page of its own. The address names the event, so it
// opens for whoever it is passed on to.
export const savedHref = (ws: string | undefined, id: string) => `#/report?${new URLSearchParams({ ws: ws ?? "", id }).toString()}`;

export function AlertsTool({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const { params, go } = useHashRoute();
  const signedIn = useSignedIn();
  const asked = params.get("view") as View;
  const view = VIEWS.includes(asked) ? asked : "alerts";
  return (
    <div className="grid grid-cols-1 gap-3">
      <nav className="flex gap-1 px-1 text-xs" role="tablist" aria-label={t("incidents.views")}>
        {VIEWS.map((v) => (
          <button key={v} type="button" role="tab" aria-selected={v === view} className={seg(v === view)} onClick={() => go("/diag", { tool: "alerts", view: v === "alerts" ? undefined : v })} data-testid={`alerts-view-${v}`}>
            {t(`incidents.view.${v}`)}
          </button>
        ))}
      </nav>
      {view === "timeline" ? <TimelinePanel ws={ws} /> : view === "reports" ? signedIn ? <ReportsPanel ws={ws} /> : signedIn === false ? <SignIn /> : null : <AlertsPanel ws={ws} />}
    </div>
  );
}

const seg = (on: boolean) => cn("h-7 px-2 text-xs", on ? "bg-bg-3 text-slate-50" : "text-slate-400 hover:bg-bg-2 hover:text-slate-200");
const link = "text-sky-300 hover:underline";

// What the entries of a timeline say, on every page that lists some.
export function useWords() {
  const { t, i18n } = useTranslation();
  const at = (s?: string) => fmtStampDateTime(s, i18n.language);
  const lasted = (s: number) => (s < 60 ? t("ports.seconds", { n: Math.round(s) }) : fmtDuration(s, i18n.language));
  const category = (c?: AlertCategory, line = false) => (!c ? "" : line ? t("alerts.lineDown") : c === "player_ping" ? t("alerts.category.player_ping") : t(`config.category.${c}`));
  const known = (k: string) => i18n.exists(`incidents.kind.${k}`);
  const kind = (k: string) => (known(k) ? t(`incidents.kind.${k}` as "incidents.kind.port") : k);
  const gap = (g: Pick<RecordGap, "reason">) => t(`incidents.gap.${g.reason}`);
  const change = (e: TimelineEntry) => `${dash(e.from)} → ${dash(e.to)}`;
  // What an entry says besides its kind and name.
  const about = (e: TimelineEntry): string => {
    switch (e.kind) {
      case "alert":
        return category(e.category, e.line);
      case "alert_ended":
        return [category(e.category, e.line), e.text === "withdrawn" ? t("alerts.resolution.withdrawn") : ""].filter(Boolean).join(" · ");
      case "port":
        return [shortPort(e.port ?? ""), i18n.exists(`incidents.port.${e.to}`) ? t(`incidents.port.${e.to}` as "incidents.port.up") : (e.to ?? ""), e.text].filter(Boolean).join(" · ");
      case "link_added":
      case "link_removed":
      case "link_expired":
        return shortNames(`${dash(e.from)} ↔ ${dash(e.to)}`);
      case "ap_channel":
        return `${e.text ? `${e.text}G ` : ""}${change(e)}`;
      case "moved":
      case "ap_upgraded":
      case "ha_active":
        return shortNames(change(e));
      case "gap":
        return `${at(e.at)} → ${at(e.until)}`;
    }
    return e.text ?? "";
  };
  return { at, lasted, category, kind, gap, about };
}

const HOURS = [1, 6, 24, 48] as const;
const SHOWN = 200;

export const tone = (e: TimelineEntry) =>
  e.kind === "alert" || (e.kind === "port" && e.to !== "up") || e.kind === "link_removed" || e.kind === "link_expired"
    ? "text-state-critical"
    : e.kind === "gap" || e.kind === "ha_active"
      ? "text-state-degraded"
      : e.kind === "alert_ended" || e.kind === "port" || e.kind === "link_added"
        ? "text-state-normal"
        : "text-slate-300";

function TimelinePanel({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const words = useWords();
  const can = useCanWrite(ws);
  const now = useNow(15_000);
  const { params } = useHashRoute();
  const wanted = Number(params.get("hours"));
  const hours = (HOURS as readonly number[]).includes(wanted) ? wanted : 6;
  const to = Math.floor(now / 60_000) * 60;
  const window: [number, number] = [to - hours * 3600, to];
  const read = useTimeline(ws, window);
  const [kind, setKind] = useState("");
  const [text, setText] = useState("");
  const [all, setAll] = useState(false);
  // The players' ports, which phones leave after every round: folded away
  // until somebody asks or looks for one.
  const [seats, setSeats] = useState(false);
  const data = read.data;
  const found = useMemo(() => {
    const q = text.trim().toLowerCase();
    return (data?.entries ?? []).filter((e) => (!kind || e.kind === kind) && (!q || [e.subject, shortNames(e.subject), e.port, shortPort(e.port ?? ""), e.from, e.to].some((s) => s?.toLowerCase().includes(q))));
  }, [data, kind, text]);
  const kinds = [...new Set((data?.entries ?? []).map((e) => e.kind))].sort();
  const folded = seats || text.trim() ? 0 : found.filter((e) => e.seat).length;
  const rows = useMemo(() => (folded ? found.filter((e) => !e.seat) : found), [found, folded]);
  const shown = all ? rows : rows.slice(0, SHOWN);
  return (
    <div className="grid grid-cols-1 gap-3" data-testid="timeline-panel">
      <div className="flex flex-wrap items-center gap-2 px-1 text-xs">
        <select className={field} value={kind} onChange={(e) => setKind(e.target.value)} aria-label={t("alerts.col.category")} data-testid="timeline-kind">
          <option value="">{t("alerts.allKinds")}</option>
          {kinds.map((k) => (
            <option key={k} value={k}>
              {words.kind(k)}
            </option>
          ))}
        </select>
        <input className={cn(field, "w-40")} value={text} placeholder={t("incidents.filter")} aria-label={t("incidents.filter")} onChange={(e) => setText(e.target.value)} data-testid="timeline-filter" />
        {folded || seats ? (
          <button type="button" className={link} aria-expanded={seats} onClick={() => setSeats(!seats)} data-testid="timeline-seats">
            {seats ? t("incidents.seatsHide") : t("incidents.seatsShow", { n: folded })}
          </button>
        ) : null}
        <span className="ml-auto flex items-center gap-1">
          {HOURS.map((h) => (
            <button key={h} type="button" className={seg(h === hours)} aria-pressed={h === hours} onClick={() => setParam("hours", h === 6 ? undefined : String(h))} data-testid={`timeline-${h}h`}>
              {t("incidents.hours", { n: h })}
            </button>
          ))}
          {can ? (
            <a className="ml-2 inline-flex h-7 items-center gap-1 rounded border border-bg-3 px-2 font-medium text-slate-200 hover:bg-bg-2" href={packageHref(ws, window)} download title={t("incidents.packageHint")} data-testid="timeline-package">
              <Download className="h-3.5 w-3.5" aria-hidden />
              {t("incidents.package")}
            </a>
          ) : null}
        </span>
      </div>
      <ErrorText error={read.error} />
      {data && (data.missing.length || data.gaps.length || !data.gaps_known) ? (
        <ul className="space-y-0.5 px-1 text-xs text-state-degraded" data-testid="timeline-notes">
          {data.gaps.map((g) => (
            <li key={`${g.from}${g.reason}`} data-testid="timeline-gap" data-reason={g.reason}>
              {t("incidents.gapLine", { what: words.gap(g), from: words.at(g.from), to: words.at(g.to), n: g.precision_s })}
            </li>
          ))}
          {data.gaps_known ? null : <li data-testid="timeline-gaps-unknown">{t("incidents.gapsUnknown")}</li>}
          {data.missing.map((m) => (
            <li key={m}>{t(`incidents.missing.${m}` as "incidents.missing.probes")}</li>
          ))}
        </ul>
      ) : null}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-[minmax(0,1fr)_26rem]">
        <Panel title={t("incidents.view.timeline")} extra={data ? <span data-testid="timeline-total">{data.total > data.entries.length ? t("incidents.cut", { n: data.entries.length, total: data.total }) : t("alerts.total", { n: rows.length })}</span> : null}>
          {data && !rows.length ? <p className="text-sm text-slate-400" data-testid="timeline-empty">{t("alerts.none")}</p> : null}
          {rows.length ? (
            <div className="overflow-x-auto">
              <table className="w-full whitespace-nowrap text-left text-sm" data-testid="timeline-table">
                <thead className="text-xs text-slate-400">
                  <tr className="[&>th]:py-1 [&>th]:pr-4 [&>th]:font-normal">
                    <th>{t("incidents.col.time")}</th>
                    <th>{t("incidents.col.meaning")}</th>
                    <th>{t("incidents.col.event")}</th>
                    <th>{t("alerts.col.subject")}</th>
                    <th className="w-full">{t("alerts.col.about")}</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {shown.map((e, i) => (
                    <tr key={`${e.at}|${e.kind}|${e.subject}|${e.port ?? ""}|${i}`} className="border-t border-bg-3 [&>td]:py-1.5 [&>td]:pr-4" data-testid="timeline-row" data-kind={e.kind}>
                      <td className="tabular-nums text-slate-300">{words.at(e.at)}</td>
                      <td className="text-xs text-slate-400" title={t(`incidents.atHint.${e.at_kind}`)}>{t("incidents.precision", { what: t(`incidents.at.${e.at_kind}`), n: e.precision_s })}</td>
                      <td className={tone(e)}>{e.kind === "gap" ? words.gap({ reason: e.text as RecordGap["reason"] }) : words.kind(e.kind)}</td>
                      <td className="max-w-[16rem] truncate text-slate-100">
                        {e.port_id ? <a className="hover:underline" href={portHref(e.port_id)}>{shortNames(dash(e.subject))}</a> : e.device_id ? <a className="hover:underline" href={deviceHref(e.device_id)}>{shortNames(dash(e.subject))}</a> : e.subject ? shortNames(dash(e.subject)) : "—"}
                      </td>
                      <td className="max-w-0 truncate text-slate-400" title={words.about(e)}>{words.about(e)}</td>
                      <td className="text-xs">{e.fault ? <a className={link} href={reportHref({ fault: e.fault })}>{t("incidents.report")}</a> : null}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              {rows.length > shown.length ? (
                <button type="button" className={cn("mt-1 text-xs", link)} onClick={() => setAll(true)}>
                  {t("alerts.showAll", { n: rows.length })}
                </button>
              ) : null}
            </div>
          ) : null}
        </Panel>
        <Panel title={t("incidents.faults")} extra={<span title={t("incidents.togetherHint")}>{t("incidents.together")}</span>} testId="timeline-faults">
          <Faults list={(data?.faults ?? []).filter((f) => f.outage)} />
        </Panel>
      </div>
    </div>
  );
}

function Faults({ list }: { list: FaultGroup[] }) {
  const { t } = useTranslation();
  const words = useWords();
  if (!list.length) return <p className="text-xs text-slate-400">{t("alerts.none")}</p>;
  return (
    <ul className="max-h-[32rem] overflow-y-auto text-sm">
      {list.map((f) => (
        <li key={f.id} className="border-t border-bg-3 py-1.5" data-testid="fault" data-open={f.until ? "0" : "1"}>
          <div className="flex items-baseline gap-3">
            <span className={cn("min-w-0 flex-1 truncate font-semibold", f.until ? "text-slate-100" : "text-state-critical")}>{shortNames(dash(f.subject))}</span>
            <a className={cn("shrink-0 text-xs", link)} href={reportHref({ fault: f.id })} data-testid="fault-report">
              {t("incidents.report")}
            </a>
          </div>
          <p className="flex flex-wrap gap-x-3 text-xs tabular-nums text-slate-400">
            <span>{words.at(f.since)}</span>
            <span>{f.until ? words.lasted(f.seconds) : t("incidents.running", { time: words.lasted(f.seconds) })}</span>
            {f.alerts.length > 1 ? <span>{t("incidents.alerts", { n: f.alerts.length })}</span> : null}
          </p>
        </li>
      ))}
    </ul>
  );
}

const day = (back: number) => {
  const d = new Date(serverNow());
  d.setDate(d.getDate() - back);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};

function ReportsPanel({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const words = useWords();
  const { params, go } = useHashRoute();
  const list = useReports(ws);
  const [fault, dayOf, report] = [params.get("fault"), params.get("day"), params.get("report")];
  const open: ReportRef = fault ? { fault } : { day: dayOf ?? day(0) };
  const [date, setDate] = useState(dayOf ?? day(1));
  const show = (ref: ReportRef) => go("/diag", { tool: "alerts", view: "reports", ...ref });
  // The address 2.2.8 gave a saved report.
  useEffect(() => {
    if (report && ws) window.location.replace(savedHref(ws, report));
  }, [report, ws]);
  const name = (r: SavedReport) => (r.kind === "daily" ? t("incidents.dayOf", { day: r.ref }) : t("incidents.faultOf", { name: shortNames(dash(r.subject)), interpolation: { escapeValue: false } }));
  return (
    <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(0,1fr)_26rem]" data-testid="reports-panel">
      <Report key={JSON.stringify(open)} ws={ws} target={open} onSaved={(r) => go("/report", { ws, id: r.id })} />
      <div className="min-w-0 space-y-3">
        <Panel title={t("incidents.daily")}>
          <form
            className="flex flex-wrap items-center gap-2 text-xs"
            onSubmit={(e) => {
              e.preventDefault();
              if (date) show({ day: date });
            }}
          >
            <input type="date" className={field} value={date} min={day(30)} max={day(0)} onChange={(e) => setDate(e.target.value)} aria-label={t("incidents.day")} data-testid="report-day" />
            <Button size="sm" variant="outline" type="submit" data-testid="report-day-open">
              {t("incidents.open")}
            </Button>
          </form>
          <p className="mt-2 text-xs text-slate-400">{t("incidents.dailyHint")}</p>
        </Panel>
        <Panel title={t("incidents.saved")}>
          <ErrorText error={list.error} />
          {list.data?.length === 0 ? <p className="text-xs text-slate-400">{t("alerts.none")}</p> : null}
          <ul className="max-h-[32rem] overflow-y-auto text-sm">
            {(list.data ?? []).map((r) => (
              <li key={r.id} className="border-t border-bg-3 py-1.5" data-testid="saved-report" data-kind={r.kind}>
                <div className="flex items-baseline gap-3">
                  <a className="min-w-0 flex-1 truncate text-slate-100 hover:underline" href={savedHref(ws, r.id)}>
                    {name(r)}
                    {r.rev > 1 ? <span className="text-slate-400">{` · ${t("incidents.rev", { n: r.rev })}`}</span> : null}
                  </a>
                  <a className={cn("shrink-0 text-xs", link)} href={wordHref(ws, r.id, i18n.language)} download data-testid="saved-word">
                    {t("incidents.file")}
                  </a>
                </div>
                <span className="text-xs tabular-nums text-slate-400">{[words.at(r.created_at), r.created_by === "system" ? t("incidents.auto") : r.created_by].filter(Boolean).join(" · ")}</span>
              </li>
            ))}
          </ul>
        </Panel>
      </div>
    </div>
  );
}

function CopyButton({ text }: { text: ReportText }) {
  const { t } = useTranslation();
  const [done, setDone] = useState<"copy" | "copied" | "copyFailed">("copy");
  return (
    <Button size="sm" variant="outline" onClick={() => void copyText(plain(text)).then((ok) => setDone(ok ? "copied" : "copyFailed"))} data-testid="report-copy">
      {t(`incidents.${done}`)}
    </Button>
  );
}

const inWords = (r: ReportView, lang: string) => r.text[lang] ?? r.text["zh-CN"];

// A report as it would be now, to be saved.
function Report({ ws, target, onSaved }: { ws?: string; target: ReportRef; onSaved: (r: SavedReport) => void }) {
  const { t, i18n } = useTranslation();
  const can = useCanWrite(ws);
  const read = useReport(ws, target);
  const act = useReportActions(ws);
  const r = read.data;
  const text = r ? inWords(r, i18n.language) : undefined;
  const buttons: ReactNode = !r || !text ? null : (
    <>
      <LatencyLink r={r} />
      <CopyButton text={text} />
      {can ? (
        <Button size="sm" disabled={act.save.isPending} onClick={() => act.save.mutate({ kind: r.kind, ref: r.ref }, { onSuccess: onSaved })} data-testid="report-save">
          {t("incidents.save")}
        </Button>
      ) : null}
    </>
  );
  return (
    <div className="min-w-0 space-y-3">
      <Panel title={t("incidents.preview")} extra={buttons}>
        <ErrorText error={read.error ?? act.save.error} />
        {read.isLoading ? <p className="text-sm text-slate-400">{t("incidents.reading")}</p> : null}
        {can && r ? <p className="mb-2 text-xs text-slate-400">{t("incidents.saveHint")}</p> : null}
        {r && text ? <ReportDocument text={text} charts={r.charts} /> : null}
      </Panel>
      {r?.kind === "fault" ? <Notes key={r.notes?.[0]?.rev ?? 0} ws={ws} id={r.ref} notes={r.notes ?? []} can={can} /> : null}
    </div>
  );
}

// ReportPage is a saved report on a page of its own, like a document.
export function ReportPage({ ws, id }: { ws?: string; id: string }) {
  const { t, i18n } = useTranslation();
  const signedIn = useSignedIn();
  const read = useReport(ws, id && signedIn ? { report: id } : null);
  const r = read.data;
  const text = r ? inWords(r, i18n.language) : undefined;
  return (
    <div className="min-h-screen bg-bg-1 print:bg-white" data-testid="report-page">
      <header className="sticky top-0 z-10 flex flex-wrap items-center gap-3 border-b border-bg-3 bg-bg-1 px-3 py-1.5 text-sm print:hidden">
        <a className="inline-flex h-8 items-center gap-1.5 text-slate-300 hover:text-slate-50" href="#/diag?tool=alerts&view=reports" data-testid="report-back">
          <ArrowLeft className="h-4 w-4" aria-hidden />
          {t("incidents.back")}
        </a>
        <span className="ml-auto flex items-center gap-2">
          {text ? <CopyButton text={text} /> : null}
          {r ? (
            <Button size="sm" asChild>
              <a href={wordHref(ws, r.id, i18n.language)} download data-testid="report-word">
                <Download className="h-3.5 w-3.5" aria-hidden />
                {t("incidents.word")}
              </a>
            </Button>
          ) : null}
        </span>
      </header>
      <main className="px-3 py-6 max-md:px-0 max-md:py-0 print:p-0">
        {signedIn === false ? <SignIn /> : null}
        <ErrorText error={read.error} />
        {read.isLoading ? <p className="text-center text-sm text-slate-400">{t("common.loading")}</p> : null}
        {r && text ? <ReportDocument text={text} charts={r.charts} /> : null}
      </main>
    </div>
  );
}

// LatencyLink opens the ping history of the first device around the fault.
function LatencyLink({ r }: { r: ReportView }) {
  const { t } = useTranslation();
  const { go } = useHashRoute();
  const time = useTime();
  const ip = r.report.alerts?.map((a) => a.address ?? "").find(isAddress);
  const { start, end } = r.report;
  if (!ip || !start || !end) return null;
  return (
    <Button
      size="sm"
      variant="outline"
      onClick={() => {
        time.setRange({ mode: "history", from: Math.floor(Date.parse(start) / 1000), to: Math.ceil(Date.parse(end) / 1000) });
        go("/diag", { ip });
      }}
      data-testid="report-latency"
    >
      {t("incidents.latency")}
    </Button>
  );
}

const FIELDS = ["cause", "action", "remark"] as const;

// What only a person can say: the cause, and what was done.
function Notes({ ws, id, notes, can }: { ws?: string; id: string; notes: FaultNote[]; can: boolean }) {
  const { t } = useTranslation();
  const words = useWords();
  const act = useReportActions(ws);
  const now = notes[0];
  const [v, setV] = useState({ cause: now?.cause ?? "", action: now?.action ?? "", remark: now?.remark ?? "" });
  if (!can) return null;
  const same = FIELDS.every((f) => v[f].trim() === (now?.[f] ?? ""));
  return (
    <Panel title={t("incidents.note.title")} testId="report-note">
      <form
        className="grid grid-cols-1 gap-2 text-xs"
        onSubmit={(e) => {
          e.preventDefault();
          act.note.mutate({ id, ...v });
        }}
      >
        {FIELDS.map((f) => (
          <label key={f} className="grid grid-cols-[5rem_minmax(0,1fr)] items-start gap-2 text-slate-400">
            <span className="pt-1.5">{t(`incidents.note.${f}`)}</span>
            <textarea className="min-h-[2.25rem] rounded border border-bg-3 bg-bg-0 px-2 py-1 text-sm text-slate-100" rows={f === "remark" ? 1 : 2} maxLength={2000} value={v[f]} onChange={(e) => setV({ ...v, [f]: e.target.value })} data-testid={`note-${f}`} />
          </label>
        ))}
        <span className="flex items-center gap-3">
          <Button size="sm" type="submit" disabled={same || act.note.isPending} data-testid="note-save">
            {t("incidents.note.save")}
          </Button>
          <span className="text-slate-400">{t("incidents.note.hint")}</span>
        </span>
        <ErrorText error={act.note.error} />
      </form>
      {notes.length > 1 ? (
        <details className="mt-2 text-xs text-slate-400" data-testid="note-history">
          <summary className="cursor-pointer">{t("incidents.note.before", { n: notes.length - 1 })}</summary>
          <ul className="mt-1 space-y-1">
            {notes.slice(1).map((n) => (
              <li key={n.rev} className="border-t border-bg-3 pt-1">
                {[words.at(n.at), n.by, ...FIELDS.filter((f) => n[f]).map((f) => `${t(`incidents.note.${f}`)} ${n[f]}`)].filter(Boolean).join(" · ")}
              </li>
            ))}
          </ul>
        </details>
      ) : null}
    </Panel>
  );
}
