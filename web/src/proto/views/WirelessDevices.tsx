import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ErrorText } from "@/components/ErrorText";
import { dash, pingState } from "@/live/infra";
import { deviceHref, portHref, shortPort } from "@/live/ports";
import { isWeak, splitDevices, useAccessPoints, useWirelessDevices, weakFirst, type AccessPoint, type APList, type WirelessDevice } from "@/live/wireless";
import { teamName } from "@/live/layouts";
import { ACCENT } from "@/lib/palette";
import { cn } from "@/lib/utils";
import { Chart } from "../Chart";
import { fmtDuration, fmtMs, fmtPct } from "../format";
import { Bar } from "../parts";
import { useTime } from "../time";
import { Panel, StatePill } from "../ui";

// The same in every language.
const COL = { ip: "IP", mac: "MAC", ap: "AP", ping: "Ping" };
const num = "px-2 text-right tabular-nums";

function DeviceTable({ rows, controller, testId }: { rows: WirelessDevice[]; controller: boolean; testId: string }) {
  const { t } = useTranslation();
  return (
    <div className="overflow-x-auto">
      <table className="w-full whitespace-nowrap text-sm" data-testid={testId}>
        <thead className="text-xs text-slate-400">
          <tr className="border-b border-bg-3 text-left [&>th]:px-2 [&>th]:py-1 [&>th]:font-normal">
            <th>{t("proto.wifi.who")}</th>
            {controller ? <th>{t("proto.wifi.name")}</th> : null}
            <th>{COL.ip}</th>
            <th>{COL.mac}</th>
            {controller ? (
              <>
                <th>{COL.ap}</th>
                <th>{t("proto.wifi.band")}</th>
                <th className="text-right">{t("proto.wifi.signal")}</th>
              </>
            ) : null}
            <th className="text-right">{t("proto.ping.rtt")}</th>
            <th className="text-right">{t("proto.ping.loss")}</th>
            <th>{COL.ping}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((d) => (
            <tr key={`${d.address}|${d.mac}`} className="border-b border-bg-3/60 [&>td]:py-1" data-testid={`wifi-${d.address}`}>
              <td className="px-2">{d.team ? <span className="text-slate-100">{`${teamName(d.team)} · ${t("proto.screen.seat", { seat: d.seat })}`}</span> : <span className="text-slate-500">{t("proto.wifi.unknown")}</span>}</td>
              {controller ? <td className="max-w-[16rem] truncate px-2 text-slate-200">{dash(d.name)}</td> : null}
              <td className="px-2 tabular-nums text-slate-200">{d.address}</td>
              <td className="px-2 tabular-nums text-slate-400">{dash(d.mac)}</td>
              {controller ? (
                <>
                  <td className="px-2 text-slate-300">{dash([d.ap, d.ssid].filter(Boolean).join(" · "))}</td>
                  <td className="px-2 text-slate-400">{d.band ? `${d.band}G` : "—"}</td>
                  <td className={cn(num, isWeak(d) && "font-semibold text-state-degraded")}>{d.signal_dbm === null ? "—" : `${d.signal_dbm} dBm`}</td>
                </>
              ) : null}
              <td className={num}>{fmtMs(d.rtt_ms)}</td>
              <td className={num}>{fmtPct(d.loss === null ? null : d.loss * 100, 0)}</td>
              <td className="px-2">
                {d.connected && d.state === "down" ? (
                  // A phone that sleeps stays on the WiFi and answers nothing.
                  <span className="text-xs text-slate-400">{t("proto.wifi.asleep")}</span>
                ) : (
                  <StatePill state={pingState(d.state)} device />
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// The access points of the controller: how many are on each, how busy its
// channels are, and which switch port feeds it.
function AccessPoints({ list }: { list: AccessPoint[] }) {
  const { t, i18n } = useTranslation();
  const bands = ["5", "2.4", "6"].filter((b) => b !== "6" || list.some((a) => a.radios.some((r) => r.band === "6")));
  return (
    <div className="overflow-x-auto">
      <table className="w-full whitespace-nowrap text-left text-sm" data-testid="ap-table">
        <thead className="text-xs text-slate-400">
          <tr className="[&>th]:px-2 [&>th]:py-1 [&>th]:font-normal">
            <th>{COL.ap}</th>
            <th>{t("proto.wifi.model")}</th>
            <th>{t("proto.wifi.port")}</th>
            <th className="text-right">{t("proto.wifi.clients")}</th>
            {bands.map((b) => (
              <th key={b}>{t("proto.wifi.channel", { band: `${b}G` })}</th>
            ))}
            <th className="text-right">{t("proto.ping.rtt")}</th>
            <th className="text-right">{t("proto.topo.uptime")}</th>
          </tr>
        </thead>
        <tbody>
          {list.map((a) => {
            // The controller lost it, or it does not answer: either way it is off.
            const down = !a.online || a.state === "down";
            return (
              <tr key={`${a.name}|${a.address}`} className={cn("border-t border-bg-3 [&>td]:px-2 [&>td]:py-1.5", down && "bg-state-critical/15")} data-testid="ap" data-online={a.online ? "1" : "0"}>
                <td>
                  <span className="flex items-center gap-2">
                    <StatePill state={down ? "critical" : pingState(a.state)} hideText device />
                    <span className={cn("font-semibold", down ? "text-state-critical" : "text-slate-100")}>{dash(a.name)}</span>
                    {down ? <span className="text-xs text-state-critical">{t(a.online ? "proto.wifi.noPing" : "proto.wifi.lost")}</span> : null}
                  </span>
                </td>
                <td className="text-slate-400">{a.model || "—"}</td>
                <td className="text-slate-200">
                  {a.port_id ? (
                    <>
                      <a className="hover:underline" href={deviceHref(a.device_id)}>
                        {a.device}
                      </a>{" "}
                      <a className="hover:underline" href={portHref(a.port_id)}>
                        {shortPort(a.port)}
                      </a>
                    </>
                  ) : (
                    "—"
                  )}
                </td>
                <td className="text-right font-semibold tabular-nums text-slate-100">{a.online ? a.clients : "—"}</td>
                {bands.map((b) => {
                  const r = a.radios.find((x) => x.band === b);
                  return (
                    <td key={b}>
                      {r && a.online ? (
                        <span className="inline-flex items-center gap-2">
                          <span className="w-7 text-right tabular-nums text-slate-200">{r.channel || "—"}</span>
                          <Bar v={r.busy} />
                        </span>
                      ) : (
                        "—"
                      )}
                    </td>
                  );
                })}
                <td className="text-right tabular-nums text-slate-200">{fmtMs(a.rtt_ms)}</td>
                <td className="text-right tabular-nums text-slate-400">{a.uptime_seconds === null ? "—" : fmtDuration(a.uptime_seconds, i18n.language)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function ClientTrend({ trend }: { trend: APList["trend"] }) {
  const { t } = useTranslation();
  const time = useTime();
  const points = useMemo(() => trend.map((p) => ({ t: Math.floor(Date.parse(p.at) / 1000), n: p.clients })), [trend]);
  const all = useMemo(() => points.filter((p) => p.t >= time.from && p.t <= time.to), [points, time.from, time.to]);
  return (
    <Panel title={t("proto.wifi.trend")} testId="wifi-trend">
      {all.length > 1 ? (
        <Chart t={all.map((p) => p.t)} range={[time.from, time.to]} unit="count" height={190} series={[{ label: t("proto.wifi.clients"), color: ACCENT, values: all.map((p) => p.n) }]} />
      ) : (
        <p className="text-xs text-slate-400">{t("proto.wifi.trendSince")}</p>
      )}
    </Panel>
  );
}

// The wireless page: what the controller says of its APs, then who is on.
export function WirelessPage({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const q = useAccessPoints(ws);
  const devices = useWirelessDevices(ws);
  const a = q.data;
  const { here } = splitDevices(devices.data?.devices ?? []);
  if (!a?.aps.length) return <WirelessDevices ws={ws} />;
  const on = (band: string) => a.aps.reduce((n, x) => n + x.radios.filter((r) => r.band === band).reduce((m, r) => m + r.clients, 0), 0);
  const up = a.aps.filter((x) => x.online).length;
  const weak = here.filter(isWeak).length;
  const figures: [string, string, boolean?][] = [
    [t("proto.wifi.apsUp"), `${up} / ${a.aps.length}`, up < a.aps.length],
    [t("proto.wifi.onAir"), String(a.aps.reduce((n, x) => n + x.clients, 0))],
    ["5G / 2.4G", `${on("5")} / ${on("2.4")}`],
    ...(on("6") ? [["6G", String(on("6"))] as [string, string]] : []),
    [t("proto.wifi.weak"), String(weak), weak > 0],
  ];
  return (
    <div className="grid gap-3" data-testid="wifi-page">
      <dl className="flex flex-wrap items-baseline gap-x-8 gap-y-1 px-2.5" data-testid="wifi-figures">
        {figures.map(([k, v, bad]) => (
          <div key={k} className="flex items-baseline gap-2">
            <dt className="text-xs text-slate-400">{k}</dt>
            <dd className={cn("text-xl font-semibold tabular-nums", bad ? "text-state-degraded" : "text-slate-50")}>{v}</dd>
          </div>
        ))}
      </dl>
      <div className="grid gap-3 xl:grid-cols-[minmax(0,1fr)_26rem]">
        <Panel title={COL.ap} testId="wifi-aps">
          <AccessPoints list={a.aps} />
        </Panel>
        <ClientTrend trend={a.trend} />
      </div>
      <WirelessDevices ws={ws} />
    </div>
  );
}

// Who is on the WiFi: every address in the wireless ranges. A phone on a
// cable and on WiFi has two MACs, so whose it is stays open unless both are
// the same; it is never guessed.
export function WirelessDevices({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const q = useWirelessDevices(ws);
  const [all, setAll] = useState(false);
  const v = q.data;
  const { here: list, gone } = splitDevices(v?.devices ?? []);
  const here = weakFirst(list);
  const reason = v?.controller.reason;
  const key = `config.unifiError.${reason ?? ""}`;
  return (
    <Panel testId="wifi-devices" title={v?.configured ? t("proto.wifi.title", { n: here.length }) : t("proto.diag.tab.wifi")}>
      {q.error ? <ErrorText error={q.error} /> : null}
      {!v ? (
        q.isLoading ? <p className="text-sm text-slate-400">{t("common.loading")}</p> : null
      ) : !v.configured ? (
        <p className="text-sm text-slate-400" data-testid="wifi-unconfigured">
          {t("proto.wifi.unconfigured")}
        </p>
      ) : (
        <div className="space-y-3">
          <p className="text-xs text-slate-400">{t("proto.wifi.hint")}</p>
          {v.controller.state === "error" ? (
            <p className="text-xs text-state-degraded" data-testid="wifi-controller">
              {reason === "stations_not_listed" ? t("proto.wifi.notListed") : t("proto.wifi.controller", { reason: reason && i18n.exists(key) ? t(key as "config.unifiError.other") : t("config.unifiError.other") })}
            </p>
          ) : null}
          {here.length ? <DeviceTable rows={here} controller={v.controller.state === "ok"} testId="wifi-here" /> : <p className="text-sm text-slate-400">{t("proto.wifi.none")}</p>}
          {gone.length ? (
            <div>
              <button type="button" className="text-xs text-slate-400 hover:text-slate-200" onClick={() => setAll((x) => !x)} aria-expanded={all} data-testid="wifi-more">
                {t(all ? "proto.wifi.less" : "proto.wifi.more", { n: gone.length })}
              </button>
              {all ? <DeviceTable rows={gone} controller={v.controller.state === "ok"} testId="wifi-gone" /> : null}
            </div>
          ) : null}
        </div>
      )}
    </Panel>
  );
}
