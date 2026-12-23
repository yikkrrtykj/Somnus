import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useQuery } from "@tanstack/react-query";
import { Maximize, WifiOff } from "lucide-react";
import { api, type Workspace } from "@/lib/api";
import { screenWorkspace, type ScreenKind } from "@/lib/screen";
import { visitorWorkspace } from "@/lib/visitor";
import { cn } from "@/lib/utils";
import { isLanguage } from "@/i18n";
import { useStage } from "@/live/tournament";
import { ScaleContext, useScreenScale } from "@/proto/scale";
import { TimeProvider } from "@/proto/time";
import { TournamentScreen } from "@/proto/views/Bigscreen";
import { InfraWall } from "@/proto/views/InfraWall";
import { PingView } from "@/proto/views/Ping";

// The domains each screen draws (limitDomains).
export const SCREEN_DOMAINS: Record<ScreenKind, readonly string[]> = {
  event: ["tournament", "event_wan", "stage"],
  infra: ["infra", "ping", "stage"],
  ping: ["ping", "topology", "stage"],
};

// How often a screen looks for its event: soon while it has none or the
// server does not answer (it recovers by itself), and now and then to
// follow to the next event once this one no longer runs.
const LOOK_MS = 5_000;
const FOLLOW_MS = 60_000;

// A big screen at its fixed address (/event, /infra, /ping): no navigation,
// LIVE only, in the screen's own configured language (?lang= overrides it),
// the same for whoever opens it.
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
  const asked = params.get("lang");
  const lang = isLanguage(asked) ? asked : stage.data?.language;
  useEffect(() => {
    if (isLanguage(lang) && i18n.language !== lang) void i18n.changeLanguage(lang);
  }, [lang, i18n]);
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
