import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Bell, ChevronDown, MonitorUp } from "lucide-react";
import { SCREENS, SCREEN_LABEL, screenHref } from "@/lib/screen";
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

// The fullscreen screens open in a new tab, so the console stays where it is
// and the tab can be dragged to the display. Their address stands beside
// the name: it is what is typed on another computer.
export function ScreensEntry({ ws, events }: { ws?: string; events: number }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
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
    <div ref={box} className="relative flex">
      <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} data-testid="top-screens" className={cn(btn, quiet)}>
        <MonitorUp className="h-3.5 w-3.5" aria-hidden />
        {t("proto.nav.screens")}
        <ChevronDown className="h-3.5 w-3.5 opacity-60" aria-hidden />
      </button>
      {open ? (
        <div className="absolute left-0 top-full z-50 mt-1 min-w-full rounded min-[1280px]:left-auto min-[1280px]:right-0 border border-bg-3 bg-bg-2 p-1 text-sm shadow-lg">
          {SCREENS.map((kind) => (
            <a
              key={kind}
              href={screenHref(kind, ws, events)}
              target="_blank"
              rel="noopener"
              onClick={() => setOpen(false)}
              data-testid={`top-screen-${kind}`}
              className="flex items-baseline justify-between gap-6 whitespace-nowrap rounded px-2 py-1.5 text-slate-200 hover:bg-bg-3"
            >
              {t(SCREEN_LABEL[kind])}
              <span className="text-xs text-slate-400">{`${window.location.host}${screenHref(kind, ws, events)}`}</span>
            </a>
          ))}
        </div>
      ) : null}
    </div>
  );
}
