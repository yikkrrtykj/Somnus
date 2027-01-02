import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowLeft, Info } from "lucide-react";
import { PingChart } from "../PingChart";
import { fmtDuration, fmtMs, fmtPct, fmtTime } from "../format";
import { setParam, useHashRoute, useTime } from "../time";
import { Panel } from "../ui";
import { ApiError } from "@/lib/api";
import { cn } from "@/lib/utils";
import { findLayout, teamName, withTeamSize } from "@/live/layouts";
import { domainView, useLive, useNow } from "@/live/live";
import type { PingView as PingBody } from "@/live/infra";
import { pingCSVHref } from "@/live/wanHistory";
import { isAddress } from "@/pages/devices";
import { flatten, outages as findOutages, useHistory, windowOf } from "@/live/history";
import { doubleSeats, slowSeats, type PlayersView } from "@/live/players";
import { useStage } from "@/live/tournament";
import { useSignedIn } from "@/lib/session";
import { SignIn } from "@/pages/Login";
import { DataState } from "./Bigscreen";
import { AlertsTool } from "./Incidents";
import { DHCPPanel, IPerfPanel } from "./DiagTools";
import { WirelessPage } from "./WirelessDevices";
import { InfraView } from "./Infra";
import { LogsPanel } from "./Logs";
import { PortHistory } from "./PortHistory";
import { RoutePanel } from "./RouteCompare";
import { SeatReplayView } from "./SeatReplay";
import { replayHref } from "@/live/seatReplay";
import type { TopoPublished } from "@/live/topology";
import { SwitchCheckPanel } from "./SwitchCheck";

// Diagnostics: the latency query (team / seat → latency and disconnections
// over the global range) on the real Ping history of the seat's deciding
// target (B3-3: raw probes up to 1 h, buckets beyond, real timestamps;
// unattributed ranges are not data), the DHCP pool view and iPerf3 on
// their Go runtimes (D-F01; never simulated).

