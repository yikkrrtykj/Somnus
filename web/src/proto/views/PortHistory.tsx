import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Search } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { Button } from "@/components/ui/button";
import { DOWN, INK, STATE, UP } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { dash } from "@/live/infra";
import {
  deviceHref,
  interruptions,
  linkRuns,
  lookupHref,
  shortPort,
  stayAt,
  total,
  troubles,
  useLookup,
  usePortDetail,
  usePortSeries,
  useSetPortLimit,
  windowFor,
  type Lookup,
  type PortDetail,
  type PortRef,
  type PortSeries,
  type Trouble,
} from "@/live/ports";
import { around, CAUSE, courseOf, errorsOf, type ErrorSource } from "@/live/portErrors";
import { Chart } from "../Chart";
import { fmtBps, fmtDuration, fmtStampDateTime, fmtTime } from "../format";
import { field, Pairs, Sub, useCanWrite, usePoE } from "../parts";
import { useSpeed } from "../PortGrid";
import { setParam, useHashRoute, useTime } from "../time";
import { Panel } from "../ui";
import { DataState } from "./Bigscreen";

// Somebody says a computer's network was slow at eight: find the switch
// port it was on, and what that port did at eight. The search takes an IP,
// a MAC, a seat, a port description or a switch with its port; a port can
// also be opened from the topology and the device page.

// The same in every language.
const UNIT = "Mbps";
const count = (n: number) => n.toLocaleString("en-US");

export function PortHistory({ ws }: { ws?: string }) {
  const { params } = useHashRoute();
  const time = useTime();
  const q = params.get("q") ?? "";
  const chosen = params.get("port") ?? "";
  const window = windowFor(time.range, time.now);
  const found = useLookup(ws, q);
  const hit = found.data && found.data.stays.length ? stayAt(found.data.stays, window) : undefined;
  const only = found.data?.ports.length === 1 && !found.data.more ? found.data.ports[0] : undefined;
  const port = chosen || (q ? (hit?.stay.port_id ?? only?.port_id ?? "") : "");
  return (
    <div className="grid gap-2" data-testid="port-history" data-port={port}>
      <SearchBox key={q} q={q} />
      <ErrorText error={found.error} />
      {q && !found.data && found.isLoading ? <DataState status="loading" testId="port-search" /> : null}
      {q && found.data ? <Result q={q} r={found.data} port={port} inside={hit?.inside ?? true} /> : null}
      {port ? <Port key={port} ws={ws} port={port} window={window} r={q ? found.data : undefined} /> : null}
    </div>
  );
}

function SearchBox({ q }: { q: string }) {
  const { t } = useTranslation();
  const [value, setValue] = useState(q);
  return (
    <form
      className="flex flex-wrap items-center gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        setParam("port", undefined);
        setParam("q", value.trim().slice(0, 100) || undefined);
      }}
    >
      <input
        className="h-9 w-80 max-w-full rounded border border-bg-3 bg-bg-0 px-3 text-sm text-slate-100 focus:border-sky-400 focus:outline-none"
        value={value}
        placeholder={t("ports.placeholder")}
        aria-label={t("ports.placeholder")}
        spellCheck={false}
        autoFocus={!q}
        onChange={(e) => setValue(e.target.value)}
        data-testid="port-q"
      />
      <Button type="submit" variant="outline" data-testid="port-go">
        <Search className="h-3.5 w-3.5" aria-hidden />
        {t("ports.go")}
      </Button>
      <span className="text-xs text-slate-400">{t("ports.hint")}</span>
    </form>
  );
}

