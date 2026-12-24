import { useEffect, useMemo, useState, type KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { Search } from "lucide-react";
import { ErrorText } from "@/components/ErrorText";
import { Dialog } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { dash, pingState, type PingView } from "@/live/infra";
import { domainView, useLive, useNow } from "@/live/live";
import { deviceHref, lookupHref, portHref, shortPort, useLookup } from "@/live/ports";
import type { TopoPublished } from "@/live/topology";
import { useEnum } from "@/proto/enum";
import { StatePill } from "@/proto/ui";

// One search for everything on the site: a switch or a server by its name
// or address, a computer by its IP, MAC or seat, a port by its description.
// Devices come from what the page already has, the rest from the port
// lookup (internal/porthistory/lookup.go), which reads no switch.

interface Hit {
  key: string;
  href: string;
  title: string;
  note: string;
  state?: string;
}

const SHOWN = 8;

function useSettled(value: string, ms: number): string {
  const [v, setV] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);
  return v;
}

// go opens an address of the console, unless unsaved text would be lost.
export function TopSearch({ ws, go }: { ws?: string; go: (href: string) => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)} title={t("search.placeholder")} data-testid="top-search" className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded px-2 text-sm text-slate-300 hover:bg-bg-2">
        <Search className="h-3.5 w-3.5" aria-hidden />
        {t("search.open")}
      </button>
      <Dialog open={open} onOpenChange={setOpen} title={t("search.open")} closeLabel={t("search.close")}>
        <Finder
          ws={ws}
          go={(href) => {
            setOpen(false);
            go(href);
          }}
        />
      </Dialog>
    </>
  );
}

function useDevices(ws: string | undefined, q: string): Hit[] {
  const en = useEnum();
  const live = useLive(ws);
  const now = useNow();
  const nodes = domainView<TopoPublished>(live, "topology", now).body?.nodes;
  const targets = domainView<PingView>(live, "ping", now).body?.targets;
  return useMemo(() => {
    const needle = q.toLowerCase();
    if (!needle) return [];
    const out: Hit[] = [];
    const seen = new Set<string>();
    const pinged = (targets ?? []).filter((p) => p.group !== "player");
    const has = (...x: (string | undefined)[]) => x.some((v) => v?.toLowerCase().includes(needle));
    for (const n of nodes ?? []) {
      const own = pinged.filter((p) => p.device_id === n.id);
      const addresses = own.map((p) => dash(p.address)).filter((a) => a !== "—");
      if (!has(n.name, ...addresses)) continue;
      seen.add(n.id);
      out.push({ key: `d|${n.id}`, href: deviceHref(n.id), title: n.name || n.id, note: [en("kind", n.kind), addresses.join("、")].filter(Boolean).join(" · "), state: n.status });
    }
    for (const p of pinged) {
      if (p.device_id && seen.has(p.device_id)) continue;
      if (!has(p.name, p.address)) continue;
      out.push({ key: `p|${p.key}`, href: `#/ping?sel=${encodeURIComponent(p.key)}`, title: p.name, note: dash(p.address), state: p.state });
    }
    // What starts with the text before what only holds it.
    const rank = (h: Hit) => (h.title.toLowerCase().startsWith(needle) ? 0 : 1);
    return out.sort((a, b) => rank(a) - rank(b)).slice(0, SHOWN);
  }, [nodes, targets, q, en]);
}

function Finder({ ws, go }: { ws?: string; go: (href: string) => void }) {
  const { t } = useTranslation();
  const [text, setText] = useState("");
  const [at, setAt] = useState(0);
  const q = text.trim().slice(0, 100);
  const asked = useSettled(q, 300);
  const devices = useDevices(ws, q);
  const found = useLookup(ws, asked.length > 1 ? asked : "");
  const r = asked === q ? found.data : undefined;
  const stays = useMemo(() => {
    const last = new Map<string, Hit>();
    for (const s of r?.stays ?? []) {
      const who = s.ip || dash(s.mac);
      // The newest place of each device; its page has the earlier ones.
      if (last.has(s.mac)) continue;
      last.set(s.mac, { key: `s|${s.mac}`, href: lookupHref(asked), title: who, note: `${s.device} ${shortPort(s.port)}${s.current ? "" : ` · ${t("search.earlier")}`}` });
    }
    return [...last.values()].slice(0, SHOWN);
  }, [r, asked, t]);
  const ports = (r?.ports ?? []).slice(0, SHOWN).map((p): Hit => ({ key: `o|${p.port_id}`, href: portHref(p.port_id), title: `${p.device} ${shortPort(p.port)}`, note: p.description }));
  const groups = [
    { id: "devices", title: t("search.devices"), hits: devices },
    { id: "stays", title: t("ports.device"), hits: stays },
    { id: "ports", title: t("proto.topo.port"), hits: ports },
  ].filter((g) => g.hits.length);
  const all = groups.flatMap((g) => g.hits);
  const chosen = all[Math.min(at, all.length - 1)];
  const waiting = q.length > 1 && (asked !== q || found.isLoading);
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setAt(Math.max(0, Math.min(all.length - 1, Math.min(at, all.length - 1) + (e.key === "ArrowDown" ? 1 : -1))));
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing && chosen) {
      e.preventDefault();
      go(chosen.href);
    }
  };
  return (
    <div data-testid="search">
      <input
        className="h-10 w-full rounded border border-bg-3 bg-bg-0 px-3 text-sm text-slate-100 focus:border-sky-400 focus:outline-none"
        value={text}
        placeholder={t("search.placeholder")}
        aria-label={t("search.placeholder")}
        spellCheck={false}
        autoFocus
        onChange={(e) => {
          setText(e.target.value);
          setAt(0);
        }}
        onKeyDown={onKey}
        data-testid="search-q"
      />
      <div className="mt-2 max-h-[60vh] overflow-y-auto">
        {groups.map((g) => (
          <section key={g.id} className="pb-1" data-testid={`search-${g.id}`}>
            <h3 className="py-1 text-xs text-slate-400">{g.title}</h3>
            <ul>
              {g.hits.map((h) => (
                <li key={h.key}>
                  <button
                    type="button"
                    className={cn("flex w-full items-center gap-3 rounded px-2 py-1.5 text-left text-sm", h === chosen ? "bg-bg-3" : "hover:bg-bg-3/60")}
                    aria-current={h === chosen || undefined}
                    onClick={() => go(h.href)}
                    data-testid="search-hit"
                  >
                    <span className="min-w-0 shrink-0 truncate font-semibold tabular-nums text-slate-50">{h.title}</span>
                    <span className="min-w-0 flex-1 truncate tabular-nums text-slate-400">{h.note}</span>
                    {h.state ? <StatePill state={pingState(h.state)} device /> : null}
                  </button>
                </li>
              ))}
            </ul>
          </section>
        ))}
        <ErrorText error={asked === q ? found.error : null} />
        {q && !all.length && !waiting && !found.error ? (
          <p className="py-2 text-sm text-slate-400" data-testid="search-none">
            {t("search.none")}
          </p>
        ) : null}
        {waiting && !all.length ? <p className="py-2 text-sm text-slate-400">{t("common.loading")}</p> : null}
      </div>
    </div>
  );
}
