import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { ErrorText } from "@/components/ErrorText";
import { ACCENT, DOWN, UP } from "@/lib/palette";
import { inLanguage, languageAsked } from "@/lib/screen";
import { useSignedIn } from "@/lib/session";
import { cn } from "@/lib/utils";
import { useAlertHistory, type AlertCategory } from "@/live/alerts";
import { flatten, useHistory, windowOf } from "@/live/history";
import { dash, okValue, pingState, type ResValue } from "@/live/infra";
import { deviceHref, portHref, shortNames, shortPort, useDevicePorts, usePortSeries, useSwitchLoad, windowFor, type DevicePort, type Hardware, type HardwarePart, type LoadOf } from "@/live/ports";
import { useSyslog } from "@/live/syslog";
import { naturalCompare } from "@/live/topoLayout";
import { useInspector } from "@/live/topology";
import { statusOf } from "@/live/tournament";
import { Chart } from "../Chart";
import { PingChart } from "../PingChart";
import { useEnum } from "../enum";
import { fmtBps, fmtDuration, fmtMs, fmtPct, fmtStampDateTime } from "../format";
import { Bar, field, Sub, usePoE, useWho } from "../parts";
import { PortGrid, useSpeed } from "../PortGrid";
import { useHashRoute, useTime } from "../time";
import { Panel, StatePill } from "../ui";
import { DataState } from "./Bigscreen";
import { EventState } from "./PortHistory";

// One switch on one page: how it answers, its CPU, memory and way to the
// core, every port with who is on it and what it counted, and what
// happened to it in the chosen time.

