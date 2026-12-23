import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ErrorText } from "@/components/ErrorText";
import { dash, pingState } from "@/live/infra";
import { splitDevices, useWirelessDevices, type WirelessDevice } from "@/live/wireless";
import { teamName } from "@/live/layouts";
import { fmtMs, fmtPct } from "../format";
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
                  <td className={num}>{d.signal_dbm === null ? "—" : `${d.signal_dbm} dBm`}</td>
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

// Who is on the WiFi: every address in the wireless ranges. A phone on a
// cable and on WiFi has two MACs, so whose it is stays open unless both are
// the same; it is never guessed.
export function WirelessDevices({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const q = useWirelessDevices(ws);
  const [all, setAll] = useState(false);
  const v = q.data;
  const { here, gone } = splitDevices(v?.devices ?? []);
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