export function DiagnosticsView({ ws, seatOnly }: { ws?: string; seatOnly?: boolean }) {
  const { t, i18n } = useTranslation();
  const time = useTime();
  const now = useNow();
  const signedIn = useSignedIn();
  // team / seat come from the URL so a tournament seat links straight here
  // and the view can be shared.
  const { params } = useHashRoute();
  const stage = useStage(ws);
  const live = useLive(ws);
  const players = domainView<PlayersView>(live, "players", now);
  const base = findLayout(stage.data?.stage_layout ?? players.body?.layout.id);
  const layout = base ? withTeamSize(base, stage.data?.team_size ?? players.body?.layout.team_size) : null;
  const teams = layout ? [...layout.groups.flat()].sort((a, b) => a - b) : [];
  const team = Number(params.get("team") ?? 0) || (teams[0] ?? 1);
  const seat = Math.min(Number(params.get("seat") ?? 0) || 1, layout?.teamSize ?? 5);
  const pick = (what: "team" | "seat", n: number) => {
    setParam("ip", undefined);
    setParam(what, String(n));
  };
  const setTeam = (n: number) => pick("team", n);
  const setSeat = (n: number) => pick("seat", n);
  // An address instead of a seat: any device that is pinged, or a
  // player's address that was pinged in the chosen time.
  const ip = isAddress(params.get("ip") ?? "") ? (params.get("ip") as string) : "";
  const pings = domainView<PingBody>(live, "ping", now);
  const byIP = ip ? (pings.body?.targets ?? []).filter((p) => p.address === ip).sort((a, b) => (b.team ?? 0) - (a.team ?? 0))[0] : undefined;
  // Only on current data: an old reading says nothing about the cable now.
  const slow = players.status === "valid" ? slowSeats(players.body) : [];
  const double = players.status === "valid" ? doubleSeats(players.body) : [];
  const ps = players.body?.teams.find((x) => x.team === team)?.seats.find((x) => x.seat === seat);
  const seatEntry = ps?.entries.find((e) => e.status === ps.status && e.ping_key) ?? ps?.entries.find((e) => e.ping_key);
  const entry = ip ? { address: ip, ping_key: byIP?.key ?? `player-ping|${ip}` } : seatEntry;
  const key = entry?.ping_key;
  const hist = useHistory(ws, key ? [key] : [], time.from, time.to, time.range.mode === "live");
  const series = hist.data?.series[0];
  const flat = useMemo(() => flatten(series), [series]);
  const outs = useMemo(() => findOutages(flat).slice(-20), [flat]);
  // Statistics are per binding segment (a P95 cannot be merged); with
  // several segments (the seat was rebound in the range) the latest one is
  // shown, labelled with its start.
  const segs = series?.segments ?? [];
  const lastSeg = segs[segs.length - 1];
  const stats = lastSeg?.stats;
  const sel = "h-7 rounded border border-bg-3 bg-bg-1 px-1 text-xs text-slate-200";
  const histStatus = hist.data ? "valid" : hist.isLoading ? "loading" : hist.error ? "error" : "loading";

  let body: React.ReactNode;
  if (!ip && players.status !== "valid" && players.status !== "stale") body = <DataState status={players.status} testId="diag-state" />;
  else if (ip && hist.error instanceof ApiError && hist.error.status === 404)
    body = (
      <DataState status="unconfigured" testId="diag-state">
        <span className="text-xs">{t("live.diag.noIP", { ip })}</span>
      </DataState>
    );
  else if (!key || (!ip && !ps))
    body = (
      <DataState status="unconfigured" testId="diag-state">
        <span className="text-xs">{t("live.diag.noTarget")}</span>
      </DataState>
    );
  else if (histStatus !== "valid") body = <DataState status={histStatus} testId="diag-state" />;
  else
    body = (
      <>
        <p className="mb-1 flex flex-wrap gap-x-3 text-xs text-slate-400">
          <span>
            {!ip ? `${teamName(team)} · ${t("proto.screen.seat", { seat })}` : byIP ? (byIP.team ? `${teamName(byIP.team)} · ${t("proto.screen.seat", { seat: byIP.seat ?? 0 })}` : byIP.name) : t("live.diag.gone")}
          </span>
          {entry?.address && isAddress(entry.address) ? <span data-testid="diag-address">{t("proto.diag.address", { ip: entry.address })}</span> : null}
          {lastSeg ? (
            <span data-testid="diag-resolution" data-mode={lastSeg.mode}>
              {lastSeg.mode === "raw" ? t("live.diag.raw") : t("live.diag.perBucket", { time: (lastSeg.step_seconds ?? 60) < 60 ? t("ports.seconds", { n: lastSeg.step_seconds ?? 60 }) : fmtDuration(lastSeg.step_seconds, i18n.language) })}
            </span>
          ) : null}
          {stats ? (
            <span data-testid="diag-stats" data-segments={segs.length}>
              {segs.length > 1 && lastSeg ? `${t("live.diag.statsSince", { time: fmtTime(Math.floor(Date.parse(lastSeg.from) / 1000), i18n.language) })} ` : ""}
              {t("live.diag.stats", { loss: fmtPct(stats.loss === null ? null : stats.loss * 100, 1), avg: fmtMs(stats.rtt_avg_ms), p95: fmtMs(stats.rtt_p95_ms), max: fmtMs(stats.rtt_max_ms) })}
            </span>
          ) : null}
        </p>
        {series?.unattributed?.length ? (
          // UX-16: a short neutral note; the explanation is on hover.
          <p className="mb-1 inline-flex items-center gap-1 text-xs text-slate-400" data-testid="diag-unattributed" title={t("live.diag.unattributedDetail")}>
            <Info className="h-3.5 w-3.5 shrink-0" aria-hidden />
            {t("live.diag.unattributed", { n: series.unattributed.length })}
          </p>
        ) : null}
        <div className="grid grid-cols-1 gap-3 xl:grid-cols-[minmax(0,1fr)_20rem]">
        <div className="min-w-0">
        <PingChart testId="diag-chart" height={300} yFloor={50} hist={series} window={windowOf(hist.data)} />
        </div>
        <div className="min-w-0">
        {stats ? (
          <dl className="mb-2 grid grid-cols-4 gap-2 text-xs tabular-nums" data-testid="diag-stat-grid">
            {(
              [
                ["avg", fmtMs(stats.rtt_avg_ms)],
                ["p95", fmtMs(stats.rtt_p95_ms)],
                ["max", fmtMs(stats.rtt_max_ms)],
                ["loss", fmtPct(stats.loss === null ? null : stats.loss * 100, 1)],
              ] as [string, string][]
            ).map(([k, v]) => (
              <div key={k}>
                <dt className="text-xs text-slate-400">{t(`proto.ping.${k}` as "proto.ping.avg")}</dt>
                <dd className="text-sm font-semibold text-slate-100">{v}</dd>
              </div>
            ))}
          </dl>
        ) : null}
        <h3 className="text-xs font-semibold text-slate-300">{t("proto.diag.outages")}</h3>
        {outs.length ? (
          <ul className="mt-1 space-y-0.5 text-xs tabular-nums text-slate-300" data-testid="diag-outages">
            {outs.map((o) => (
              <li key={o.from}>
                {fmtTime(o.from, i18n.language)} → {fmtTime(o.to, i18n.language)} · {t("live.diag.lostProbes", { n: o.n })}
              </li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 text-xs text-slate-400" data-testid="diag-no-outages">
            {t("proto.diag.noOutages")}
          </p>
        )}
        </div>
        </div>
      </>
    );

  // seatOnly: opened from the big screen, the seats and nothing else.
  const tool = seatOnly ? "latency" : (TOOLS as readonly string[]).includes(params.get("tool") ?? "") ? (params.get("tool") as Tool) : "latency";
  return (
    <div className="grid grid-cols-1 gap-2" data-testid="view-diagnostics" data-tool={tool}>
      {!seatOnly && tool === "latency" && params.get("from") === "event" ? (
        <a className="inline-flex h-10 items-center gap-1.5 justify-self-start rounded border border-bg-3 px-3 text-sm text-slate-100 hover:bg-bg-2" href="#/event" data-testid="diag-back">
          <ArrowLeft className="h-4 w-4" aria-hidden />
          {t("proto.screen.back")}
        </a>
      ) : null}
      {/* O8: one tool per tab, each with the whole work area. */}
      {seatOnly ? null : <nav className="flex flex-wrap items-center gap-1 border-b border-bg-3" role="tablist" aria-label={t("proto.diag.tools")}>
        {TOOLS.map((x) => (
          <button
            key={x}
            type="button"
            role="tab"
            aria-selected={tool === x}
            className={cn("-mb-px h-8 border-b-2 px-3 text-xs", tool === x ? "border-sky-400 text-slate-100" : "border-transparent text-slate-400 hover:text-slate-200")}
            onClick={() => setParam("tool", x === "latency" ? undefined : x)}
            data-testid={`diag-tab-${x}`}
          >
            {t(`proto.diag.tab.${x}` as "proto.diag.tab.latency")}
          </button>
        ))}
      </nav>}
      {!seatOnly && tool === "latency" && double.length ? (
        <section className="px-2 text-xs" data-testid="diag-double-seats" data-n={double.length}>
          <h2 className="text-sm font-semibold text-state-degraded">{t("proto.diag.double.title", { n: double.length })}</h2>
          <p className="text-slate-400">{t("proto.diag.double.hint")}</p>
          <ul className="mt-1 flex flex-wrap gap-x-4 gap-y-1 tabular-nums">
            {double.map((s) => (
              <li key={`${s.team}-${s.seat}`} className="text-slate-200" data-testid={`diag-double-${s.team}-${s.seat}`}>
                {teamName(s.team)} · {t("proto.screen.seat", { seat: s.seat })} · {t("proto.diag.double.at", { device: s.device ?? "—", other: s.other })}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      {!seatOnly && tool === "latency" && slow.length ? (
        <section className="px-2 text-xs" data-testid="diag-slow-ports" data-n={slow.length}>
          <h2 className="text-sm font-semibold text-state-degraded">{t("proto.diag.slow.title", { n: slow.length })}</h2>
          <p className="text-slate-400">{t("proto.diag.slow.hint")}</p>
          <ul className="mt-1 flex flex-wrap gap-x-4 gap-y-1 tabular-nums">
            {slow.map((s) => (
              <li key={`${s.team}-${s.seat}`}>
                <button
                  type="button"
                  className="text-slate-200 hover:underline"
                  title={s.device}
                  onClick={() => {
                    setTeam(s.team);
                    setSeat(s.seat);
                  }}
                  data-testid={`diag-slow-${s.team}-${s.seat}`}
                >
                  {teamName(s.team)} · {t("proto.screen.seat", { seat: s.seat })} · {s.half ? t("proto.diag.slow.half") : t("proto.diag.slow.mbps", { n: s.mbps ?? "" })}
                </button>
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      {tool === "latency" ? (
        <Panel
          testId="diag-latency"
          title={t("proto.diag.latency")}
          extra={
            <>
              {!seatOnly && ws && key && hist.data ? (
                <a className="rounded border border-bg-3 px-1.5 py-0.5 text-slate-300 hover:bg-bg-2" href={pingCSVHref(ws, [key], time.range, time.now)} download data-testid="diag-export-csv">
                  {t("proto.ping.exportCsv")}
                </a>
              ) : null}
              {seatOnly ? null : <AddressBox key={ip} ip={ip} />}
              <label className="flex items-center gap-1">
                {t("proto.diag.team")}
                <select className={sel} value={ip ? "" : team} onChange={(e) => setTeam(Number(e.target.value))} data-testid="diag-team">
                  {ip ? <option value="">—</option> : null}
                  {teams.map((n) => (
                    <option key={n} value={n}>
                      {teamName(n)}
                    </option>
                  ))}
                </select>
              </label>
              <label className="flex items-center gap-1">
                {t("proto.diag.seat")}
                <select className={sel} value={ip ? "" : seat} onChange={(e) => setSeat(Number(e.target.value))} data-testid="diag-seat">
                  {ip ? <option value="">—</option> : null}
                  {Array.from({ length: layout?.teamSize ?? 5 }, (_, i) => i + 1).map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </select>
              </label>
              {!ip ? (
                <a className="text-sky-300 hover:underline" href={replayHref(team, seat)} data-testid="diag-replay">
                  {t("proto.diag.tab.replay")}
                </a>
              ) : null}
            </>
          }
        >
          {body}
        </Panel>
      ) : tool === "replay" ? (
        <SeatReplayView ws={ws} teams={teams} seats={layout?.teamSize ?? 5} />
      ) : tool === "port" ? (
        <PortHistory ws={ws} />
      ) : tool === "infra" ? (
        <InfraView ws={ws} />
      ) : tool === "wifi" ? (
        <WirelessPage ws={ws} />
      ) : PRIVATE.has(tool) && signedIn === false ? (
        <SignIn />
      ) : tool === "dhcp" ? (
        <DHCPPanel ws={ws} />
      ) : tool === "iperf" ? (
        <IPerfPanel ws={ws} />
      ) : tool === "route" ? (
        <RoutePanel ws={ws} />
      ) : tool === "logs" ? (
        <LogsPanel ws={ws} />
      ) : tool === "check" ? (
        <SwitchCheckPanel topo={domainView<TopoPublished>(live, "topology", now).body ?? undefined} />
      ) : (
        <AlertsTool ws={ws} />
      )}
    </div>
  );
}

// AddressBox looks an IP up: Enter, or leaving it with a whole address.
function AddressBox({ ip }: { ip: string }) {
  const { t } = useTranslation();
  const [value, setValue] = useState(ip);
  const v = value.trim();
  const look = () => {
    if (v !== ip && (!v || isAddress(v))) setParam("ip", v || undefined);
  };
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        look();
      }}
    >
      <input
        className={cn("h-7 w-32 rounded border bg-bg-0 px-2 text-xs tabular-nums text-slate-100", v && !isAddress(v) ? "border-state-degraded" : "border-bg-3")}
        value={value}
        placeholder={t("live.diag.byIP")}
        aria-label={t("live.diag.byIP")}
        spellCheck={false}
        onChange={(e) => setValue(e.target.value)}
        onBlur={look}
        data-testid="diag-ip"
      />
    </form>
  );
}

const TOOLS = ["latency", "replay", "port", "infra", "wifi", "dhcp", "route", "iperf", "logs", "alerts", "check"] as const;
type Tool = (typeof TOOLS)[number];
// Who holds which address, tests that load the network, the routers on the
// way out, and the devices' own logs need an account.
const PRIVATE: ReadonlySet<Tool> = new Set(["dhcp", "route", "iperf", "logs"]);