export function DeviceView({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const en = useEnum();
  const { params } = useHashRoute();
  const id = params.get("id") ?? undefined;
  const time = useTime();
  const window = windowFor(time.range, time.now);
  const inspected = useInspector(ws, id);
  const d = inspected.data;
  const ports = useDevicePorts(ws, id, window);
  const p = ports.data;
  if (!d)
    return (
      <div data-testid="view-device">
        <DataState status={!id ? "unavailable" : statusOf(inspected)} testId="device-state" />
      </div>
    );
  const r = d.infra?.resources;
  const ha = d.infra?.ha_role;
  const role = ha === "master" || ha === "backup" ? t(`device.role.${ha}`) : "";
  const up = okValue(r?.uptime_seconds);
  const uplink = p?.ports.filter((x) => x.uplink).sort((a, b) => Number(b.kind === "lag") - Number(a.kind === "lag") || (b.speed_mbps ?? 0) - (a.speed_mbps ?? 0))[0];
  const lines = new Map((d.infra?.wan_lines ?? []).flatMap((l): [string, string][] => (l.port_id ? [[l.port_id, l.name]] : [])));
  return (
    <div className="grid gap-3" data-testid="view-device" data-device={d.node.id}>
      <header className="flex flex-wrap items-baseline gap-x-4 gap-y-1 px-2.5 pt-1">
        <h1 className="text-2xl font-semibold text-slate-50" data-testid="device-name">
          {d.node.name || d.node.id}
        </h1>
        {role ? (
          <span className="text-sm font-semibold text-slate-100" data-testid="device-role" data-role={d.infra?.ha_role}>
            {role}
          </span>
        ) : null}
        <StatePill state={pingState(d.node.status)} device />
        <span className="text-sm tabular-nums text-slate-400" data-testid="device-facts">
          {[
            en("kind", d.node.kind),
            (d.management_addresses ?? []).map(dash).filter((x) => x !== "—").join(", "),
            d.components?.find((c) => c.model)?.model ?? "",
            d.serial && dash(d.serial) !== "—" ? `${t("proto.topo.serial")} ${d.serial}` : "",
            up === null ? "" : `${t("proto.topo.uptime")} ${fmtDuration(up, i18n.language)}`,
          ]
            .filter(Boolean)
            .join(" · ")}
        </span>
        {uplink ? (
          <span className="text-sm text-slate-400">
            {t("device.uplink")}{" "}
            <a className="text-slate-200 hover:underline" href={deviceHref(uplink.peer_id ?? "")}>
              {uplink.peer}
            </a>
            {uplink.peer_port ? ` ${shortPort(uplink.peer_port)}` : ""}
          </span>
        ) : null}
        <a className="ml-auto text-sm text-sky-300 hover:underline" href={`#/topology?node=${encodeURIComponent(d.node.id)}`}>
          {t("device.onMap")}
        </a>
      </header>
      <ErrorText error={ports.error} />
      <div className="grid gap-3 xl:grid-cols-[22rem_minmax(0,1fr)] min-[1700px]:grid-cols-[24rem_minmax(0,1fr)_23rem]">
        <Trends ws={ws} device={d.node.id} pingKey={d.ping?.[0]?.key} rtt={d.ping?.[0]?.rtt_median_ms ?? d.ping?.[0]?.rtt_ms ?? null} cpu={r?.cpu_percent} mem={r?.memory_used_fraction} uplink={uplink} window={window} of={r?.vendor === "watchguard" ? "watchguard" : d.node.ha_unit || r?.unit ? "firewall_unit" : "switch"} />
        <div className="min-w-0 space-y-3">
          {d.ports?.length ? (
            <section className="border-t border-bg-3 px-2.5 pb-1">
              <PortGrid ports={d.ports} lines={lines} selected={null} onPick={(x) => openPort(x)} />
            </section>
          ) : null}
          {p ? <PortTable rows={p.ports} window={window} /> : ports.isLoading ? <DataState status="loading" testId="device-ports-state" /> : null}
        </div>
        <div className="min-w-0 space-y-3 xl:max-[1699px]:col-span-2 xl:max-[1699px]:grid xl:max-[1699px]:grid-cols-2 xl:max-[1699px]:gap-3 xl:max-[1699px]:space-y-0">
          <Happened ws={ws} device={d.node.id} events={p?.events ?? []} window={window} />
          {p?.hardware ? <Parts h={p.hardware} /> : null}
          {p?.optics.length ? (
            <Panel title={t("device.optics")} testId="device-optics">
              <ul className="text-sm">
                {p.optics.map((o) => (
                  <li key={o.port} className="flex justify-between gap-3 border-t border-bg-3 py-1">
                    <span className="truncate text-slate-300">{shortPort(o.port)}</span>
                    <span className={cn("shrink-0 tabular-nums", o.ok ? "text-slate-100" : "font-semibold text-state-degraded")}>{`${o.dbm.toFixed(1)} dBm`}</span>
                  </li>
                ))}
              </ul>
            </Panel>
          ) : null}
          <Logs ws={ws} source={p?.addresses[0]} />
        </div>
      </div>
    </div>
  );
}

function openPort(id: string) {
  window.location.hash = inLanguage(portHref(id), languageAsked(window.location));
}

function Trend({ title, value, children, testId }: { title: string; value: string; children: ReactNode; testId: string }) {
  return (
    <section className="border-t border-bg-3 px-2.5 pt-1.5" data-testid={testId}>
      <h2 className="flex items-baseline justify-between gap-3 text-sm font-semibold text-slate-100">
        {title}
        <span className="text-base tabular-nums">{value}</span>
      </h2>
      {children}
    </section>
  );
}

function Trends({ ws, device, pingKey, rtt, cpu, mem, uplink, window, of }: { ws?: string; device: string; pingKey?: string; rtt: number | null; cpu?: ResValue; mem?: ResValue; uplink?: DevicePort; window: [number, number]; of: LoadOf }) {
  const { t } = useTranslation();
  const time = useTime();
  const hist = useHistory(ws, pingKey ? [pingKey] : [], time.from, time.to, time.range.mode === "live");
  const f = useMemo(() => flatten(hist.data?.series[0]), [hist.data]);
  const load = useSwitchLoad(ws, device, window, of);
  const link = usePortSeries(ws, uplink ? device : undefined, uplink?.port_id, window);
  const none = <p className="py-2 text-xs text-slate-400">{t("ports.noSeries")}</p>;
  const height = 120;
  return (
    <div className="min-w-0 space-y-2 md:max-xl:grid md:max-xl:grid-cols-2 md:max-xl:gap-3 md:max-xl:space-y-0">
      <Trend title={t("proto.ping.rtt")} value={fmtMs(rtt)} testId="device-rtt">
        {f.t.length ? (
          <PingChart hist={hist.data?.series[0]} window={windowOf(hist.data)} height={height} />
        ) : hist.isLoading ? null : (
          none
        )}
      </Trend>
      {(
        [
          ["cpu", t("proto.infra.cpu"), cpu, 1, load.cpu],
          ["mem", t("proto.infra.mem"), mem, 100, load.mem],
        ] as const
      ).map(([id, title, v, scale, q]) => (
        <Trend key={id} title={title} value={v?.state === "unsupported" ? t("proto.infra.notGiven") : fmtPct(okValue(v) === null ? null : (okValue(v) ?? 0) * scale)} testId={`device-${id}`}>
          {q.data?.t.length ? <Chart t={q.data.t} range={[q.data.from, q.data.to]} unit="pct" height={height} yMax={100} series={[{ label: title, color: ACCENT, values: q.data.values[0] ?? [] }]} /> : q.isLoading ? null : none}
        </Trend>
      ))}
      {uplink ? (
        <Trend title={t("device.uplinkTraffic", { port: shortPort(uplink.port) })} value={fmtPct(uplink.utilization === null ? null : uplink.utilization * 100)} testId="device-uplink">
          {link.data?.t.length ? (
            <Chart
              t={link.data.t}
              range={[link.data.from, link.data.to]}
              unit="bps"
              offAt={link.data.off}
              height={height}
              series={[
                { label: t("proto.infra.rx"), color: DOWN, values: link.data.in, peak: link.data.inPeak },
                { label: t("proto.infra.tx"), color: UP, values: link.data.out, peak: link.data.outPeak },
              ]}
            />
          ) : link.isLoading ? null : (
            none
          )}
        </Trend>
      ) : null}
    </div>
  );
}

// Temperatures, fans, power supplies and the power for its ports. What is
// well is counted, what is not is named.
function Parts({ h }: { h: Hardware }) {
  const { t, i18n } = useTranslation();
  const row = (k: string, v: string, bad?: HardwarePart["state"]) => (
    <li key={k} className="flex justify-between gap-3 border-t border-bg-3 py-1" data-state={bad ?? "ok"}>
      <span className="min-w-0 truncate text-slate-300" title={k}>
        {k}
      </span>
      <span className={cn("shrink-0 tabular-nums", bad === "failed" ? "font-semibold text-state-critical" : bad === "warning" ? "font-semibold text-state-degraded" : "text-slate-100")}>{v}</span>
    </li>
  );
  const bad = (x: HardwarePart) => (x.state === "ok" ? undefined : x.state);
  const parts = (title: string, list: HardwarePart[]) => {
    const well = list.filter((x) => x.state === "ok").length;
    return [...(well ? [row(title, t("device.partsOk", { n: well }))] : []), ...list.filter(bad).map((x) => row(`${title} ${x.name}`, t(x.state === "failed" ? "device.failed" : "device.warning"), bad(x)))];
  };
  return (
    <Panel title={t("device.hardware")} testId="device-hardware" extra={<span className="tabular-nums">{fmtStampDateTime(h.at, i18n.language)}</span>}>
      <ul className="text-sm">
        {h.temperatures.map((x) => row(h.temperatures.length > 1 ? `${t("device.temperature")} ${x.name}` : t("device.temperature"), x.celsius === undefined ? t(x.state === "ok" ? "device.normal" : x.state === "failed" ? "device.failed" : "device.warning") : `${x.celsius} °C`, bad(x)))}
        {parts(t("device.fan"), h.fans)}
        {parts(t("device.supply"), h.supplies)}
      </ul>
      {h.poe.length ? (
        <div className="border-t border-bg-3 pt-1.5">
          <Sub>{t("ports.poe.title")}</Sub>
          <ul className="text-sm">
            {h.poe.map((x) => (
              <li key={x.member} className="flex items-center justify-between gap-3 py-0.5">
                <span className={cn("tabular-nums", x.ok ? "text-slate-300" : "font-semibold text-state-critical")}>
                  {[h.poe.length > 1 ? t("device.member", { n: x.member }) : "", x.ok ? `${x.used} / ${x.watts} W` : t("device.failed")].filter(Boolean).join(" ")}
                </span>
                {x.ok && x.watts ? <Bar v={x.used / x.watts} /> : null}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </Panel>
  );
}

const slowLink = (p: DevicePort) => p.status === "up" && p.speed_mbps !== null && p.speed_mbps < 1000 && /^(gi|te|twe|tw|fi|hu|fo)/i.test(shortPort(p.port));

// Every port in use: those with lasting errors first, then the busiest. A few
// single errors are normal and keep a port in its place.
function PortTable({ rows, window: [from, to] }: { rows: DevicePort[]; window: [number, number] }) {
  const { t, i18n } = useTranslation();
  const speed = useSpeed();
  const who = useWho();
  const poe = usePoE();
  const powered = rows.some((p) => p.poe && p.poe.state !== "off");
  const [all, setAll] = useState(false);
  const [text, setText] = useState("");
  const q = text.trim().toLowerCase();
  const rank = (p: DevicePort) => (p.errors_lasting || p.poe?.state === "fault" ? 3 : p.discards || slowLink(p) ? 2 : p.status === "up" ? 1 : 0);
  const busy = (p: DevicePort) => Math.max(p.in_bps ?? 0, p.out_bps ?? 0);
  const used = rows.filter((p) => p.status === "up" || p.errors || p.discards || p.limited || p.poe?.state === "fault");
  const list = (all || q ? rows : used)
    .filter((p) => !q || [p.port, shortPort(p.port), p.description, p.peer, ...p.here.flatMap((s) => [s.ip, s.mac])].some((s) => s?.toLowerCase().includes(q)))
    .sort((a, b) => rank(b) - rank(a) || (b.errors_lasting ? (b.errors ?? 0) : 0) - (a.errors_lasting ? (a.errors ?? 0) : 0) || (b.discards ?? 0) - (a.discards ?? 0) || busy(b) - busy(a) || naturalCompare(a.port, b.port));
  const packets = (n: number | null, tone: string) => <td className={cn("text-right tabular-nums", n ? `font-semibold ${tone}` : "text-slate-500")}>{n === null ? "—" : n.toLocaleString("en-US")}</td>;
  const span = fmtDuration(to - from, i18n.language);
  return (
    <Panel
      title={
        <>
          {t("device.ports")} <span className="ml-1 text-xs font-normal text-slate-400">{t("device.portsHint")}</span>
        </>
      }
      testId="device-ports"
      extra={
        <>
          <input className={cn(field, "w-44")} value={text} placeholder={t("device.filter")} aria-label={t("device.filter")} onChange={(e) => setText(e.target.value)} data-testid="device-filter" />
          <label className="flex items-center gap-1">
            <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} data-testid="device-all" />
            {t("device.allPorts", { n: rows.length })}
          </label>
        </>
      }
    >
      <div className="overflow-x-auto">
        <table className="w-full whitespace-nowrap text-left text-sm">
          <thead className="text-xs text-slate-400">
            <tr className="[&>th]:py-1 [&>th]:pr-4 [&>th]:font-normal">
              <th>{t("proto.topo.port")}</th>
              <th>{t("ports.description")}</th>
              <th>{t("ports.device")}</th>
              <th>{t("proto.topo.speedLabel")}</th>
              <th className="text-right">{t("proto.infra.rx")}</th>
              <th className="text-right">{t("proto.infra.tx")}</th>
              <th>{t("proto.infra.utilization")}</th>
              {powered ? <th className="text-right">{t("ports.poe.title")}</th> : null}
              <th className="text-right">{t("device.errorsIn", { time: span })}</th>
              <th className="text-right">{t("device.discardsIn", { time: span })}</th>
            </tr>
          </thead>
          <tbody>
            {list.map((p) => (
              <tr key={p.port_id} className="border-t border-bg-3 hover:bg-bg-2 [&>td]:py-1.5 [&>td]:pr-4" data-testid="device-port" data-port={p.port} data-status={p.status}>
                <td className={cn("font-semibold", p.errors_lasting ? "text-state-critical" : p.discards || slowLink(p) ? "text-state-degraded" : "text-slate-100")}>
                  <a className="hover:underline" href={portHref(p.port_id)}>
                    {shortPort(p.port)}
                  </a>
                  {p.limited ? <span className="ml-1.5 text-xs font-normal text-slate-400">{t("ports.limit.mark")}</span> : null}
                </td>
                <td className="max-w-[12rem] truncate text-slate-400" title={p.description}>{p.description}</td>
                <td className="max-w-[18rem] truncate text-slate-200">
                  {p.peer ? (
                    <a className="hover:underline" href={deviceHref(p.peer_id ?? "")}>
                      {[p.peer, p.peer_port ? shortPort(p.peer_port) : ""].filter(Boolean).join(" ")}
                    </a>
                  ) : (
                    who(p.here, p.here_more)
                  )}
                </td>
                <td className={slowLink(p) ? "text-state-degraded" : "text-slate-400"}>{p.status === "up" ? speed(p.speed_mbps ? p.speed_mbps * 1e6 : undefined) || "—" : t(`ports.status.${p.status}`)}</td>
                <td className="text-right tabular-nums text-slate-200">{p.status === "up" ? fmtBps(p.in_bps) : ""}</td>
                <td className="text-right tabular-nums text-slate-200">{p.status === "up" ? fmtBps(p.out_bps) : ""}</td>
                <td>{p.status === "up" ? <Bar v={p.utilization} /> : null}</td>
                {powered ? <td className={cn("text-right tabular-nums", p.poe?.state === "fault" ? "font-semibold text-state-critical" : "text-slate-300")}>{poe(p.poe)}</td> : null}
                {packets(p.errors, p.errors_lasting ? "text-state-critical" : "text-slate-400")}
                {packets(p.discards, "text-state-degraded")}
              </tr>
            ))}
          </tbody>
        </table>
        {!list.length ? <p className="border-t border-bg-3 py-2 text-xs text-slate-400">{t("device.noPorts")}</p> : null}
      </div>
    </Panel>
  );
}

// What happened to the device: its ports in its own log, its alerts, who
// moved to it, changes and restarts.
function Happened({ ws, device, events, window }: { ws?: string; device: string; events: { at: string; port: string; state: string; reason?: string }[]; window: [number, number] }) {
  const { t, i18n } = useTranslation();
  const history = useAlertHistory(ws, window);
  const name = (c: AlertCategory) => (c === "player_ping" ? t("alerts.category.player_ping") : t(`config.category.${c}`));
  const rows: { at: string; key: string; node: ReactNode }[] = [
    ...events.map((e) => ({
      at: e.at,
      key: `p|${e.at}|${e.port}|${e.state}`,
      node: (
        <>
          {shortPort(e.port)} <EventState state={e.state} reason={e.reason} />
        </>
      ),
    })),
    ...(history.data?.events ?? [])
      .filter((e) => e.detail?.device_id === device)
      .flatMap((e) => [
        { at: e.problem_since, key: `a|${e.id}`, node: <span className="text-state-critical">{`${name(e.category)}${e.category === "port_traffic" || e.category === "network" ? ` · ${shortNames(e.subject)}` : ""}`}</span> },
        ...(e.resolved_at ? [{ at: e.resolved_at, key: `r|${e.id}`, node: `${name(e.category)} · ${t("alerts.resolution.recovered")}` }] : []),
      ]),
    ...(history.data?.records ?? [])
      .filter((r) => r.device_id === device)
      .map((r, i) => ({ at: r.at, key: `s|${r.at}|${i}`, node: r.kind === "moved" ? `${dash(r.subject)} ${r.from} → ${r.to}` : [t(`alerts.record.${r.kind}`), r.text].filter(Boolean).join(" · ") })),
  ]
    .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
    .slice(0, 100);
  return (
    <Panel title={t("device.happened")} testId="device-events">
      {rows.length ? (
        <ul className="max-h-[22rem] overflow-y-auto text-sm">
          {rows.map((x) => (
            <li key={x.key} className="flex gap-3 border-t border-bg-3 py-1.5">
              <span className="shrink-0 text-xs leading-5 tabular-nums text-slate-400">{fmtStampDateTime(x.at, i18n.language)}</span>
              <span className="min-w-0 break-words text-slate-200">{x.node}</span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-slate-400">{t("device.quiet")}</p>
      )}
    </Panel>
  );
}

// The newest lines of its own log, for who is signed in.
function Logs({ ws, source }: { ws?: string; source?: string }) {
  const signedIn = useSignedIn();
  if (!signedIn || !source || dash(source) === "—") return null;
  return <LogLines ws={ws} source={source} />;
}

function LogLines({ ws, source }: { ws?: string; source: string }) {
  const { t, i18n } = useTranslation();
  const logs = useSyslog(ws, { q: "", severity: null, source });
  const list = (logs.data?.pages[0]?.messages ?? []).slice(0, 30);
  if (logs.error) return null; // a read-only account may not ask for one device
  return (
    <Panel title={t("proto.diag.tab.logs")} testId="device-logs" extra={<a className="text-sky-300 hover:underline" href="#/diag?tool=logs">{t("device.moreLogs")}</a>}>
      {list.length ? (
        <ul className="max-h-[20rem] overflow-y-auto text-xs">
          {list.map((m) => (
            <li key={m.id} className="border-t border-bg-3 py-1">
              <span className="mr-2 tabular-nums text-slate-400">{fmtStampDateTime(m.received_at, i18n.language)}</span>
              <span className="break-words text-slate-200">{m.text}</span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-slate-400">{t("proto.diag.logs.empty")}</p>
      )}
    </Panel>
  );
}
