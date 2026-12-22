import { useTranslation } from "react-i18next";
import { useAlerts } from "@/live/alerts";
import { dash } from "@/live/infra";
import { useNow } from "@/live/live";
import { fmtMs, fmtPct } from "../format";
import { fmtAge } from "./Health";

// What is wrong right now, above everything else on the console's infra
// page: unreachable devices and lines large, slow ones behind them. Nothing
// is shown while all is well.

export interface Fault {
  key: string;
  name: string;
  address?: string;
  // The Ping target key: the alert of this target carries the start time.
  pingKey?: string;
  rtt: number | null;
  loss: number | null;
}

// The list stays a summary: the rest is counted, and stands first in the
// device lists below.
const MAX_SHOWN = 9;

export function FaultBanner({ ws, down, slow }: { ws?: string; down: Fault[]; slow: Fault[] }) {
  const { t, i18n } = useTranslation();
  const now = useNow(1000);
  // Every open alert, not the first page: the longest outage is the oldest.
  // Asked for only while something is down.
  const alerts = useAlerts(down.length ? ws : undefined, 500);
  if (!down.length && !slow.length) return null;
  // Since when, from the target's open alert. Without one (just now, or
  // alerting is off) no time is shown.
  const outage = (f: Fault): string | null => {
    const e = f.pingKey ? alerts.data?.events.find((x) => !x.resolved_at && x.key === `infra:${f.pingKey}`) : undefined;
    const since = e ? Date.parse(e.problem_since) : NaN;
    return Number.isFinite(since) ? t("proto.infra.downFor", { time: fmtAge(Math.max(0, Math.floor((now - since) / 1000) * 1000), i18n.language) }) : null;
  };
  const single = down.length === 1;
  return (
    <section className="grid gap-2 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]" data-testid="infra-faults" data-down={down.length} data-slow={slow.length}>
      {down.length ? (
        <div className={slow.length ? "rounded-md bg-state-critical/20 px-4 py-3" : "rounded-md bg-state-critical/20 px-4 py-3 lg:col-span-2"}>
          <h2 className="text-xl font-bold text-state-critical">
            {t("proto.infra.faultDown")} <span className="tabular-nums">{down.length}</span>
          </h2>
          <ul className={single ? "" : "mt-1 grid gap-x-6 gap-y-1.5 sm:grid-cols-2 lg:grid-cols-3"}>
            {down.slice(0, MAX_SHOWN).map((f) => (
              <li key={f.key} className="min-w-0" data-testid={`fault-${f.key}`}>
                <div className={single ? "break-words text-2xl font-semibold leading-tight text-slate-50" : "break-words text-base font-semibold leading-tight text-slate-50"}>{f.name}</div>
                <div className="text-sm tabular-nums text-slate-300">{[dash(f.address), outage(f)].filter(Boolean).join(" · ")}</div>
              </li>
            ))}
          </ul>
          {down.length > MAX_SHOWN ? <p className="mt-1.5 text-sm text-slate-300">{t("proto.infra.faultMore", { n: down.length - MAX_SHOWN })}</p> : null}
        </div>
      ) : null}
      {slow.length ? (
        <div className={down.length ? "rounded-md bg-state-degraded/10 px-4 py-3" : "rounded-md bg-state-degraded/10 px-4 py-3 lg:col-span-2"}>
          <h2 className="text-base font-semibold text-state-degraded">
            {t("proto.infra.faultSlow")} <span className="tabular-nums">{slow.length}</span>
          </h2>
          <ul className="mt-0.5 space-y-0.5 text-sm">
            {slow.slice(0, MAX_SHOWN).map((f) => (
              <li key={f.key} className="flex flex-wrap items-baseline gap-x-2" data-testid={`fault-${f.key}`}>
                <span className="font-medium text-slate-50">{f.name}</span>
                <span className="tabular-nums text-slate-300">
                  {fmtMs(f.rtt)} · {t("proto.ping.loss")} {fmtPct(f.loss === null ? null : f.loss * 100, 1)}
                </span>
              </li>
            ))}
          </ul>
          {slow.length > MAX_SHOWN ? <p className="mt-1 text-sm text-slate-300">{t("proto.infra.faultMore", { n: slow.length - MAX_SHOWN })}</p> : null}
        </div>
      ) : null}
    </section>
  );
}
