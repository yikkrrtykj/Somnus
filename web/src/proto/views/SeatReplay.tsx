import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { Button } from "@/components/ui/button";
import { serverNow } from "@/lib/clock";
import { DOWN, STATE, UP } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { useHistory, windowOf } from "@/live/history";
import { dash } from "@/live/infra";
import { teamName } from "@/live/layouts";
import { deviceHref, portHref, shortNames, shortPort, usePortSeries } from "@/live/ports";
import { AROUND, counted, useSeatReplay, type Bad, type Finding, type Hop, type PingFigures, type PortFigures, type ReplayPort, type SeatDevice, type SeatReplay } from "@/live/seatReplay";
import { logTone } from "@/live/syslog";
import { Chart } from "../Chart";
import { fmtBps, fmtMs, fmtStampDateTime, fmtTime, localInput } from "../format";
import { field, Pairs, Sub } from "../parts";
import { PingChart } from "../PingChart";
import { useSpeed } from "../PortGrid";
import { setParam, TimeProvider, useHashRoute } from "../time";
import { Panel } from "../ui";
import { DataState } from "./Bigscreen";
import { tone, useWords } from "./Incidents";

// Somebody complains that a seat lagged at 14:20: choose the seat and the
// time, and see the device that was there and everything on its way out as it
// was then. The server puts it together (internal/app/seatreplay.go).

const DAYS = 7;
const text: Record<Bad, string> = { "": "text-slate-100", degraded: "font-semibold text-state-degraded", critical: "font-semibold text-state-critical" };
const worst = (l: Bad[]): Bad => (l.includes("critical") ? "critical" : l.includes("degraded") ? "degraded" : "");
const unix = (s: string) => Math.floor(Date.parse(s) / 1000);
const pct = (v: number) => `${v > 0 && v < 0.1 ? (v * 100).toFixed(1) : Math.round(v * 100)}%`;

