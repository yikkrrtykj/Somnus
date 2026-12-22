import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Activity, ClipboardCheck, Gauge, Network, Shield, Stethoscope, Trophy } from "lucide-react";
import { useAlerts } from "@/live/alerts";
import { dash, pingState, type InfraView as InfraBody, type PingView } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { fmtAge } from "./Health";
import { deviceRows, rowState } from "./Infra";

// The landing page: the way to every page, as in V1. What there is to look
// at is on the fullscreen screens; the only status here is what is
// unreachable right now, and nothing while all is well.

interface Fault {
  key: string;
  name: string;
  address?: string;
  // The Ping target key: the alert of this target carries the start time.
  pingKey?: string;
}

const MAX_SHOWN = 10;

function Faults({ ws }: { ws?: string }) {
  const { t, i18n } = useTranslation();
  const now = useNow(1000);
  const live = useLive(ws);
  const s = domainView<InfraBody>(live, "infra", now).body?.snapshot;
  const ping = domainView<PingView>(live, "ping", now).body;
  // A line's fault is its ISP gateway not answering.
  const down = useMemo<Fault[]>(
    () => [
      ...(s?.wan.lines ?? [])
        .filter((l) => l.probe && pingState(l.probe) === "critical")
        .map((l) => ({ key: `wan-${l.id}`, name: l.name, address: l.gateway, pingKey: ping?.targets?.find((p) => p.group === "isp" && p.address === l.gateway)?.key })),
      ...deviceRows(ping, s)
        .filter((d) => rowState(d) === "critical")
        .map((d) => ({ key: d.key, name: d.name, address: d.address, pingKey: d.ping?.key })),
    ],
    [s, ping],
  );
  // Every open alert, not the first page: the longest outage is the oldest.
  // Asked for only while something is down.
  const alerts = useAlerts(down.length ? ws : undefined, 500);
  if (!down.length) return null;
  // Since when, from the target's open alert. Without one (just now, or
  // alerting is off) no time is shown.
  const outage = (f: Fault): string | null => {
    const e = f.pingKey ? alerts.data?.events.find((x) => !x.resolved_at && x.key === `infra:${f.pingKey}`) : undefined;
    const since = e ? Date.parse(e.problem_since) : NaN;
    return Number.isFinite(since) ? t("proto.infra.downFor", { time: fmtAge(Math.max(0, Math.floor((now - since) / 1000) * 1000), i18n.language) }) : null;
  };
  return (
    <section data-testid="home-faults" data-down={down.length}>
      <ul className="grid gap-1">
        {down.slice(0, MAX_SHOWN).map((f) => (
          <li key={f.key} className="flex min-w-0 flex-wrap items-baseline gap-x-3 rounded bg-state-critical/20 px-3 py-1.5 text-sm" data-testid={`fault-${f.key}`}>
            <span className="shrink-0 font-semibold text-state-critical">{t("proto.infra.faultDown")}</span>
            <span className="min-w-0 break-words font-semibold text-slate-50">{f.name}</span>
            <span className="shrink-0 tabular-nums text-slate-300">{dash(f.address)}</span>
            <span className="ml-auto shrink-0 tabular-nums text-slate-200">{outage(f)}</span>
          </li>
        ))}
      </ul>
      {down.length > MAX_SHOWN ? (
        <a href="#/diag?tool=infra" className="mt-1 inline-block text-sm text-sky-400 hover:underline">
          {t("proto.infra.faultMore", { n: down.length - MAX_SHOWN })}
        </a>
      ) : null}
    </section>
  );
}

const SCREENS = [
  { id: "tournament", icon: Trophy, label: "proto.event.openTournament" },
  { id: "infra", icon: Gauge, label: "proto.event.openInfra" },
  { id: "ping", icon: Activity, label: "proto.event.openPing" },
] as const;

const PAGES = [
  { id: "precheck", icon: ClipboardCheck, label: "proto.nav.precheck", href: "#/event?mode=precheck" },
  { id: "topology", icon: Network, label: "proto.nav.topology", href: "#/topology" },
  { id: "diag", icon: Stethoscope, label: "proto.nav.diag", href: "#/diag" },
  { id: "admin", icon: Shield, label: "proto.nav.admin", href: "#/admin" },
] as const;

const tile = "flex items-center gap-3 rounded-md border border-bg-3 bg-bg-1 px-5 text-slate-100 hover:border-slate-500 hover:bg-bg-2";

export function HomeView({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  return (
    <div className="mx-auto grid w-full max-w-5xl gap-3 py-2 md:pt-10" data-testid="view-home">
      <Faults ws={ws} />
      {/* The screens open in a new tab, to be dragged to the display. */}
      <nav className="grid gap-3 md:grid-cols-3" aria-label={t("proto.nav.screens")}>
        {SCREENS.map(({ id, icon: Icon, label }) => (
          <a key={id} href={`#/screen/${id}${ws ? `?ws=${encodeURIComponent(ws)}` : ""}`} target="_blank" rel="noopener" className={`${tile} h-16 text-lg font-semibold md:h-32 md:text-xl`} data-testid={`home-screen-${id}`}>
            <Icon className="h-6 w-6 shrink-0 text-slate-400" aria-hidden />
            {t(label)}
          </a>
        ))}
      </nav>
      <nav className="grid grid-cols-2 gap-3 md:grid-cols-4" aria-label={t("proto.nav.main")}>
        {PAGES.map(({ id, icon: Icon, label, href }) => (
          <a key={id} href={href} className={`${tile} h-14 text-base md:h-16`} data-testid={`home-${id}`}>
            <Icon className="h-5 w-5 shrink-0 text-slate-400" aria-hidden />
            {t(label)}
          </a>
        ))}
      </nav>
    </div>
  );
}
