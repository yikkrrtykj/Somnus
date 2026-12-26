import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Maximize, WifiOff } from "lucide-react";
import { api, type Workspace } from "@/lib/api";
import { languageAsked, screenWorkspace, type ScreenKind } from "@/lib/screen";
import { visitorWorkspace } from "@/lib/visitor";
import { cn } from "@/lib/utils";
import { isLanguage } from "@/i18n";
import { limitDomains, reconnect } from "@/live/live";
import { useStage } from "@/live/tournament";
import { ScaleContext, useScreenScale } from "@/proto/scale";
import { parseRange, TimeProvider, useHashRoute } from "@/proto/time";
import { TimePicker } from "@/proto/ui";
import { TournamentScreen } from "@/proto/views/Bigscreen";
import { DiagnosticsView } from "@/proto/views/Diagnostics";
import { InfraWall } from "@/proto/views/InfraWall";
import { PingView } from "@/proto/views/Ping";

// The domains each screen draws (limitDomains).
const SCREEN_DOMAINS: Record<ScreenKind, readonly string[]> = {
  event: ["tournament", "event_wan", "stage"],
  infra: ["infra", "ping", "stage"],
  ping: ["ping", "topology", "stage"],
};

// The history of a seat, opened from the event screen: /event#/seat?team=…
const SEAT = "/seat";
const SEAT_DOMAINS = ["players", "stage"];
const seatShown = (kind: ScreenKind, hash: string) => kind === "event" && hash.replace(/^#/, "").split("?")[0] === SEAT;

export const screenDomains = (kind: ScreenKind, hash: string) => (seatShown(kind, hash) ? SEAT_DOMAINS : SCREEN_DOMAINS[kind]);

// How often a screen looks for its event: soon while it has none or the
// server does not answer (it recovers by itself), and now and then to
// follow to the next event once this one no longer runs.
const LOOK_MS = 5_000;
const FOLLOW_MS = 60_000;

// A big screen at its fixed address (/event, /infra, /ping): no navigation,
// LIVE only, in the screen's own configured language unless the address
// asks for one (/event/en, ?lang=en), the same for whoever opens it. A seat
// of the event screen leads to its history and one step back.
export function ScreenPage({ kind }: { kind: ScreenKind }) {
  const { t, i18n } = useTranslation();
  const [params] = useState(() => new URLSearchParams(window.location.search));
  const list = useQuery({
    queryKey: ["workspaces"],
    queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/v2/workspaces", undefined, signal),
    refetchInterval: (q) => (q.state.data?.length && !q.state.error ? FOLLOW_MS : LOOK_MS),
  });
  const shown = useRef<string>();
  const ws = screenWorkspace(params.get("ws"), list.data, shown.current, visitorWorkspace());
  shown.current = ws;
  const stage = useStage(ws);
  const lang = languageAsked(window.location) ?? stage.data?.language;
  useEffect(() => {
    if (isLanguage(lang) && i18n.language !== lang) void i18n.changeLanguage(lang);
  }, [lang, i18n]);
  const route = useHashRoute();
  const seat = seatShown(kind, window.location.hash);
  const drawn = useRef(seat);
  useEffect(() => {
    if (drawn.current === seat) return;
    drawn.current = seat;
    limitDomains(screenDomains(kind, window.location.hash));
    reconnect();
  }, [seat, kind]);
  // The infrastructure and Ping screens grow with the display; the event
  // screen sizes itself with viewport units.
  const event = kind === "event";
  const scale = useScreenScale(!!ws && !event);
  if (!ws)
    return (
      <div className="flex h-screen flex-col items-center justify-center gap-4 p-8 text-center text-[clamp(20px,2.2vw,64px)] text-slate-300" data-testid="screen-notice">
        {list.error ? <WifiOff className="h-16 w-16 text-slate-400" aria-hidden /> : null}
        {t(list.error ? "proto.screen.offline" : list.data ? "common.noWorkspaces" : "common.loading")}
      </div>
    );
  if (seat)
    return (
      <TimeProvider initial={parseRange(route.params.get("range"))}>
        <div className="min-h-screen" data-testid="screen-seat" data-language={i18n.language}>
          <header className="sticky top-0 z-30 flex flex-wrap items-center gap-2 border-b border-bg-3 bg-bg-1 px-2 py-1.5">
            <button type="button" className="inline-flex h-10 items-center gap-1.5 whitespace-nowrap rounded border border-bg-3 px-3 text-sm text-slate-100 hover:bg-bg-2" onClick={leaveSeat} data-testid="screen-back">
              <ArrowLeft className="h-4 w-4" aria-hidden />
              {t("proto.screen.back")}
            </button>
            <div className="ml-auto">
              <TimePicker />
            </div>
          </header>
          <main className="p-2">
            <DiagnosticsView ws={ws} seatOnly />
          </main>
        </div>
      </TimeProvider>
    );
  return (
    <div className={cn("flex h-screen flex-col overflow-hidden", event ? "max-md:overflow-y-auto [@media(max-height:500px)]:overflow-y-auto" : "overflow-y-auto")} data-testid={`screen-${kind}`} data-language={i18n.language}>
      {event ? null : <FullscreenButton />}
      <div className={event ? "md:min-h-0 md:flex-1" : undefined}>
        <TimeProvider locked>
          <ScaleContext.Provider value={scale}>{event ? <TournamentScreen ws={ws} wall /> : kind === "ping" ? <PingView ws={ws} screen /> : <InfraWall ws={ws} />}</ScaleContext.Provider>
        </TimeProvider>
      </div>
    </div>
  );
}

// Back to the screen under the address it was opened with.
function leaveSeat() {
  history.pushState(null, "", window.location.pathname + window.location.search);
  window.dispatchEvent(new HashChangeEvent("hashchange"));
}

// It sits in the flow, never over the data, and goes once it is used.
function FullscreenButton() {
  const { t } = useTranslation();
  const [full, setFull] = useState(!!document.fullscreenElement);
  useEffect(() => {
    const on = () => setFull(!!document.fullscreenElement);
    document.addEventListener("fullscreenchange", on);
    return () => document.removeEventListener("fullscreenchange", on);
  }, []);
  if (full) return null;
  return (
    <div className="flex justify-end px-2 pt-1">
      <button type="button" className="inline-flex items-center gap-1 rounded border border-bg-3 bg-bg-1 px-1.5 py-0.5 text-xs text-slate-300 opacity-70 hover:opacity-100" onClick={() => void document.documentElement.requestFullscreen?.().catch(() => undefined)} data-testid="screen-fullscreen">
        <Maximize className="h-3 w-3" aria-hidden />
        {t("proto.screen.enterFullscreen")}
      </button>
    </div>
  );
}