export function SeatReplayView({ ws, teams, seats }: { ws?: string; teams: number[]; seats: number }) {
  const { t } = useTranslation();
  const { params } = useHashRoute();
  const now = Math.floor(serverNow() / 1000);
  const team = Number(params.get("team") ?? 0) || (teams[0] ?? 1);
  const seat = Math.min(Number(params.get("seat") ?? 0) || 1, seats);
  const at = Number(params.get("at") ?? 0);
  const read = useSeatReplay(ws, team, seat, at);
  const go = (s: number) => setParam("at", String(Math.min(Math.floor(s), Math.floor(serverNow() / 1000))));
  return (
    <div className="grid grid-cols-1 gap-3" data-testid="seat-replay">
      <Ask key={at} at={at || Math.floor(now / 60) * 60} onGo={go}>
        <label className="flex items-center gap-1">
          {t("proto.diag.team")}
          <select className={cn(field, "h-8")} value={team} onChange={(e) => setParam("team", e.target.value)} data-testid="replay-team">
            {teams.map((n) => (
              <option key={n} value={n}>
                {teamName(n)}
              </option>
            ))}
          </select>
        </label>
        <label className="flex items-center gap-1">
          {t("proto.diag.seat")}
          <select className={cn(field, "h-8")} value={seat} onChange={(e) => setParam("seat", e.target.value)} data-testid="replay-seat">
            {Array.from({ length: seats }, (_, i) => i + 1).map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </label>
      </Ask>
      <ErrorText error={read.error} />
      {!at ? <p className="px-2 text-sm text-slate-400">{t("replay.start")}</p> : read.data ? <Replay ws={ws} r={read.data} onGo={go} /> : read.isLoading ? <DataState status="loading" testId="replay-state" /> : null}
    </div>
  );
}

function Ask({ at, onGo, children }: { at: number; onGo: (s: number) => void; children: ReactNode }) {
  const { t } = useTranslation();
  const [value, setValue] = useState(localInput(at));
  const asked = Math.floor(new Date(value).getTime() / 1000);
  const now = serverNow() / 1000;
  return (
    <form
      className="flex flex-wrap items-center gap-2 px-1 text-xs text-slate-400"
      onSubmit={(e) => {
        e.preventDefault();
        if (Number.isFinite(asked)) onGo(asked);
      }}
    >
      {children}
      <label className="flex items-center gap-1">
        {t("incidents.col.time")}
        <input type="datetime-local" step={1} className={cn(field, "h-8")} value={value} min={localInput(now - DAYS * 86400)} max={localInput(now)} onChange={(e) => setValue(e.target.value)} data-testid="replay-at" />
      </label>
      <Button type="submit" data-testid="replay-go">
        {t("incidents.open")}
      </Button>
      <Button variant="outline" onClick={() => onGo(at - 60)} aria-label={t("replay.earlier")} data-testid="replay-earlier">
        <ChevronLeft className="h-3.5 w-3.5" aria-hidden />
        {t("replay.minute")}
      </Button>
      <Button variant="outline" onClick={() => onGo(at + 60)} disabled={at + 60 > now} aria-label={t("replay.later")} data-testid="replay-later">
        {t("replay.minute")}
        <ChevronRight className="h-3.5 w-3.5" aria-hidden />
      </Button>
    </form>
  );
}

// What the chart shows: the latency of a hop, or a port.
type Chosen = { ping: Hop } | { port: ReplayPort; name: string };

function Replay({ ws, r, onGo }: { ws?: string; r: SeatReplay; onGo: (s: number) => void }) {
  const { t, i18n } = useTranslation();
  const [open, setOpen] = useState<string>();
  const at = unix(r.at);
  const rows = useMemo(() => rowsOf(r), [r]);
  const first = rows.find((x) => x.id === open) ?? rows.find((x) => x.chosen);
  return (
    <>
      <header className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-1">
        <h2 className="text-lg font-semibold tabular-nums text-slate-50" data-testid="replay-title">
          {teamName(r.team)} · {t("proto.screen.seat", { seat: r.seat })}
        </h2>
        <span className="text-lg tabular-nums text-slate-50">{fmtStampDateTime(r.at, i18n.language)}</span>
        <span className="text-xs text-slate-400">{t("replay.window", { from: fmtTime(unix(r.from), i18n.language), to: fmtTime(unix(r.to), i18n.language) })}</span>
      </header>
      <Findings r={r} onPick={(id) => setOpen(id)} rows={rows} />
      <div className="grid grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(0,1fr)_24rem]">
        <div className="min-w-0 space-y-3">
          <Way r={r} rows={rows} open={first?.id} onOpen={setOpen} />
          {first?.chosen ? (
            <TimeProvider locked>
              <Course key={first.id} ws={ws} row={first.chosen} at={at} window={[unix(r.from), unix(r.to)]} />
            </TimeProvider>
          ) : null}
          <Events r={r} />
        </div>
        <Device r={r} onGo={onGo} />
      </div>
    </>
  );
}

interface Row {
  id: string;
  hop: Hop;
  port?: ReplayPort;
  access?: boolean;
  chosen?: Chosen;
  bad: Bad;
}

// rowsOf is the way as the table has it: the device, its port, every switch
// with the ports that lead on, and what is behind the core.
function rowsOf(r: SeatReplay): Row[] {
  const out: Row[] = [];
  for (const h of r.hops) {
    out.push({ id: h.id, hop: h, chosen: h.ping ? { ping: h } : undefined, bad: worst(h.ping ? [...h.ping.bad_rtt, ...h.ping.bad_loss] : []) });
    const ports = h.kind === "player" ? (r.access ? [r.access] : []) : (h.ports ?? []);
    for (const p of ports) out.push({ id: `${h.id}|${p.port_id}`, hop: h, port: p, access: h.kind === "player", chosen: { port: p, name: h.name }, bad: worst(p.bad) });
  }
  return out;
}

function useHopName() {
  const { t } = useTranslation();
  return (h: Hop) => (h.kind === "player" ? t("replay.player") : dash(h.name));
}

function Findings({ r, rows, onPick }: { r: SeatReplay; rows: Row[]; onPick: (id: string) => void }) {
  const { t, i18n } = useTranslation();
  const name = useHopName();
  const clock = (s: string) => fmtTime(unix(s), i18n.language);
  const what = (f: Finding): string => {
    const v = f.value ?? 0;
    switch (f.kind) {
      case "lost":
        return t("replay.found.lost", { n: v });
      case "loss":
        return t("replay.found.loss", { value: pct(v) });
      case "slow":
        return t("replay.found.slow", { value: fmtMs(v) });
      case "errors":
      case "discards":
        return t(`replay.found.${f.kind}`, { n: v });
      case "speed":
        return t("replay.found.speed", { n: v });
      case "busy":
        return t("replay.found.busy", { value: pct(v) });
      case "port_down":
        return t("replay.found.port_down");
    }
  };
  const where = (f: Finding) => {
    const h = r.hops.find((x) => x.id === f.hop);
    const p = f.port ? shortPort(f.port) : "";
    return [f.hop === "" ? t("replay.access") : h ? name(h) : "", p].filter(Boolean).join(" ");
  };
  const row = (f: Finding) => rows.find((x) => (f.port ? x.port?.port === f.port && (f.hop === "" ? x.access : x.hop.id === f.hop) : x.id === f.hop));
  return (
    <section className="border-t border-bg-3 px-2.5 pt-2" data-testid="replay-findings" data-n={r.findings.length}>
      <Sub>{r.findings.length ? t("replay.findings", { n: r.findings.length }) : t("replay.nothing")}</Sub>
      <ul className="text-sm">
        {r.findings.map((f, i) => (
          <li key={i} className="border-t border-bg-3">
            <button type="button" className="grid w-full grid-cols-[10.5rem_minmax(0,1fr)] gap-x-4 py-1.5 text-left hover:bg-bg-2 max-md:grid-cols-1" onClick={() => onPick(row(f)?.id ?? "")} data-testid="replay-finding" data-kind={f.kind}>
              <span className="tabular-nums text-slate-400">{f.from === f.to ? clock(f.from) : `${clock(f.from)} → ${clock(f.to)}`}</span>
              <span>
                <span className="mr-3 text-slate-100">{where(f)}</span>
                <span className={text[f.bad]}>{what(f)}</span>
              </span>
            </button>
          </li>
        ))}
      </ul>
      {r.missing.length ? (
        <p className="border-t border-bg-3 py-1.5 text-xs text-state-degraded" data-testid="replay-missing">
          {r.missing.map((m) => t(`replay.missing.${m}` as "replay.missing.way")).join("；")}
        </p>
      ) : null}
    </section>
  );
}

function Way({ r, rows, open, onOpen }: { r: SeatReplay; rows: Row[]; open?: string; onOpen: (id: string) => void }) {
  const { t } = useTranslation();
  const name = useHopName();
  const speed = useSpeed();
  const every = (s: number) => t("replay.every", { n: s });
  const lines = r.hops.filter((h) => h.kind === "line").length;
  const col = "min-w-0 px-2 py-1.5 tabular-nums";
  const grid = "grid grid-cols-[minmax(0,1.5fr)_repeat(3,minmax(0,1fr))_4.5rem] max-md:grid-cols-3";
  return (
    <Panel title={t("replay.way")} extra={r.way === "now" ? <span className="text-state-degraded" data-testid="replay-way-now">{t("replay.wayNow")}</span> : null} testId="replay-way">
      <div className="text-sm" role="table">
        <div className={cn(grid, "text-xs text-slate-400")} role="row">
          <span className={cn(col, "max-md:hidden")} role="columnheader">{t("replay.col.where")}</span>
          {(["before", "at", "after"] as const).map((k) => (
            <span key={k} className={cn(col, k === "at" && "text-slate-100")} role="columnheader">
              {t(`replay.col.${k}`)}
            </span>
          ))}
          <span className={cn(col, "max-md:hidden")} role="columnheader">{t("replay.col.every")}</span>
        </div>
        {rows.map((x) => {
          const p = x.port;
          const active = x.id === open;
          return (
            <button
              key={x.id}
              type="button"
              role="row"
              disabled={!x.chosen}
              aria-pressed={active}
              onClick={() => onOpen(x.id)}
              className={cn(grid, "w-full items-center border-t border-bg-3 text-left", x.chosen && "hover:bg-bg-2", active && "bg-bg-2")}
              data-testid="replay-row"
              data-id={x.id}
              data-kind={p ? "port" : x.hop.kind}
              data-bad={x.bad}
            >
              <span className={cn(col, "flex items-center gap-2 max-md:col-span-3 max-md:pb-0")} role="rowheader">
                <span className={cn("h-2 w-2 shrink-0 rounded-full", p && "ml-3", x.bad === "critical" ? "bg-state-critical" : x.bad ? "bg-state-degraded" : p ? "bg-bg-3" : "bg-slate-500")} aria-hidden />
                <span className="min-w-0">
                  <span className={cn("block truncate", p ? "text-slate-300" : "font-semibold text-slate-100")}>
                    {p ? `${x.access ? `${t("replay.access")} ` : ""}${shortPort(p.port)}` : name(x.hop)}
                    {x.hop.active && !p ? <span className="ml-2 text-xs font-normal text-slate-400">{t("replay.active")}</span> : null}
                  </span>
                  <span className="block truncate text-xs text-slate-400">
                    {p
                      ? [p.peer ? `→ ${shortNames(`${p.peer} ${p.peer_port ?? ""}`).trim()}` : p.description, speed(p.speed_mbps ? p.speed_mbps * 1e6 : undefined)].filter(Boolean).join(" · ")
                      : x.hop.address ? dash(x.hop.address) : ""}
                  </span>
                </span>
              </span>
              {p ? <PortCells p={p} /> : <PingCells h={x.hop} />}
              <span className={cn(col, "text-xs text-slate-400 max-md:hidden")}>
                {p ? every(p.every_s) : x.hop.ping ? every(x.hop.ping.every_s) : ""}
                {!p && x.hop.rate ? <span className="block">{every(x.hop.rate.every_s)}</span> : null}
              </span>
            </button>
          );
        })}
      </div>
      <ul className="mt-2 space-y-0.5 text-xs text-slate-400">
        <li>{t("replay.note.ping")}</li>
        {lines > 1 ? <li data-testid="replay-lines-note">{t("replay.note.lines")}</li> : null}
      </ul>
    </Panel>
  );
}

const cell = "min-w-0 px-2 py-1.5 tabular-nums";

function PingCells({ h }: { h: Hop }) {
  const { t } = useTranslation();
  const none = (
    <span className={cn(cell, "col-span-3 text-xs text-slate-400")} role="cell">
      {t(`replay.reason.${h.reason ?? "no_data"}`)}
    </span>
  );
  if (!h.ping && !h.rate) return none;
  const one = (f: PingFigures | null | undefined) => (!f || !f.probes ? "—" : f.rtt_ms === null ? t("replay.noAnswer") : fmtMs(f.rtt_ms));
  return (
    <>
      {([0, 1, 2] as const).map((i) => {
        const f = h.ping?.periods[i];
        const rate = h.rate?.periods[i];
        return (
          <span key={i} className={cell} role="cell">
            <span className="block">
              <span className={text[f?.probes && f.rtt_ms === null ? "critical" : (h.ping?.bad_rtt[i] ?? "")]}>{one(f)}</span>
              {f?.probes && f.loss !== null && f.rtt_ms !== null ? <span className={cn("ml-2 whitespace-nowrap text-xs max-md:ml-0 max-md:block", h.ping?.bad_loss[i] ? text[h.ping.bad_loss[i]] : "text-slate-400")}>{t("replay.loss", { value: pct(f.loss) })}</span> : null}
            </span>
            {h.rate ? <Rate v={rate ?? null} /> : null}
          </span>
        );
      })}
    </>
  );
}

// Rate: a line as people say it, down and up; a port in the switch's own
// words, what it receives and what it sends.
function Rate({ v, port }: { v: { in_bps: number | null; out_bps: number | null } | null; port?: boolean }) {
  const { t } = useTranslation();
  const way = (k: "in" | "out", color: string, bps: number | null | undefined) => (
    <span className="whitespace-nowrap">
      <span style={{ color }}>{port ? t(`replay.${k}`) : k === "in" ? "↓" : "↑"}</span>
      <span className="ml-1">{fmtBps(bps)}</span>
    </span>
  );
  return (
    <span className="flex flex-wrap gap-x-2 text-xs text-slate-300">
      {way("in", DOWN, v?.in_bps)}
      {way("out", UP, v?.out_bps)}
    </span>
  );
}

function PortCells({ p }: { p: ReplayPort }) {
  const { t } = useTranslation();
  const counts = (f: PortFigures) => [f.errors ? t("replay.found.errors", { n: f.errors }) : "", f.discards ? t("replay.found.discards", { n: f.discards }) : ""].filter(Boolean).join(" · ");
  return (
    <>
      {([0, 1, 2] as const).map((i) => {
        const f = p.periods[i];
        return (
          <span key={i} className={cell} role="cell">
            {!f ? (
              "—"
            ) : f.up === false && !f.in_bps && !f.out_bps ? (
              <span className={text[p.bad[i]]}>{t("replay.found.port_down")}</span>
            ) : (
              <>
                <Rate v={f} port />
                <span className={cn("block text-xs", p.bad[i] ? text[p.bad[i]] : "text-slate-400")}>{[f.up === false ? t("replay.wasDown") : "", counts(f)].filter(Boolean).join(" · ") || (f.errors === null ? "" : t("replay.clean"))}</span>
              </>
            )}
          </span>
        );
      })}
    </>
  );
}

function Course({ ws, row, at, window }: { ws?: string; row: Chosen; at: number; window: [number, number] }) {
  return "ping" in row ? <PingCourse ws={ws} hop={row.ping} at={at} window={window} /> : <PortCourse ws={ws} port={row.port} name={row.name} at={at} window={window} />;
}

const moment = (at: number): [number, number] => [at - 30, at + 30];

function PingCourse({ ws, hop, at, window }: { ws?: string; hop: Hop; at: number; window: [number, number] }) {
  const { t } = useTranslation();
  const name = useHopName();
  const key = hop.ping?.key ?? "";
  const hist = useHistory(ws, key ? [key] : [], window[0], window[1], false);
  const mark = useMemo(() => moment(at), [at]);
  const course = useMemo(() => counted(hist.data?.series[0], hop.ping?.off), [hist.data, hop.ping?.off]);
  return (
    <Panel title={<>{name(hop)} <span className="text-xs font-normal text-slate-400">{t("replay.pingCourse")}</span></>} testId="replay-course">
      <ErrorText error={hist.error} />
      {!key ? (
        <p className="text-sm text-slate-400" data-testid="replay-course-private">{t("replay.logsPrivate")}</p>
      ) : hist.data ? <PingChart testId="replay-chart" height={220} yFloor={hop.kind === "player" ? 50 : 10} hist={course} window={windowOf(hist.data)} moment={mark} /> : hist.isLoading ? <DataState status="loading" testId="replay-course-state" /> : null}
    </Panel>
  );
}

function PortCourse({ ws, port, name, at, window }: { ws?: string; port: ReplayPort; name: string; at: number; window: [number, number] }) {
  const { t } = useTranslation();
  const series = usePortSeries(ws, port.device_id, port.port_id, window);
  const mark = useMemo(() => moment(at), [at]);
  const s = series.data;
  return (
    <Panel
      title={<>{[name, shortPort(port.port)].filter(Boolean).join(" ")} <span className="text-xs font-normal text-slate-400">{t("replay.portCourse")}</span></>}
      extra={<a className="text-sky-300 hover:underline" href={portHref(port.port_id)}>{t("replay.openPort")}</a>}
      testId="replay-course"
    >
      <ErrorText error={series.error} />
      {s ? (
        <div className="space-y-2">
          <Chart testId="replay-chart" t={s.t} range={[s.from, s.to]} unit="bps" height={150} offAt={s.off} moment={mark} series={[{ label: t("proto.infra.rx"), color: DOWN, values: s.in, peak: s.inPeak }, { label: t("proto.infra.tx"), color: UP, values: s.out, peak: s.outPeak }]} />
          <Chart t={s.t} range={[s.from, s.to]} unit="count" height={110} offAt={s.off} moment={mark} series={[{ label: t("proto.topo.errors"), color: STATE.critical, values: s.errors, bars: true }, { label: t("proto.topo.discards"), color: STATE.degraded, values: s.discards, bars: true }]} />
        </div>
      ) : series.isLoading ? <DataState status="loading" testId="replay-course-state" /> : null}
    </Panel>
  );
}

function Device({ r, onGo }: { r: SeatReplay; onGo: (s: number) => void }) {
  const { t, i18n } = useTranslation();
  const stamp = (s: string) => fmtStampDateTime(s, i18n.language);
  const clock = (s: string) => fmtTime(unix(s), i18n.language).slice(0, 5);
  const d = r.device;
  const inside = (x: SeatDevice) => !!d && x.ip === d.ip && x.from === d.from;
  return (
    <div className="min-w-0 space-y-3 max-xl:order-first">
      <section className="border-t border-bg-3 px-2.5 pt-1.5" data-testid="replay-device" data-ip={d?.ip ?? ""}>
        <Sub>{t("replay.device")}</Sub>
        {d ? (
          <Pairs
            rows={[
              { k: "IP", v: dash(d.ip) },
              ...(d.mac && dash(d.mac) !== "—" ? [{ k: "MAC", v: d.mac }] : []),
              { k: t("replay.link"), v: t(`replay.network.${d.network}`) },
              { k: t("replay.since"), v: stamp(d.from) },
              { k: t("replay.until"), v: d.to ? stamp(d.to) : t("replay.still") },
            ]}
          />
        ) : (
          <p className="border-t border-bg-3 py-2 text-sm text-state-degraded" data-testid="replay-empty-seat">
            {t("replay.emptySeat")}
          </p>
        )}
      </section>
      <section className="border-t border-bg-3 px-2.5 pt-1.5" data-testid="replay-devices">
        <Sub note={t("replay.pick")}>{t("replay.devices")}</Sub>
        {r.devices.length ? (
          <ul className="max-h-80 overflow-y-auto text-sm">
            {r.devices.map((x) => (
              <li key={`${x.ip}${x.from}${x.network}`} className="border-t border-bg-3">
                <button type="button" className={cn("flex w-full justify-between gap-3 py-1.5 text-left tabular-nums hover:bg-bg-2", inside(x) ? "font-semibold text-slate-50" : "text-slate-300")} onClick={() => onGo(unix(x.from) + 60)} data-testid="replay-other">
                  <span>{`${clock(x.from)} → ${x.to ? clock(x.to) : t("replay.still")}`}</span>
                  <span>{dash(x.ip)}{x.network === "wireless" ? ` ${t("replay.network.wireless")}` : ""}</span>
                </button>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-xs text-slate-400">{t("alerts.none")}</p>
        )}
      </section>
    </div>
  );
}

function Events({ r }: { r: SeatReplay }) {
  const { t, i18n } = useTranslation();
  const words = useWords();
  const near = (s: string) => Math.abs(unix(s) - unix(r.at)) <= 30;
  const names = useMemo(() => new Map(r.hops.flatMap((h) => (h.address ? [[h.address, h.name] as const] : []))), [r]);
  return (
    <>
      <Panel title={t("replay.events")} extra={t("replay.around", { n: AROUND / 60 })} testId="replay-events">
        {r.events.length ? (
          <ul className="text-sm">
            {r.events.map((e, i) => (
              <li key={i} className={cn("grid grid-cols-[6rem_8rem_minmax(0,1fr)] gap-x-3 border-t border-bg-3 py-1.5 max-md:grid-cols-[5rem_minmax(0,1fr)]", near(e.at) && "bg-bg-2")} data-testid="replay-event" data-kind={e.kind}>
                <span className="tabular-nums text-slate-300">{fmtTime(unix(e.at), i18n.language)}</span>
                <span className={tone(e)}>{words.kind(e.kind)}</span>
                <span className="min-w-0 truncate text-slate-100 max-md:col-start-2" title={words.about(e)}>
                  {e.port_id ? <a className="hover:underline" href={portHref(e.port_id)}>{shortNames(dash(e.subject))}</a> : e.device_id ? <a className="hover:underline" href={deviceHref(e.device_id)}>{shortNames(dash(e.subject))}</a> : shortNames(dash(e.subject))}
                  <span className="ml-3 text-slate-400">{words.about(e)}</span>
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-slate-400">{t("alerts.none")}</p>
        )}
      </Panel>
      <Panel title={t("replay.logs")} extra={<a className="text-sky-300 hover:underline" href={`#/diag?tool=logs&at=${unix(r.at)}`} data-testid="replay-open-logs">{t("replay.openLogs")}</a>} testId="replay-logs">
        {r.logs === null ? (
          <p className="text-sm text-slate-400">{t("replay.logsPrivate")}</p>
        ) : r.logs.length ? (
          <ul className="max-h-96 overflow-y-auto text-xs">
            {r.logs.map((l) => (
              <li key={l.id} className={cn("grid grid-cols-[6rem_8rem_minmax(0,1fr)] gap-x-3 border-t border-bg-3 py-1 max-md:grid-cols-[5rem_minmax(0,1fr)]", near(l.received_at) && "bg-bg-2")} data-testid="replay-log">
                <span className="tabular-nums text-slate-300">{fmtTime(unix(l.received_at), i18n.language)}</span>
                <span className="truncate text-slate-300">{names.get(l.source) ?? l.source}</span>
                <span className={cn("break-all font-mono max-md:col-span-2", logTone(l))}>{l.text}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-slate-400">{t("alerts.none")}</p>
        )}
        {r.logs_more ? <p className="mt-1 text-xs text-state-degraded">{t("replay.logsMore", { n: r.logs?.length ?? 0 })}</p> : null}
      </Panel>
    </>
  );
}

