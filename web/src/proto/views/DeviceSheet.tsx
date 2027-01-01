import { useCallback, useEffect, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { X } from "lucide-react";
import { cn } from "@/lib/utils";
import { useHistory, windowOf } from "@/live/history";
import { dash, okValue } from "@/live/infra";
import { deviceHref, shortPort, useDevicePorts, windowFor, type DevicePort } from "@/live/ports";
import type { State } from "@/live/state";
import { naturalCompare } from "@/live/topoLayout";
import { useInspector } from "@/live/topology";
import { fmtBps, fmtDuration, fmtMs, fmtPct } from "../format";
import { Bar, useWho } from "../parts";
import { PingChart } from "../PingChart";
import { useHashRoute, useTime } from "../time";
import { stateText } from "../ui";

// One row of the infrastructure page, looked at without leaving it: how it
// answered in the last minutes, its load and what is on its ports. The page
// behind it goes on; the next row takes its place, Esc or the cross closes it.
// Everything else about a device is on its own page.
export interface Picked {
  key: string;
  name: string;
  address: string;
  state: State;
  // The state in a word, or since when it is down.
  word: ReactNode;
  role?: string;
  pingKey?: string;
  deviceId?: string;
  median: number | null;
  jitter: number | null;
  loss: number | null;
}

const PORTS = 8;

// The open row is part of the address (#/infra?open=…): back closes it, on a
// phone too, and coming back from the page of the device finds it open.
export function useOpenRow(): { open: string | null; pick: (key: string) => void; close: () => void } {
  const open = useHashRoute().params.get("open");
  const at = useCallback((key: string | null) => {
    const [path, q] = window.location.hash.split("?");
    const params = new URLSearchParams(q ?? "");
    if (key === null) params.delete("open");
    else params.set("open", key);
    const s = params.toString();
    return `${path || "#/infra"}${s ? `?${s}` : ""}`;
  }, []);
  const told = () => window.dispatchEvent(new HashChangeEvent("hashchange"));
  const close = useCallback(() => {
    if ((history.state as { sheet?: boolean } | null)?.sheet) return history.back();
    history.replaceState(null, "", at(null));
    told();
  }, [at]);
  const pick = useCallback(
    (key: string) => {
      if (open === key) return close();
      if (open === null) history.pushState({ sheet: true }, "", at(key));
      else history.replaceState(history.state, "", at(key));
      told();
    },
    [open, at, close],
  );
  return { open, pick, close };
}

export function DeviceSheet({ ws, d, uplink, onClose }: { ws?: string; d: Picked; uplink?: number | null; onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const time = useTime();
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented) onClose();
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, [onClose]);
  const inspected = useInspector(ws, d.deviceId).data;
  const window15 = windowFor({ mode: "live", window: 900 }, time.now);
  const ports = useDevicePorts(ws, d.deviceId, window15).data;
  const hist = useHistory(ws, d.pingKey ? [d.pingKey] : [], time.now - 900, time.now, true).data;
  const r = inspected?.infra?.resources;
  const up = okValue(r?.uptime_seconds);
  const cpu = okValue(r?.cpu_percent);
  const mem = okValue(r?.memory_used_fraction);
  const down = d.state === "critical";
  const to = ports?.ports.find((p) => p.uplink && p.peer);
  const model = inspected?.components?.find((c) => c.model)?.model;
  const h = ports?.hardware;
  const well = (list: { state: string }[]) => (list.every((x) => x.state === "ok") ? t("device.normal") : t("device.failed"));
  const parts = h
    ? [
        h.temperatures[0]?.celsius === undefined ? "" : `${Math.max(...h.temperatures.map((x) => x.celsius ?? 0))} °C`,
        h.fans.length ? `${t("device.fan")} ${well(h.fans)}` : "",
        h.supplies.length ? `${t("device.supply")} ${well(h.supplies)}` : "",
        h.poe.length ? `PoE ${h.poe.reduce((n, x) => n + x.used, 0)} / ${h.poe.reduce((n, x) => n + x.watts, 0)} W` : "",
      ].filter(Boolean)
    : [];
  const facts = [dash(d.address), model ?? "", up === null ? "" : `${t("proto.topo.uptime")} ${fmtDuration(up, i18n.language)}`].filter((x) => x && x !== "—");
  return (
    <aside className="fixed bottom-5 right-2 top-[3.25rem] z-20 flex w-[29rem] flex-col rounded-lg border border-bg-3 bg-bg-1 shadow-xl max-xl:top-[5.75rem] max-md:bottom-0 max-md:left-0 max-md:right-0 max-md:top-[5.3125rem] max-md:w-auto max-md:rounded-none max-md:border-0" aria-label={d.name} data-testid="device-sheet" data-row={d.key}>
      <header className="flex items-center gap-3 border-b border-bg-3 px-4 py-2.5">
        <h2 className="min-w-0 truncate text-lg font-semibold text-slate-50">{d.name}</h2>
        {d.role ? <span className="shrink-0 text-xs text-slate-400">{d.role}</span> : null}
        <span className={cn("shrink-0 text-sm", stateText[d.state], d.state !== "normal" && "font-semibold")}>{d.word}</span>
        <a className="ml-auto inline-flex h-8 shrink-0 items-center rounded border border-bg-3 px-3 text-sm text-slate-200 hover:bg-bg-2" href={d.deviceId ? deviceHref(d.deviceId) : `#/ping?sel=${encodeURIComponent(d.pingKey ?? "")}`} data-testid="sheet-open">
          {t(d.deviceId ? "device.open" : "proto.wall.openPing")}
        </a>
        <button type="button" className="shrink-0 rounded p-1 text-slate-400 hover:bg-bg-2 hover:text-slate-100" onClick={onClose} aria-label={t("common.close")} title={t("common.close")} data-testid="sheet-close">
          <X className="h-5 w-5" aria-hidden />
        </button>
      </header>
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-3">
        <p className="text-sm tabular-nums text-slate-400">{facts.join(" · ")}</p>
        {!down && r ? (
          <div className="grid grid-cols-3 gap-3 text-xs text-slate-400">
            <Load name={t("proto.infra.cpu")} v={cpu === null ? null : cpu / 100} />
            <Load name={t("proto.infra.mem")} v={mem} />
            <Load name={t("proto.wall.uplinkUse")} v={uplink} />
          </div>
        ) : null}
        {to?.peer ? <Part title={t("device.uplink")} value={[to.peer, to.peer_port ? shortPort(to.peer_port) : ""].join(" ")} /> : null}
        <Part title={t("proto.ping.rtt")} note={t("proto.wall.window")} value={down ? "—" : fmtMs(d.median)}>
          {hist ? <PingChart hist={hist.series[0]} window={windowOf(hist)} height={130} compact /> : <div className="h-[130px]" />}
          {d.deviceId ? null : (
            <p className="pt-1 text-xs tabular-nums text-slate-400">
              {`${t("proto.wall.jitterWord")} ${fmtMs(d.jitter)} · ${t("proto.ping.loss")} ${fmtPct(d.loss === null ? null : d.loss * 100, 1)}`}
            </p>
          )}
        </Part>
        {ports ? <Ports rows={ports.ports} down={down} /> : null}
        {!down && parts.length ? (
          <Part title={t("device.hardware")}>
            <p className="text-sm tabular-nums text-slate-300">{parts.join(" · ")}</p>
          </Part>
        ) : null}
      </div>
    </aside>
  );
}

