import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ask } from "@/components/Ask";
import { ErrorText } from "@/components/ErrorText";
import { deliveryTone, FeishuNotice, FeishuTest, useDeliveryError } from "@/components/FeishuSending";
import { Button } from "@/components/ui/button";
import { useSignedIn } from "@/lib/session";
import { cn } from "@/lib/utils";
import { INK, STATE } from "@/lib/palette";
import { isLine, lanes, useAlertActions, useAlertHistory, useAlerts, useDeliveries, useMutes, type AlertCategory, type AlertEvent, type Mute, type SiteRecord } from "@/live/alerts";
import { dash } from "@/live/infra";
import { useNow } from "@/live/live";
import { deviceHref, portHref, shortNames, shortPort, usePortLimits, useSetPortLimit } from "@/live/ports";
import { CATEGORIES } from "@/pages/feishu";
import { fmtBps, fmtDuration, fmtStampDateTime } from "../format";
import { field, Pairs, useCanWrite } from "../parts";
import { setParam, useHashRoute } from "../time";
import { Panel } from "../ui";
import { useLimitText } from "./PortHistory";

// Alerts and what else happened: which device was off when and for how
// long, every alert and record of the chosen time, mutes for the time a
// venue is being built, and the traffic limits set on ports. Looking needs
// no account; acknowledging, muting and removing a limit do.

const SPANS = [3600, 21600, 86400, 604800] as const;
const MUTES = [30, 60, 120, 240, 480, 1440] as const;

const eventTone = (e: AlertEvent) => (e.resolved_at ? (e.resolution === "withdrawn" ? "text-slate-400" : "text-state-normal") : e.phase === "recovering" || e.acked_at ? "text-state-degraded" : "text-state-critical");

// What the controller told of an AP: a record, and the reason of an outage.
const isAPRecord = (k: string): k is "ap_channel" | "ap_restarted" | "ap_upgraded" => ["ap_channel", "ap_restarted", "ap_upgraded"].includes(k);

type Item = { at: string; key: string; event?: AlertEvent; record?: SiteRecord };

// Categories that hold more than one kind of alert.
const CLASSES = ["isp_bandwidth", "isp_quality", "wan_data", "monitor_disk", "monitor_data", "monitor_clock"] as const;
const isNamedClass = (c: string): c is (typeof CLASSES)[number] => (CLASSES as readonly string[]).includes(c);
const STOPPED = ["prometheus", "probe", "monitor", "data"] as const;
const isStopped = (c: string): c is (typeof STOPPED)[number] => (STOPPED as readonly string[]).includes(c);

function useWords() {
  const { t, i18n } = useTranslation();
  const category = (c: AlertCategory, line = false, cls = "") => (line ? t("alerts.lineDown") : isNamedClass(cls) ? t(`alerts.class.${cls}`) : c === "player_ping" ? t("alerts.category.player_ping") : t(`config.category.${c}`));
  const lasted = (e: AlertEvent, now: number) => {
    const s = Math.max(0, ((e.resolved_at ? Date.parse(e.resolved_at) : now) - Date.parse(e.problem_since)) / 1000);
    return s < 60 ? t("ports.seconds", { n: Math.round(s) }) : fmtDuration(s, i18n.language);
  };
  // What the alert says besides its name.
  const about = (e: AlertEvent): string => {
    const d = e.detail ?? {};
    const unit = e.category === "port_traffic" ? " Mbps" : "%";
    if (d.class === "monitor_disk") return t("alerts.free", { v: d.value ?? "", total: d.total ?? "" });
    if (d.class === "monitor_clock") return d.value ? t("alerts.behind", { v: d.value }) : "";
    if (d.class === "monitor_data") return d.stopped && isStopped(d.stopped) ? t(`alerts.stopped.${d.stopped}`) : "";
    if (d.class === "isp_quality") return [d.loss ? t("alerts.loss", { v: d.loss }) : "", d.latency ? t("alerts.latency", { v: d.latency }) : ""].filter(Boolean).join(" · ");
    const value = d.rate ? d.rate : d.value && Number.isFinite(Number(d.value)) ? `${d.value}${unit}` : "";
    return [
      d.description ?? "",
      d.direction === "in" || d.direction === "out" ? (e.category === "port_traffic" ? t(d.direction === "in" ? "proto.infra.rx" : "proto.infra.tx") : t(d.direction === "in" ? "proto.wall.downlink" : "proto.wall.uplink")) : "",
      value,
      d.threshold && !d.rate ? t("alerts.limit", { value: `${d.threshold}${unit}` }) : "",
      e.category === "network" && d.port ? shortPort(d.port) : "",
      d.reason ? (i18n.exists(`enum.reason.${d.reason}`) ? t(`enum.reason.${d.reason}` as "enum.reason.unknown") : d.reason) : "",
      d.flaps ? t(d.class === "isp" ? "alerts.drops.line" : "alerts.drops.device", { n: d.flaps }) : "",
      d.brief ? t("alerts.brief") : "",
      d.cause && isAPRecord(d.cause) ? t("alerts.why", { why: [t(`alerts.record.${d.cause}`), d.cause_text].filter(Boolean).join(" ") }) : "",
      d.downstream && d.downstream !== "0" ? t("alerts.downstream", { n: d.downstream }) : "",
    ]
      .filter(Boolean)
      .join(" · ");
  };
  const change = (r: SiteRecord) => `${dash(r.from)} → ${dash(r.to)}`;
  const record = (r: SiteRecord) => (r.kind === "ap_channel" ? `${r.text ? `${r.text}G ` : ""}${change(r)}` : r.kind === "moved" || r.kind === "ap_upgraded" ? change(r) : (r.text ?? ""));
  const state = (e: AlertEvent) => (e.resolved_at ? t(`alerts.resolution.${e.resolution ?? "recovered"}`) : [t(`alerts.phase.${e.phase || "firing"}`), e.acked_at ? t("alerts.acked") : ""].filter(Boolean).join(" · "));
  return { category, lasted, about, record, state };
}