// Result says what the search found before the port itself: nothing and
// why, several ports to choose from, or that the device was elsewhere.
function Result({ q, r, port, inside }: { q: string; r: Lookup; port: string; inside: boolean }) {
  const { t, i18n } = useTranslation();
  const since = r.since ? t("ports.since", { time: fmtStampDateTime(r.since, i18n.language) }) : t("ports.noRecords");
  if (r.reason)
    return (
      <div className="border-t border-bg-3 px-2.5 py-2 text-sm text-slate-200" data-testid="port-none" data-reason={r.reason}>
        <p>{t(`ports.reason.${r.reason}`, { q })}</p>
        {r.reason === "no_port" && r.mac && dash(r.mac) !== "—" ? <p className="mt-0.5 text-xs tabular-nums text-slate-400">{`MAC ${r.mac}`}</p> : null}
        {r.kind !== "port" ? <p className="mt-0.5 text-xs text-slate-400">{since}</p> : null}
      </div>
    );
  if (r.kind === "port")
    return r.ports.length > 1 ? (
      <div className="border-t border-bg-3 px-2.5 py-2" data-testid="port-choices">
        <Sub note={r.more ? t("ports.moreMatches") : undefined}>{t("ports.matches", { n: r.ports.length })}</Sub>
        <ul className="grid gap-x-6 text-sm sm:grid-cols-2 xl:grid-cols-4">
          {r.ports.map((p) => (
            <li key={p.port_id} className="border-t border-bg-3">
              <button type="button" className={cn("flex w-full gap-2 py-1 text-left hover:bg-bg-2", p.port_id === port ? "text-sky-300" : "text-slate-200")} onClick={() => setParam("port", p.port_id)} data-testid={`port-choice-${p.port_id}`}>
                <span className="shrink-0">{`${p.device} ${shortPort(p.port)}`}</span>
                <span className="truncate text-slate-400">{p.description}</span>
              </button>
            </li>
          ))}
        </ul>
      </div>
    ) : null;
  return inside ? null : (
    <p className="px-2.5 text-xs text-state-degraded" data-testid="port-elsewhere">
      {t("ports.elsewhere")} {since}
    </p>
  );
}

function PortName({ p }: { p: PortRef }) {
  return (
    <>
      <a className="font-semibold text-slate-50 hover:underline" href={deviceHref(p.device_id)}>
        {p.device}
      </a>{" "}
      <span className="font-semibold text-slate-50">{shortPort(p.port)}</span>
    </>
  );
}