function Part({ title, note, value, children }: { title: string; note?: string; value?: string; children?: ReactNode }) {
  return (
    <section>
      <h3 className={cn("flex items-baseline justify-between gap-3 text-sm font-semibold text-slate-100", !!children && "mb-1.5")}>
        <span>
          {title}
          {note ? <span className="ml-2 text-xs font-normal text-slate-400">{note}</span> : null}
        </span>
        {value ? <span className="font-normal tabular-nums text-slate-200">{value}</span> : null}
      </h3>
      {children}
    </section>
  );
}

const Load = ({ name, v }: { name: string; v: number | null | undefined }) => (
  <div>
    <div className="pb-0.5">{name}</div>
    <Bar v={v} />
  </div>
);

// The ports as on the device page: those with errors first, then the busiest.
// Of a switch that does not answer, what was on it last.
function Ports({ rows, down }: { rows: DevicePort[]; down: boolean }) {
  const { t } = useTranslation();
  const who = useWho();
  const busy = (p: DevicePort) => Math.max(p.in_bps ?? 0, p.out_bps ?? 0);
  const used = rows
    .filter((p) => !p.uplink && (down ? p.here.length : p.status === "up" || p.errors_lasting))
    .sort((a, b) => (down ? 0 : Number(b.errors_lasting) - Number(a.errors_lasting) || busy(b) - busy(a)) || naturalCompare(a.port, b.port));
  if (!used.length) return null;
  const shown = down ? used : used.slice(0, PORTS);
  return (
    <Part title={down ? t("device.wasOn", { n: used.reduce((n, p) => n + p.here.length + (p.here_more ?? 0), 0) }) : t("device.portsUsed", { n: used.length })}>
      <table className="w-full table-fixed text-sm" data-testid="sheet-ports">
        {down ? null : (
          <thead>
            <tr className="text-right text-xs text-slate-400 [&>th]:pb-0.5 [&>th]:font-normal">
              <th className="w-[4.75rem]" />
              <th />
              <th className="w-[5.5rem]">{t("proto.infra.rx")}</th>
              <th className="w-[5.5rem]">{t("proto.infra.tx")}</th>
            </tr>
          </thead>
        )}
        <tbody>
          {shown.map((p) => (
            <tr key={p.port_id} className="border-t border-bg-3">
              <td className={cn("w-[4.75rem] py-1 tabular-nums", p.errors_lasting && !down ? "font-semibold text-state-critical" : "text-slate-400")}>{shortPort(p.port)}</td>
              <td className="truncate py-1 text-slate-200" title={who(p.here, p.here_more)}>
                {p.description || who(p.here, p.here_more)}
              </td>
              {down ? (
                <td className="w-[8rem] truncate py-1 text-right tabular-nums text-slate-400">{who(p.here, p.here_more)}</td>
              ) : (
                <>
                  <td className="w-[5.5rem] py-1 text-right tabular-nums text-slate-300">{fmtBps(p.in_bps)}</td>
                  <td className="w-[5.5rem] py-1 text-right tabular-nums text-slate-300">{fmtBps(p.out_bps)}</td>
                </>
              )}
            </tr>
          ))}
        </tbody>
      </table>
      {used.length > shown.length ? <p className="border-t border-bg-3 pt-1.5 text-xs text-slate-400">{t("device.portsMore", { n: used.length - shown.length })}</p> : null}
    </Part>
  );
}