export function AlertsPanel({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const now = useNow(15_000);
  const { params } = useHashRoute();
  const words = useWords();
  const wanted = Number(params.get("span"));
  const span = (SPANS as readonly number[]).includes(wanted) ? wanted : 86400;
  // Half a minute at a time, so the list is not asked for on every tick.
  const to = Math.floor(now / 30_000) * 30;
  const window: [number, number] = [to - span, to];
  const history = useAlertHistory(ws, window);
  const current = useAlerts(ws);
  const [kind, setKind] = useState("");
  const [text, setText] = useState("");
  const [openOnly, setOpenOnly] = useState(false);
  const [picked, setPicked] = useState<string | null>(null);
  const [all, setAll] = useState(false);
  // The history is read twice a minute, the running alerts every five seconds:
  // the newer word counts, so that the number above and the list agree.
  const live = current.data?.events;
  const events = useMemo(() => {
    const past = history.data?.events ?? [];
    const known = new Set(past.map((e) => e.id));
    const newer = new Map((live ?? []).map((e) => [e.id, e]));
    return [...(live ?? []).filter((e) => !e.resolved_at && !known.has(e.id)), ...past.map((e) => newer.get(e.id) ?? e)];
  }, [history.data, live]);
  const records = useMemo(() => history.data?.records ?? [], [history.data]);
  const open = (current.data?.events ?? []).filter((e) => !e.resolved_at);
  const rows = useMemo(() => {
    const items: Item[] = [...events.map((e) => ({ at: e.problem_since, key: e.id, event: e })), ...records.map((r, i) => ({ at: r.at, key: `${r.kind}|${r.at}|${r.subject}|${i}`, record: r }))];
    const q = text.trim().toLowerCase();
    return items
      .filter((x) => (!kind || kind === (x.event ? x.event.category : x.record?.kind)) && (!openOnly || (x.event && !x.event.resolved_at)))
      .filter((x) => !q || [x.event?.subject, shortNames(x.event?.subject ?? ""), x.event?.detail?.address, x.event?.detail?.description, x.record?.subject, x.record?.from, x.record?.to].some((s) => s?.toLowerCase().includes(q)))
      .sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  }, [events, records, kind, text, openOnly]);
  const shown = all ? rows : rows.slice(0, 100);
  const event = events.find((e) => e.id === picked) ?? open.find((e) => e.id === picked);
  const kinds = [...new Set([...events.map((e) => e.category), ...records.map((r) => r.kind)])];
  const kindName = (k: string) => (["new_device", "moved", "config_changed", "restarted"].includes(k) || isAPRecord(k) ? t(`alerts.record.${k}` as "alerts.record.moved") : words.category(k as AlertCategory));
  const exportCSV = () => {
    const cell = (s: string) => `"${(/^[=+\-@\t]/.test(s) ? `'${s}` : s).replace(/"/g, '""')}"`;
    const lines = rows.map((x) =>
      x.event
        ? [fmtStampDateTime(x.at, i18n.language), dash(x.event.subject), words.category(x.event.category, isLine(x.event), x.event.detail?.class), words.lasted(x.event, now), words.state(x.event), words.about(x.event)]
        : [fmtStampDateTime(x.at, i18n.language), dash(x.record?.subject), kindName(x.record?.kind ?? ""), "", t("alerts.recorded"), x.record ? words.record(x.record) : ""],
    );
    const head = [t("alerts.col.since"), t("alerts.col.subject"), t("alerts.col.category"), t("alerts.col.lasted"), t("alerts.col.state"), t("alerts.col.about")];
    // The mark makes Excel read it as UTF-8.
    const url = URL.createObjectURL(new Blob([`\ufeff${[head, ...lines].map((l) => l.map(cell).join(",")).join("\r\n")}`], { type: "text/csv" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `alerts-${new Date(to * 1000).toISOString().slice(0, 10)}.csv`;
    a.click();
    URL.revokeObjectURL(url);
  };
  const btn = (on: boolean) => cn("h-7 px-2 text-xs", on ? "bg-bg-3 text-slate-50" : "text-slate-400 hover:bg-bg-2 hover:text-slate-200");
  return (
    <div className="grid gap-3" data-testid="alerts-panel">
      <div className="flex flex-wrap items-center gap-2 px-1 text-xs">
        <span className="mr-1 flex gap-3 text-sm" data-testid="alerts-summary" data-open={open.length}>
          <span className={open.length ? "font-semibold text-state-critical" : "text-slate-300"}>{t("alerts.open", { n: open.length })}</span>
        </span>
        <select className={field} value={kind} onChange={(e) => setKind(e.target.value)} aria-label={t("alerts.col.category")} data-testid="alerts-kind">
          <option value="">{t("alerts.allKinds")}</option>
          {kinds.map((k) => (
            <option key={k} value={k}>
              {kindName(k)}
            </option>
          ))}
        </select>
        <input className={cn(field, "w-40")} value={text} placeholder={t("alerts.filter")} aria-label={t("alerts.filter")} onChange={(e) => setText(e.target.value)} data-testid="alerts-filter" />
        <label className="flex items-center gap-1 text-slate-300">
          <input type="checkbox" checked={openOnly} onChange={(e) => setOpenOnly(e.target.checked)} data-testid="alerts-open-only" />
          {t("alerts.openOnly")}
        </label>
        <span className="ml-auto flex items-center gap-1">
          {SPANS.map((s) => (
            <button key={s} type="button" className={btn(s === span)} aria-pressed={s === span} onClick={() => setParam("span", s === 86400 ? undefined : String(s))} data-testid={`alerts-span-${s}`}>
              {t(`alerts.span.${s}` as "alerts.span.3600")}
            </button>
          ))}
          <Button size="sm" variant="outline" className="ml-2" onClick={exportCSV} disabled={!rows.length} data-testid="alerts-export">
            {t("alerts.export")}
          </Button>
        </span>
      </div>
      <div className="px-1 text-xs">
        <FeishuNotice ws={ws} />
      </div>
      <ErrorText error={history.error ?? current.error} />
      <Timeline events={events} window={window} onPick={(s) => setText(s)} />
      <div className="grid gap-3 xl:grid-cols-[minmax(0,1fr)_26rem]">
        <Panel title={t("alerts.records")} extra={<span>{t("alerts.total", { n: rows.length })}</span>}>
          {history.data && !rows.length ? (
            <p className="text-sm text-slate-400" data-testid="alerts-empty">
              {t("alerts.none")}
            </p>
          ) : null}
          {rows.length ? (
            <div className="overflow-x-auto">
              <table className="w-full whitespace-nowrap text-left text-sm" data-testid="alerts-table">
                <thead className="text-xs text-slate-400">
                  <tr className="[&>th]:py-1 [&>th]:pr-4 [&>th]:font-normal">
                    <th>{t("alerts.col.since")}</th>
                    <th>{t("alerts.col.subject")}</th>
                    <th>{t("alerts.col.category")}</th>
                    <th className="text-right">{t("alerts.col.lasted")}</th>
                    <th>{t("alerts.col.state")}</th>
                    <th className="w-full">{t("alerts.col.about")}</th>
                  </tr>
                </thead>
                <tbody>
                  {shown.map(({ event: e, record: r, key, at }) =>
                    e ? (
                      <tr
                        key={key}
                        className={cn("cursor-pointer border-t border-bg-3 hover:bg-bg-2 [&>td]:py-1.5 [&>td]:pr-4", picked === e.id && "bg-bg-2")}
                        onClick={() => setPicked(e.id)}
                        data-testid={`alert-${e.id}`}
                        data-category={e.category}
                        data-open={e.resolved_at ? "0" : "1"}
                      >
                        <td className="tabular-nums text-slate-400" data-testid={`alert-${e.id}-since`}>
                          {fmtStampDateTime(at, i18n.language)}
                        </td>
                        <td className="max-w-[18rem] truncate font-semibold text-slate-100">
                          <button type="button" className="hover:underline" onClick={() => setPicked(e.id)}>
                            {shortNames(dash(e.subject))}
                          </button>
                        </td>
                        <td className="text-slate-300">{words.category(e.category, isLine(e), e.detail?.class)}</td>
                        <td className="text-right tabular-nums text-slate-200">{words.lasted(e, now)}</td>
                        <td className={eventTone(e)}>{words.state(e)}</td>
                        <td className="max-w-0 truncate text-slate-400 max-md:max-w-none" title={words.about(e)}>{words.about(e)}</td>
                      </tr>
                    ) : r ? (
                      <tr key={key} className="border-t border-bg-3 [&>td]:py-1.5 [&>td]:pr-4" data-testid="alert-record" data-kind={r.kind}>
                        <td className="tabular-nums text-slate-400">{fmtStampDateTime(at, i18n.language)}</td>
                        <td className="max-w-[18rem] truncate text-slate-200">
                          {r.port_id ? <Go href={portHref(r.port_id)}>{dash(r.subject)}</Go> : r.device_id ? <Go href={deviceHref(r.device_id)}>{dash(r.subject)}</Go> : dash(r.subject)}
                        </td>
                        <td className="text-slate-300">{kindName(r.kind)}</td>
                        <td />
                        <td className="text-slate-400">{t("alerts.recorded")}</td>
                        <td className="max-w-0 truncate text-slate-400 max-md:max-w-none" title={words.record(r)}>{words.record(r)}</td>
                      </tr>
                    ) : null,
                  )}
                </tbody>
              </table>
              {rows.length > shown.length ? (
                <button type="button" className="mt-1 text-xs text-sky-300 hover:underline" onClick={() => setAll(true)}>
                  {t("alerts.showAll", { n: rows.length })}
                </button>
              ) : null}
            </div>
          ) : null}
        </Panel>
        <div className="min-w-0 space-y-3">
          {event ? <Detail key={event.id} ws={ws} e={event} now={now} onClose={() => setPicked(null)} /> : null}
          <Mutes ws={ws} />
          <Limits ws={ws} />
          <Deliveries ws={ws} />
        </div>
      </div>
    </div>
  );
}

const Go = ({ href, children }: { href: string; children: ReactNode }) => (
  <a className="hover:underline" href={href}>
    {children}
  </a>
);

const LANES = 12;

// When each device had an alert: red while it did not answer.
function Timeline({ events, window: [from, to], onPick }: { events: AlertEvent[]; window: [number, number]; onPick: (subject: string) => void }) {
  const { t, i18n } = useTranslation();
  const list = useMemo(() => lanes(events, [from, to]), [events, from, to]);
  const [all, setAll] = useState(false);
  if (!list.length) return null;
  const span = to - from;
  const ticks = Array.from({ length: 7 }, (_, i) => from + (span * i) / 6);
  const label = (s: number) => new Date(s * 1000).toLocaleString(i18n.language, span > 86400 ? { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false } : { hour: "2-digit", minute: "2-digit", hour12: false });
  const time = (s: number) => (s < 60 ? t("ports.seconds", { n: Math.round(s) }) : fmtDuration(s, i18n.language));
  const row = "grid grid-cols-[minmax(6rem,11rem)_minmax(0,1fr)_7rem] items-center gap-3 max-md:grid-cols-[6rem_minmax(0,1fr)_4.5rem]";
  return (
    <Panel
      testId="alerts-timeline"
      title={
        <>
          {t("alerts.timeline")}
          <span className="ml-3 inline-flex gap-3 text-xs font-normal text-slate-400">
            {(["offline", "other"] as const).map((k) => (
              <span key={k} className="inline-flex items-center gap-1">
                <span className="inline-block h-2.5 w-2.5" style={{ background: k === "offline" ? STATE.critical : STATE.degraded }} aria-hidden />
                {t(`alerts.lane.${k}`)}
              </span>
            ))}
          </span>
        </>
      }
      extra={<span>{t("alerts.lane.total")}</span>}
    >
      <ul className="space-y-1.5 text-xs">
        {(all ? list : list.slice(0, LANES)).map((l) => (
          <li key={l.subject} className={row} data-testid="alerts-lane">
            <button type="button" className="truncate text-left text-sm text-slate-200 hover:underline" onClick={() => onPick(l.subject)}>
              {shortNames(dash(l.subject))}
            </button>
            <span className="relative h-4 bg-bg-3">
              {l.bars.map((b, i) => (
                <span
                  key={i}
                  className="absolute inset-y-0"
                  style={{ left: `${((b.from - from) / span) * 100}%`, width: `max(3px, ${((b.to - b.from) / span) * 100}%)`, background: b.offline ? STATE.critical : STATE.degraded, zIndex: b.offline ? 1 : 0 }}
                  title={`${label(b.from)} → ${label(b.to)} · ${time(b.to - b.from)}`}
                />
              ))}
            </span>
            <span className={cn("text-right tabular-nums", l.offline ? "text-state-critical" : "text-slate-400")}>{l.offline ? time(l.offline) : "—"}</span>
          </li>
        ))}
      </ul>
      <div className={cn(row, "mt-1 text-xs")}>
        <span>
          {list.length > LANES ? (
            <button type="button" className="text-sky-300 hover:underline" onClick={() => setAll((x) => !x)}>
              {all ? t("alerts.lane.less") : t("alerts.lane.more", { n: list.length - LANES })}
            </button>
          ) : null}
        </span>
        <span className="flex justify-between tabular-nums" style={{ color: INK.quiet }}>
          {ticks.map((x, i) => (
            <span key={i} className={i % 3 ? "max-md:hidden" : undefined}>
              {label(x)}
            </span>
          ))}
        </span>
        <span />
      </div>
    </Panel>
  );
}

function Detail({ ws, e, now, onClose }: { ws?: string; e: AlertEvent; now: number; onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const words = useWords();
  const can = useCanWrite(ws);
  const act = useAlertActions(ws);
  const d = e.detail ?? {};
  const [minutes, setMinutes] = useState(30);
  const muted = useMutes(ws).data?.some((m) => m.scope === "alert" && m.value === e.key);
  const rows: { k: string; v: ReactNode }[] = [
    { k: t("alerts.col.since"), v: fmtStampDateTime(e.problem_since, i18n.language) },
    ...(e.resolved_at ? [{ k: t("alerts.ended"), v: fmtStampDateTime(e.resolved_at, i18n.language) }] : []),
    { k: t("alerts.col.lasted"), v: words.lasted(e, now) },
    ...(dash(d.address) !== "—" ? [{ k: t("proto.topo.address"), v: d.address }] : []),
    ...(words.about(e) ? [{ k: t("alerts.col.about"), v: words.about(e) }] : []),
    ...(e.delivery ? [{ k: t("alerts.feishu"), v: t(`alerts.delivery.${e.delivery}`) }] : []),
    ...(e.acked_at ? [{ k: t("alerts.acked"), v: fmtStampDateTime(e.acked_at, i18n.language) }] : []),
  ];
  return (
    <Panel
      testId="alert-detail"
      title={
        <span className={e.resolved_at ? undefined : "text-state-critical"}>
          {shortNames(dash(e.subject))} · {words.category(e.category, isLine(e), e.detail?.class)}
        </span>
      }
      extra={
        <button type="button" className="hover:text-slate-200" onClick={onClose}>
          {t("common.close")}
        </button>
      }
    >
      <Pairs rows={rows} />
      <div className="mt-2 flex flex-wrap items-center gap-2 text-xs">
        {can && !e.resolved_at ? (
          <Button size="sm" variant="outline" disabled={act.ack.isPending} onClick={() => act.ack.mutate({ id: e.id, acked: !e.acked_at })} data-testid="alert-ack">
            {t(e.acked_at ? "alerts.unack" : "alerts.ack")}
          </Button>
        ) : null}
        {can && !muted ? (
          <span className="inline-flex">
            <Button size="sm" variant="outline" disabled={act.mute.isPending} onClick={() => act.mute.mutate({ scope: "alert", value: e.key, label: `${e.subject} · ${words.category(e.category, isLine(e), e.detail?.class)}`, reason: "", minutes })} data-testid="alert-mute">
              {t("alerts.mute.this")}
            </Button>
            <Length value={minutes} onChange={setMinutes} />
          </span>
        ) : null}
        <a className={linkBtn} href={`#/diag?tool=alerts&view=reports&fault=${encodeURIComponent(e.id)}`} data-testid="alert-report">
          {t("incidents.report")}
        </a>
        {d.port_id ? (
          <a className={linkBtn} href={portHref(d.port_id)}>
            {t("alerts.openPort")}
          </a>
        ) : null}
        {d.device_id ? (
          <a className={linkBtn} href={deviceHref(d.device_id)}>
            {t("alerts.openDevice")}
          </a>
        ) : null}
      </div>
      <ErrorText error={act.ack.error ?? act.mute.error} />
    </Panel>
  );
}

const linkBtn = "inline-flex h-7 items-center rounded border border-bg-3 px-2 text-xs font-medium text-slate-200 hover:bg-bg-2";

function Length({ value, onChange }: { value: number; onChange: (m: number) => void }) {
  const { t } = useTranslation();
  return (
    <select className={field} value={value} onChange={(e) => onChange(Number(e.target.value))} aria-label={t("alerts.mute.length")} data-testid="mute-length">
      {MUTES.map((m) => (
        <option key={m} value={m}>
          {t(`alerts.mute.for.${m}` as "alerts.mute.for.30")}
        </option>
      ))}
    </select>
  );
}

function Mutes({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const words = useWords();
  const can = useCanWrite(ws);
  const list = useMutes(ws);
  const act = useAlertActions(ws);
  const [scope, setScope] = useState("");
  const [reason, setReason] = useState("");
  const [minutes, setMinutes] = useState(120);
  const name = (m: Mute) => (m.scope === "all" ? t("alerts.mute.all") : m.scope === "category" ? words.category(m.value as AlertCategory) : dash(m.label) === "—" ? dash(m.value) : m.label);
  return (
    <Panel title={t("alerts.mute.title")} testId="alert-mutes">
      <p className="mb-2 text-xs text-slate-400">{t("alerts.mute.hint")}</p>
      {can ? (
        <form
          className="mb-2 flex flex-wrap items-center gap-1.5 text-xs"
          onSubmit={(e) => {
            e.preventDefault();
            act.mute.mutate({ scope: scope ? "category" : "all", value: scope, label: "", reason, minutes }, { onSuccess: () => setReason("") });
          }}
        >
          <select className={cn(field, "max-w-[9rem]")} value={scope} onChange={(e) => setScope(e.target.value)} aria-label={t("alerts.mute.scope")} data-testid="mute-scope">
            <option value="">{t("alerts.mute.all")}</option>
            {CATEGORIES.map((c) => (
              <option key={c} value={c}>
                {t(`config.category.${c}`)}
              </option>
            ))}
          </select>
          <Length value={minutes} onChange={setMinutes} />
          <input className={cn(field, "w-24 flex-1")} value={reason} maxLength={100} placeholder={t("alerts.mute.reason")} aria-label={t("alerts.mute.reason")} onChange={(e) => setReason(e.target.value)} data-testid="mute-reason" />
          <Button size="sm" type="submit" disabled={act.mute.isPending} data-testid="mute-add">
            {t("alerts.mute.add")}
          </Button>
        </form>
      ) : null}
      <ErrorText error={list.error ?? act.mute.error ?? act.unmute.error} />
      {list.data?.length ? (
        <ul className="text-sm">
          {list.data.map((m) => (
            <li key={m.id} className="flex items-baseline gap-3 border-t border-bg-3 py-1.5" data-testid="mute" data-scope={m.scope}>
              <span className="min-w-0 flex-1 truncate text-slate-100">
                {name(m)}
                {m.reason ? <span className="text-slate-400">{` · ${m.reason}`}</span> : null}
              </span>
              <span className="shrink-0 text-xs tabular-nums text-slate-400">{t("alerts.mute.until", { time: fmtStampDateTime(m.until, i18n.language).slice(0, -3) })}</span>
              {can ? (
                <button type="button" className="shrink-0 text-xs text-sky-300 hover:underline" onClick={() => act.unmute.mutate(m.id)} data-testid="mute-end">
                  {t("alerts.mute.end")}
                </button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : list.data ? (
        <p className="text-xs text-slate-400" data-testid="mutes-none">
          {t("alerts.mute.none")}
        </p>
      ) : null}
    </Panel>
  );
}

// Every port with a traffic limit, with its traffic now.
function Limits({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const can = useCanWrite(ws);
  const list = usePortLimits(ws);
  const save = useSetPortLimit(ws);
  const limitText = useLimitText();
  return (
    <Panel title={t("ports.limit.list")} testId="port-limits">
      <ErrorText error={list.error ?? save.error} />
      {list.data?.length ? (
        <ul className="text-sm">
          {list.data.map((l) => {
            const over = (now: number | null, limit: number | null) => now !== null && limit !== null && now > limit * 1e6;
            const bad = over(l.in_bps, l.in_mbps) || over(l.out_bps, l.out_mbps);
            return (
              <li key={l.port_id} className="border-t border-bg-3 py-1.5" data-testid="port-limit-row" data-port={l.port_id}>
                <div className="flex items-baseline gap-3">
                  <a className="min-w-0 flex-1 truncate text-slate-100 hover:underline" href={portHref(l.port_id)}>
                    {l.port ? `${l.device} ${shortPort(l.port)}` : t("ports.limit.gone")}
                    {l.description ? <span className="text-slate-400">{` · ${l.description}`}</span> : null}
                  </a>
                  {can ? (
                    <>
                      <a className="shrink-0 text-xs text-sky-300 hover:underline" href={portHref(l.port_id)}>
                        {t("ports.limit.edit")}
                      </a>
                      <button type="button" className="shrink-0 text-xs text-sky-300 hover:underline" disabled={save.isPending} onClick={() => void ask({ text: t("ports.limit.confirm", { name: `${l.device} ${shortPort(l.port)}`, interpolation: { escapeValue: false } }), yes: t("ports.limit.remove") }).then((yes) => yes && save.mutate({ port: l.port_id, in_mbps: null, out_mbps: null }))} data-testid="port-limit-remove">
                        {t("ports.limit.remove")}
                      </button>
                    </>
                  ) : null}
                </div>
                <p className="flex flex-wrap gap-x-4 text-xs tabular-nums text-slate-400">
                  <span>{limitText(l)}</span>
                  <span className={bad ? "font-semibold text-state-critical" : undefined}>{t("ports.limit.now", { rx: fmtBps(l.in_bps), tx: fmtBps(l.out_bps) })}</span>
                </p>
              </li>
            );
          })}
        </ul>
      ) : list.data ? (
        <p className="text-xs text-slate-400" data-testid="port-limits-none">
          {t("ports.limit.howTo")}
        </p>
      ) : null}
    </Panel>
  );
}

// Which cards went out: for who is signed in.
function Deliveries({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const deliveries = useDeliveries(ws);
  const code = useDeliveryError();
  const signedIn = useSignedIn();
  if (!signedIn) return null;
  return (
    <Panel title={t("alerts.deliveries")} extra={<FeishuTest ws={ws} />}>
      {deliveries.data?.deliveries.length === 0 ? <p className="text-xs text-slate-400">{t("alerts.none")}</p> : null}
      <ul className="max-h-64 overflow-y-auto text-xs">
        {(deliveries.data?.deliveries ?? []).map((d) => (
          <li key={d.id} className="flex flex-wrap gap-2 border-t border-bg-3 py-1" data-testid={`delivery-${d.id}`} data-state={d.state}>
            <span className="tabular-nums text-slate-400" data-testid={`delivery-${d.id}-time`}>
              {fmtStampDateTime(d.created_at, i18n.language)}
            </span>
            <span className="text-slate-300">{t(`alerts.kind.${d.kind}`)}</span>
            <span className={deliveryTone[d.state]}>{t(`alerts.delivery.${d.state}`)}</span>
            {d.last_error ? <span className="text-slate-500">{code(d.last_error)}</span> : null}
          </li>
        ))}
      </ul>
    </Panel>
  );
}
