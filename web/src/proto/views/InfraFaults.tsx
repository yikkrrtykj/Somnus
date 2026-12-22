import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { useAlerts } from "@/live/alerts";
import { dash } from "@/live/infra";
import { useNow } from "@/live/live";
import { fmtMs, fmtPct } from "../format";
import { fmtAge } from "./Health";

// What is wrong right now, above everything else on the console's infra
// page: one line each at the size of the lists below, the unreachable first.
// Nothing is shown while all is well.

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
const MAX_SHOWN = 10;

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
  const rows = [...down.map((f) => ({ f, isDown: true })), ...slow.map((f) => ({ f, isDown: false }))];
  const shown = rows.slice(0, MAX_SHOWN);
  return (
    <section data-testid="infra-faults" data-down={down.length} data-slow={slow.length}>
      <ul className={cn("grid gap-1", rows.length > 4 && "lg:grid-cols-2")}>
        {shown.map(({ f, isDown }) => (
          <li
            key={f.key}
            className={cn("flex min-w-0 flex-wrap items-baseline gap-x-3 rounded px-3 py-1.5 text-sm", isDown ? "bg-state-critical/20" : "bg-state-degraded/10")}
            data-testid={`fault-${f.key}`}
          >
            <span className={cn("shrink-0 font-semibold", isDown ? "text-state-critical" : "text-state-degraded")}>{t(isDown ? "proto.infra.faultDown" : "proto.infra.faultSlow")}</span>
            <span className="min-w-0 break-words font-semibold text-slate-50">{f.name}</span>
            <span className="shrink-0 tabular-nums text-slate-300">{dash(f.address)}</span>
            <span className="ml-auto shrink-0 tabular-nums text-slate-200">{isDown ? outage(f) : `${fmtMs(f.rtt)} · ${t("proto.ping.loss")} ${fmtPct(f.loss === null ? null : f.loss * 100, 1)}`}</span>
          </li>
        ))}
      </ul>
      {rows.length > shown.length ? <p className="mt-1 text-sm text-slate-300">{t("proto.infra.faultMore", { n: rows.length - shown.length })}</p> : null}
    </section>
  );
}
