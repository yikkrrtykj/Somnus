import { useTranslation } from "react-i18next";
import { cn } from "@/lib/utils";
import { portGroups, portSpeed, slowPort } from "@/live/portGrid";
import { perSecond, portStatus, type InspectorPort } from "@/live/topology";
import { fmtBps } from "./format";
import { useNarrow } from "./views/Bigscreen";

// useSpeed names a port speed the way people do: 1G, 100M.
export function useSpeed() {
  const { t } = useTranslation();
  return (bps: number | undefined): string => {
    if (!bps) return "";
    const m = Math.round(bps / 1e6);
    return m === 10 || m === 100 || m === 1000 || m === 10000 ? t(`proto.topo.speed.${m}`) : m >= 1000 ? `${+(m / 1000).toFixed(1)}G` : `${m}M`;
  };
}

// What a square says: in use, nothing in it, switched off, not read.
export type PortLook = "up" | "down" | "off" | "unknown";
export function portLook(p: InspectorPort): PortLook {
  if (p.admin_down) return "off";
  const s = portStatus(p);
  return s === "up" || s === "down" ? s : "unknown";
}

const LOOK: Record<PortLook, string> = {
  up: "border-slate-300 bg-slate-300 text-bg-0",
  down: "border-bg-3 bg-bg-0 text-slate-400",
  off: "border-bg-3 bg-bg-2 text-slate-500 line-through",
  unknown: "border-dotted border-slate-500 bg-bg-0 text-slate-400",
};

const failing = (p: InspectorPort) => (perSecond(p.live?.in_errors_per_s, p.live?.out_errors_per_s) ?? 0) > 0;

function Face({ p, label, wide, line, selected, onPick }: { p: InspectorPort; label: string; wide?: boolean; line?: string; selected: boolean; onPick: (id: string) => void }) {
  const { t } = useTranslation();
  const speed = useSpeed();
  const look = portLook(p);
  const slow = slowPort(p);
  const size = look === "up" ? speed(portSpeed(p)) : "";
  const traffic = p.live && (p.live.in_bps !== null || p.live.out_bps !== null) ? `↓${fmtBps(p.live.in_bps)} ↑${fmtBps(p.live.out_bps)}` : "";
  const title = [p.name, line, t(`proto.topo.look.${look}`), size, traffic, failing(p) ? t("proto.topo.errors") : ""].filter(Boolean).join(" · ");
  return (
    <button
      type="button"
      title={title}
      aria-label={title}
      aria-pressed={selected}
      onClick={() => onPick(p.id)}
      data-testid="port-face"
      data-port={p.name}
      data-look={look}
      className={cn("relative min-w-0 rounded-sm border py-0.5 text-center text-xs leading-4 tabular-nums hover:border-sky-400", wide && "px-2 text-left", LOOK[look], (slow || failing(p)) && look === "up" && "border-state-degraded bg-state-degraded", selected && "outline outline-2 outline-offset-1 outline-sky-400")}
    >
      <span className={cn("block truncate", look === "up" && "font-semibold")}>{label}</span>
      {line ? <span className="block truncate">{line}</span> : null}
      {/* "100M" just fits a 24-port row: never cut to "10…". */}
      <span className="block whitespace-nowrap tracking-tighter no-underline" data-testid="port-speed">
        {size || (look === "up" ? "—" : "\u00a0")}
      </span>
    </button>
  );
}

// The ports of a device as squares, like the front of the device. A
// firewall's WAN lines come first, by name.
export function PortGrid({ ports, lines, selected, onPick }: { ports: InspectorPort[]; lines?: Map<string, string>; selected: string | null; onPick: (id: string) => void }) {
  const { t } = useTranslation();
  const narrow = useNarrow();
  const { members, other } = portGroups(ports);
  const count = (look: PortLook) => ports.filter((p) => portLook(p) === look).length;
  const wan = ports.filter((p) => lines?.has(p.id));
  const summary = (["up", "down", "off", "unknown"] as const).map((k) => [k, count(k)] as const).filter(([k, n]) => n > 0 || k === "up");
  return (
    <div className="mt-3" data-testid="inspector-ports">
      <h4 className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-slate-400">
        <span className="font-semibold text-slate-200">{t("proto.topo.ports")}</span>
        {summary.map(([k, n]) => (
          <span key={k} className="inline-flex items-center gap-1 tabular-nums">
            <span className={cn("inline-block h-2.5 w-2.5 border", LOOK[k])} aria-hidden />
            {t(`proto.topo.look.${k}`)} {n}
          </span>
        ))}
      </h4>
      {wan.length ? (
        <div className="mt-2 flex flex-wrap gap-1" data-testid="ports-wan">
          {wan.map((p) => (
            <Face key={p.id} p={p} label={p.name} line={lines?.get(p.id)} wide selected={p.id === selected} onPick={onPick} />
          ))}
        </div>
      ) : null}
      {members.map((m) => (
        <div key={m.member} className="mt-2" data-testid="ports-member">
          {members.length > 1 && m.member ? <p className="mb-1 text-xs text-slate-300">{t("proto.topo.member", { n: m.member })}</p> : null}
          <div className="flex flex-wrap gap-x-4 gap-y-2">
            {m.banks.map((b) => {
              const two = b.rows.length > 1 && !narrow;
              const rows = narrow && b.rows.length > 1 ? [b.rows.flat().sort((x, y) => x.number - y.number)] : b.rows;
              const columns = two ? Math.max(...b.rows.map((r) => r.length)) : 0;
              return (
                <div key={b.title} className={cn("min-w-0", b.rows.length > 1 && "w-full")}>
                  <p className="mb-0.5 text-xs text-slate-400">{b.title}</p>
                  <div className="space-y-0.5">
                    {rows.map((r, i) => (
                      <div key={i} className="grid gap-0.5" style={{ gridTemplateColumns: columns ? `repeat(${columns}, minmax(0, 1fr))` : b.rows.length > 1 ? "repeat(auto-fill, minmax(2.25rem, 1fr))" : `repeat(${Math.min(r.length, narrow ? 8 : 16)}, 2.25rem)` }}>
                        {r.map((c) => (
                          <Face key={c.port.id} p={c.port} label={String(c.number)} selected={c.port.id === selected} onPick={onPick} />
                        ))}
                      </div>
                    ))}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      ))}
      {other.length ? (
        <details className="mt-2" open={!members.length || other.some((p) => p.id === selected)} data-testid="ports-other">
          <summary className="cursor-pointer text-xs text-slate-400">{t("proto.topo.otherPorts", { n: other.length })}</summary>
          <div className="mt-1 flex max-h-48 flex-wrap gap-1 overflow-y-auto">
            {other.map((p) => (
              <Face key={p.id} p={p} label={p.name} wide selected={p.id === selected} onPick={onPick} />
            ))}
          </div>
        </details>
      ) : null}
    </div>
  );
}