function Port({ ws, port, window, r }: { ws?: string; port: string; window: [number, number]; r?: Lookup }) {
  const { t, i18n } = useTranslation();
  const speed = useSpeed();
  const poe = usePoE();
  const time = useTime();
  const detail = usePortDetail(ws, port, window);
  const d = detail.data;
  const series = usePortSeries(ws, d?.port.device_id, port, window);
  const s = series.data;
  const bad = useMemo(() => (s ? troubles(s).map((x) => ({ ...x, course: x.errors ? courseOf(s, s.errors, x) : undefined, dropped: x.discards ? courseOf(s, s.discards, x) : undefined })) : []), [s]);
  const bands = useMemo(() => bad.map((x): [number, number] => [x.from, x.to]), [bad]);
  if (!d) return detail.error ? <ErrorText error={detail.error} /> : <DataState status="loading" testId="port-state" />;
  const p = d.port;
  // The device that was asked for, on this port.
  const who = r?.stays.find((x) => x.port_id === port);
  const errors = s ? total(s.errors) : null;
  const discards = s ? total(s.discards) : null;
  const cut = s ? interruptions(s) : null;
  const peak = (v: (number | null)[]) => (v.some((x) => x !== null) ? Math.max(...v.map((x) => x ?? 0)) : null);
  const top = (v: (number | null)[]) => {
    const x = peak(v);
    if (x === null) return "—";
    const mbps = p.speed_mbps ?? s?.speed ?? null;
    return `${fmtBps(x)}${mbps ? ` · ${t("ports.used", { value: `${Math.round((x / (mbps * 1e6)) * 100)}%` })}` : ""}`;
  };
  const day = window[1] - window[0] > 86400 / 2;
  const clock = (x: number) => (day ? fmtStampDateTime(new Date(x * 1000).toISOString(), i18n.language).slice(0, -3) : fmtTime(x, i18n.language).slice(0, -3));
  const zoom = (from: number, to: number) => time.setRange({ mode: "history", from: from - 300, to: Math.min(time.now, to + 300) });
  const step = s ? (s.step < 60 ? t("ports.perSeconds", { n: s.step }) : t("ports.perMinutes", { n: Math.round(s.step / 60) })) : "";
  return (
    <>
      <header className="px-2.5 pt-1" data-testid="port-title">
        {who ? (
          <p className="flex flex-wrap items-baseline gap-x-3">
            <span className="text-xl font-semibold tabular-nums text-slate-50">{who.ip || dash(who.mac)}</span>
            {who.ip && dash(who.mac) !== "—" ? <span className="text-xs tabular-nums text-slate-400">{who.mac}</span> : null}
          </p>
        ) : null}
        <p className={cn("flex flex-wrap items-baseline gap-x-3 text-slate-300", !who && "text-lg")}>
          <span>
            {who ? `${t("ports.on")} ` : ""}
            <PortName p={p} />
          </span>
          <span className="text-sm text-slate-400" data-testid="port-now">
            {[p.description, p.peer ? t("ports.leadsTo", { name: [p.peer, p.peer_port ? shortPort(p.peer_port) : ""].filter(Boolean).join(" ") }) : "", speed(p.speed_mbps ? p.speed_mbps * 1e6 : undefined), t(`ports.status.${p.status}`), poe(p.poe) ? `PoE ${poe(p.poe)}` : ""].filter(Boolean).join(" · ")}
          </span>
        </p>
      </header>
      <ErrorText error={series.error} />
      <div className="grid gap-3 xl:grid-cols-[minmax(0,1fr)_24rem]">
        <div className="min-w-0 space-y-2">
          {s && s.t.length ? (
            <>
              <Panel title={t("proto.topo.traffic")} testId="port-traffic">
                <Chart
                  testId="port-traffic-chart"
                  t={s.t}
                  range={[s.from, s.to]}
                  unit="bps"
                  height={210}
                  bands={bands}
                  offAt={s.off}
                  series={[
                    { label: t("proto.infra.rx"), color: DOWN, values: s.in, peak: s.inPeak },
                    { label: t("proto.infra.tx"), color: UP, values: s.out, peak: s.outPeak },
                  ]}
                />
              </Panel>
              <Panel title={<>{t("proto.topo.errors")} <span className="text-xs font-normal text-slate-400">{step}</span></>} testId="port-errors">
                <Chart testId="port-errors-chart" t={s.t} range={[s.from, s.to]} unit="count" height={130} bands={bands} offAt={s.off} series={[{ label: t("proto.topo.errors"), color: STATE.critical, values: s.errors, bars: true }]} />
              </Panel>
              <Panel title={<>{t("proto.topo.discards")} <span className="text-xs font-normal text-slate-400">{step}</span></>} testId="port-discards">
                <Chart testId="port-discards-chart" t={s.t} range={[s.from, s.to]} unit="count" height={130} bands={bands} offAt={s.off} series={[{ label: t("proto.topo.discards"), color: STATE.degraded, values: s.discards, bars: true }]} />
              </Panel>
              <LinkBar s={s} />
            </>
          ) : series.isLoading ? (
            <DataState status="loading" testId="port-series" />
          ) : (
            <p className="border-t border-bg-3 px-2.5 py-3 text-sm text-slate-400" data-testid="port-no-series">
              {t("ports.noSeries")}
            </p>
          )}
        </div>
        <div className="min-w-0 space-y-3">
          {s && s.t.length ? (
            <section className="border-t border-bg-3 px-2.5 pt-1.5">
              <Sub note={`${clock(s.from)} → ${clock(s.to)}`}>{t("ports.totals")}</Sub>
              <Pairs
                testId="port-totals"
                rows={[
                  { k: t("proto.topo.errors"), v: errors === null ? "—" : t("ports.packets", { n: count(errors) }), bad: bad.some((x) => x.course && x.course !== "single") ? "critical" : false, id: "port-total-errors" },
                  { k: t("proto.topo.discards"), v: discards === null ? "—" : t("ports.packets", { n: count(discards) }), bad: discards ? "degraded" : false, id: "port-total-discards" },
                  { k: t("ports.cut"), v: cut && (cut.n || cut.seconds) ? t("ports.cutFor", { n: cut.n, time: cut.seconds < 60 ? t("ports.seconds", { n: cut.seconds }) : fmtDuration(cut.seconds, i18n.language) }) : t("ports.times", { n: 0 }), bad: cut?.n ? "critical" : false, id: "port-total-cut" },
                  { k: t("ports.topIn"), v: top(s.inPeak?.values ?? s.in), id: "port-top-in" },
                  { k: t("ports.topOut"), v: top(s.outPeak?.values ?? s.out) },
                ]}
              />
            </section>
          ) : null}
          {s && s.t.length ? (
            <section className="border-t border-bg-3 px-2.5 pt-1.5" data-testid="port-troubles" data-n={bad.length}>
              <Sub>{t("ports.troubles")}</Sub>
              {bad.length ? (
                <ul className="text-xs">
                  {[...bad].reverse().slice(0, 12).map((x) => (
                    <li key={x.from} className="border-t border-bg-3">
                      <button type="button" className="flex w-full gap-3 py-1.5 text-left hover:bg-bg-2" onClick={() => zoom(x.from, x.to)}>
                        <span className={cn("shrink-0 tabular-nums", (x.course && x.course !== "single") || x.downs ? "text-state-critical" : x.discards ? "text-state-degraded" : "text-slate-400")}>{clock(x.from) === clock(x.to) ? clock(x.to) : `${clock(x.from)} → ${clock(x.to)}`}</span>
                        <span className="min-w-0 space-y-0.5 text-slate-200">
                          {x.course ? <ErrorLines x={x} course={x.course} sources={d.error_sources ?? []} until={s.to} now={time.now} /> : null}
                          {x.dropped ? (
                            <span className="block" data-testid="port-trouble-discards">
                              {t(x.outDiscards * 2 > x.discards ? "ports.discardsOut" : "ports.nDiscards", { n: count(x.discards) })}
                              <span className="block text-slate-400">{t(`ports.discarded.${x.outDiscards * 2 > x.discards ? "out" : "in"}.${x.dropped === "lasting" ? "lasting" : "single"}`)}</span>
                            </span>
                          ) : null}
                          {x.downs ? <span className="block">{t("ports.nCuts", { n: x.downs })}</span> : null}
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-xs text-slate-400">{t("ports.noTroubles")}</p>
              )}
            </section>
          ) : null}
          <Stays d={d} r={r} port={port} />
          {d.events.length ? (
            <section className="border-t border-bg-3 px-2.5 pt-1.5" data-testid="port-events">
              <Sub>{t("ports.events")}</Sub>
              <ul className="max-h-48 overflow-y-auto text-xs">
                {d.events.map((e) => (
                  <li key={`${e.at}|${e.state}`} className="flex gap-3 border-t border-bg-3 py-1">
                    <span className="shrink-0 tabular-nums text-slate-400">{fmtStampDateTime(e.at, i18n.language)}</span>
                    <EventState state={e.state} reason={e.reason} />
                  </li>
                ))}
              </ul>
            </section>
          ) : null}
          <LimitForm key={`${d.limit?.updated_at ?? ""}`} ws={ws} port={port} d={d} />
        </div>
      </div>
    </>
  );
}

// The errors of one trouble: received or sent, of which kind, from what, and
// whether to do something. Those of an aggregate are told by member.
function ErrorLines({ x, course, sources, until, now }: { x: Trouble; course: "lasting" | "many" | "single"; sources: ErrorSource[]; until: number; now: number }) {
  const { t } = useTranslation();
  const several = sources.length > 1;
  const parts = sources.flatMap((s) => {
    if (!several) return [{ s, e: errorsOf(x, s.reads, now) }];
    const { before, after } = around(s.reads, x.from, x.to);
    const own = { from: x.from, to: x.to, inErrors: Math.max(0, (after?.in ?? 0) - (before?.in ?? 0)), outErrors: Math.max(0, (after?.out ?? 0) - (before?.out ?? 0)) };
    return before && after && own.inErrors + own.outErrors > 0 ? [{ s, e: errorsOf(own, s.reads, now) }] : [];
  });
  const list = parts.length ? parts : [{ s: undefined, e: errorsOf(x, [], now) }];
  const top = list.flatMap((p) => p.e.kinds).sort((a, b) => b.n - a.n)[0];
  const quiet = Math.floor((until - x.to) / 60);
  const act = top ? t(`ports.act.${CAUSE[top.kind]}`) : t("ports.act.unknown");
  return (
    <span className="block" data-testid="port-trouble-errors" data-course={course}>
      {list.map(({ s, e }) => (
        <span className="block" key={s?.port_id ?? "-"}>
          <span className="block">
            {s?.member ? <span className="font-semibold">{`${t("ports.member", { port: shortPort(s.port) })} `}</span> : null}
            {[e.rx ? t("ports.rxErrors", { n: count(e.rx) }) : "", e.tx ? t("ports.txErrors", { n: count(e.tx) }) : ""].filter(Boolean).join("，")}
          </span>
          <span className="block text-slate-400">
            {[
              ...e.kinds.map((k) => t("ports.nOfKind", { kind: t(`ports.kind.${k.kind}`), n: count(k.n) })),
              e.why ? (e.why === "other" ? (e.kinds.length ? t("ports.unknownRest", { n: count(e.unknown) }) : t(e.noFCS ? "ports.unknown.noFCS" : "ports.unknown.other")) : t(`ports.unknown.${e.why}`)) : "",
            ]
              .filter(Boolean)
              .join("，")}
          </span>
        </span>
      ))}
      {!parts.length && several ? <span className="block text-slate-400">{t("ports.members", { ports: sources.map((s) => shortPort(s.port)).join("、") })}</span> : null}
      {top ? <span className="block text-slate-400">{t("ports.cause", { cause: t(`ports.causes.${CAUSE[top.kind]}`) })}</span> : null}
      <span className={cn("block", course === "single" ? "text-slate-400" : "text-state-critical")} data-testid="port-trouble-verdict">
        {course === "lasting" ? t("ports.verdict.lasting", { act }) : course === "many" ? t("ports.verdict.many", { act: top ? act : t("ports.act.moment") }) : quiet >= 2 ? t("ports.verdict.over", { n: quiet }) : t("ports.verdict.wait")}
      </span>
    </span>
  );
}

// What a switch logged about a port.
export function EventState({ state, reason }: { state: string; reason?: string }) {
  const { t } = useTranslation();
  const known = state === "up" || state === "down" || state === "administratively down" || state === "err-disabled";
  const key = state === "administratively down" ? "shut" : state === "err-disabled" ? "errDisabled" : state;
  return (
    <span className={state === "down" || state === "err-disabled" ? "text-state-critical" : "text-slate-200"}>
      {known ? t(`ports.event.${key}` as "ports.event.up") : state}
      {reason ? ` · ${reason}` : ""}
    </span>
  );
}

// The link of the port along the same period: connected, cut, not read.
function LinkBar({ s }: { s: PortSeries }) {
  const { t, i18n } = useTranslation();
  const span = s.to - s.from || 1;
  const key = (up: boolean | null) => (up === null ? "unread" : up ? "up" : "down");
  const color = { up: INK.soft, down: STATE.critical, unread: INK.grid };
  return (
    <Panel
      title={
        <>
          {t("ports.link")}{" "}
          <span className="ml-1 inline-flex gap-3 text-xs font-normal text-slate-400">
            {(["up", "down", "unread"] as const).map((k) => (
              <span key={k} className="inline-flex items-center gap-1">
                <span className="inline-block h-2.5 w-2.5" style={{ background: color[k] }} aria-hidden />
                {t(`ports.linkState.${k}`)}
              </span>
            ))}
          </span>
        </>
      }
      testId="port-link"
    >
      {/* As wide as the plots above: their value axis is 72 px. */}
      <div className="relative ml-[72px] h-4 bg-bg-2">
        {linkRuns(s).map((r) => (
          <span
            key={r.from}
            className="absolute inset-y-0"
            style={{ left: `${((r.from - s.from) / span) * 100}%`, width: `max(2px, ${((r.to - r.from) / span) * 100}%)`, background: color[key(r.up)] }}
            title={`${fmtTime(r.from, i18n.language)} → ${fmtTime(r.to, i18n.language)} · ${t(`ports.linkState.${key(r.up)}`)}`}
            data-state={key(r.up)}
          />
        ))}
      </div>
    </Panel>
  );
}

// Where the searched device was, or who was on this port in the period.
function Stays({ d, r, port }: { d: PortDetail; r?: Lookup; port: string }) {
  const { t, i18n } = useTranslation();
  const mine = !!r?.stays.length;
  const rows = mine ? r.stays : d.stays;
  const at = (s: string) => fmtStampDateTime(s, i18n.language).slice(0, -3);
  return (
    <section className="border-t border-bg-3 px-2.5 pt-1.5" data-testid="port-stays" data-n={rows.length}>
      <Sub note={mine ? undefined : t("ports.inPeriod")}>{t("ports.stays")}</Sub>
      {rows.length ? (
        <ul className="max-h-64 overflow-y-auto text-xs">
          {rows.map((s) => (
            <li key={`${s.port_id}|${s.mac}|${s.from}`} className="flex flex-wrap items-baseline justify-between gap-x-3 border-t border-bg-3 py-1.5">
              <span className="tabular-nums text-slate-400">{s.current ? t("ports.from", { time: at(s.from) }) : `${at(s.from)} → ${at(s.to)}`}</span>
              {!mine && !s.ip && dash(s.mac) === "—" ? (
                <span>—</span>
              ) : !mine ? (
                <a className="tabular-nums text-slate-200 hover:underline" href={lookupHref(s.ip || s.mac)} title={dash(s.mac)}>
                  {s.ip || dash(s.mac)}
                </a>
              ) : s.port_id === port ? (
                <span className="text-slate-100">{`${s.device} ${shortPort(s.port)}`}</span>
              ) : (
                <button type="button" className="text-sky-300 hover:underline" onClick={() => setParam("port", s.port_id)}>{`${s.device} ${shortPort(s.port)}`}</button>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-slate-400">{t(d.port.peer ? "ports.behindPeer" : "ports.noStays")}</p>
      )}
      {!mine && d.more ? <p className="border-t border-bg-3 pt-1 text-xs text-slate-400">{t("ports.moreStays")}</p> : null}
      {mine && r?.since ? <p className="border-t border-bg-3 pt-1 text-xs text-slate-500">{t("ports.since", { time: at(r.since) })}</p> : null}
    </section>
  );
}

const num = (s: string): number | null | undefined => {
  if (!s.trim()) return null;
  const v = Number(s);
  return Number.isFinite(v) && v > 0 && v <= 1e6 ? v : undefined;
};

// The traffic limit of the port: Feishu hears when it is over for a minute.
function LimitForm({ ws, port, d }: { ws?: string; port: string; d: PortDetail }) {
  const { t } = useTranslation();
  const can = useCanWrite(ws);
  const save = useSetPortLimit(ws);
  const limitText = useLimitText();
  const text = (v: number | null | undefined) => (v === null || v === undefined ? "" : String(v));
  const [rx, setRx] = useState(text(d.limit?.in_mbps));
  const [tx, setTx] = useState(text(d.limit?.out_mbps));
  const [a, b] = [num(rx), num(tx)];
  const same = a === (d.limit?.in_mbps ?? null) && b === (d.limit?.out_mbps ?? null);
  const input = (label: string, value: string, set: (s: string) => void, bad: boolean, id: string) => (
    <label className="flex items-center gap-1.5">
      <span className="text-slate-400">{label}</span>
      <input className={cn(field, "w-20 text-right tabular-nums", bad && "border-state-degraded")} inputMode="decimal" value={value} onChange={(e) => set(e.target.value)} data-testid={id} />
      <span className="text-slate-400">{UNIT}</span>
    </label>
  );
  return (
    <section className="border-t border-bg-3 px-2.5 pt-1.5 text-xs" data-testid="port-limit">
      <Sub>{t("ports.limit.title")}</Sub>
      <p className="mb-1.5 text-slate-400">{t("ports.limit.hint")}</p>
      {can ? (
        <form
          className="flex flex-wrap items-center gap-x-4 gap-y-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (a !== undefined && b !== undefined) save.mutate({ port, in_mbps: a, out_mbps: b });
          }}
        >
          {input(t("proto.infra.rx"), rx, setRx, a === undefined, "port-limit-in")}
          {input(t("proto.infra.tx"), tx, setTx, b === undefined, "port-limit-out")}
          <Button type="submit" size="sm" disabled={same || a === undefined || b === undefined || save.isPending} data-testid="port-limit-save">
            {t(same && d.limit ? "ports.limit.saved" : "ports.limit.save")}
          </Button>
          <ErrorText error={save.error} />
        </form>
      ) : (
        <p className="text-slate-200" data-testid="port-limit-view">
          {d.limit ? limitText(d.limit) : t("ports.limit.none")}
          <span className="ml-2 text-slate-400">{t("ports.limit.signIn")}</span>
        </p>
      )}
    </section>
  );
}

// useLimitText names the limits of a port: receiving 100 Mbps.
export function useLimitText() {
  const { t } = useTranslation();
  return (l: { in_mbps: number | null; out_mbps: number | null }): string =>
    [l.in_mbps !== null ? `${t("proto.infra.rx")} ${l.in_mbps} Mbps` : "", l.out_mbps !== null ? `${t("proto.infra.tx")} ${l.out_mbps} Mbps` : ""].filter(Boolean).join(" · ");
}
