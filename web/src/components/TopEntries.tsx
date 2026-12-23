import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Bell, ChevronDown, MonitorUp } from "lucide-react";
import { ScreenLinks } from "@/components/ScreenLinks";
import { roleFor, useSession } from "@/lib/session";
import { useAlerts } from "@/live/alerts";
import { cn } from "@/lib/utils";

const btn = "inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded border px-2 text-sm";
const quiet = "border-transparent text-slate-300 hover:bg-bg-2";
// The server lists open events first and at most this many (useAlerts).
const LISTED = 50;

// Open alerts on every page: red with the count while something is wrong,
// a plain entry otherwise. A failed read shows no count (never "0").
export function AlertsEntry({ ws, onOpen }: { ws?: string; onOpen: () => void }) {
  const { t } = useTranslation();
  const q = useAlerts(ws);
  const open = q.error ? undefined : q.data?.events.filter((e) => !e.resolved_at).length;
  return (
    <button type="button" onClick={onOpen} data-testid="top-alerts" data-open={open ?? ""} className={cn(btn, open ? "border-state-alarm bg-state-alarm font-semibold text-white" : quiet)}>
      <Bell className="h-3.5 w-3.5" aria-hidden />
      {t("proto.nav.alerts")}
      {open ? <span className="tabular-nums">{open >= LISTED ? `${LISTED}+` : open}</span> : null}
    </button>
  );
}

const SCREENS = [
  ["tournament", "proto.event.openTournament"],
  ["infra", "proto.event.openInfra"],
  ["ping", "proto.event.openPing"],
] as const;

// The fullscreen screens open in a new tab, so the console stays where it is
// and the tab can be dragged to the display.
export function ScreensEntry({ ws }: { ws?: string }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [links, setLinks] = useState(false);
  const role = roleFor(useSession().data, ws);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const outside = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    const esc = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("pointerdown", outside);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);
  return (
    <div ref={box} className="relative">
      <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} data-testid="top-screens" className={cn(btn, quiet)}>
        <MonitorUp className="h-3.5 w-3.5" aria-hidden />
        {t("proto.nav.screens")}
        <ChevronDown className="h-3.5 w-3.5 opacity-60" aria-hidden />
      </button>
      {open ? (
        <div className="absolute left-0 top-full z-50 mt-1 min-w-full rounded border border-bg-3 bg-bg-2 p-1 text-sm shadow-lg">
          {SCREENS.map(([kind, label]) => (
            <a
              key={kind}
              href={`#/screen/${kind}${ws ? `?ws=${encodeURIComponent(ws)}` : ""}`}
              target="_blank"
              rel="noopener"
              onClick={() => setOpen(false)}
              data-testid={`top-screen-${kind}`}
              className="block whitespace-nowrap rounded px-2 py-1.5 text-slate-200 hover:bg-bg-3"
            >
              {t(label)}
            </a>
          ))}
          {ws && (role === "admin" || role === "operator") ? (
            <button
              type="button"
              onClick={() => {
                setOpen(false);
                setLinks(true);
              }}
              data-testid="top-screen-links"
              className="mt-1 block w-full whitespace-nowrap border-t border-bg-3 px-2 py-1.5 text-left text-slate-200 hover:bg-bg-3"
            >
              {t("screenLinks.open")}
            </button>
          ) : null}
        </div>
      ) : null}
      {ws ? <ScreenLinks key={ws} ws={ws} open={links} onOpenChange={setLinks} /> : null}
    </div>
  );
}
