import { Suspense, lazy, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation, I18nextProvider } from "react-i18next";
import { Activity, House, LogOut, Menu, Network, Radar, Shield, Stethoscope, Trophy, Maximize, X } from "lucide-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Preferences, type Workspace } from "@/lib/api";
import { screenWorkspace } from "@/lib/screen";
import { roleFor, useLogout, usePreferences, useSession, useSetPreferences } from "@/lib/session";
import { LANGUAGES, isLanguage, type Language } from "@/i18n";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import { ErrorText } from "@/components/ErrorText";
import { AlertsEntry, PrecheckEntry, ScreensEntry } from "@/components/TopEntries";
import { LoginPage } from "@/pages/Login";
import { KioskPage, kioskToken } from "@/pages/Kiosk";
import { cn } from "@/lib/utils";
import { TimeProvider, useHashRoute } from "@/proto/time";
import { ScaleContext, useScreenScale } from "@/proto/scale";
import { TimePicker } from "@/proto/ui";
import { HomeView } from "@/proto/views/Home";
import { InfraView } from "@/proto/views/Infra";
import { InfraWall } from "@/proto/views/InfraWall";
import { PingView } from "@/proto/views/Ping";
import { EventLead, TournamentScreen } from "@/proto/views/Bigscreen";
import { findLayout } from "@/live/layouts";
import { useStage } from "@/live/tournament";
import { ReadinessBoard } from "@/proto/views/Readiness";
import { ControlView } from "@/proto/views/Control";
import { HealthView } from "@/proto/views/Health";
import { DiagnosticsView } from "@/proto/views/Diagnostics";

// Cytoscape is only needed on the topology view: a separate chunk keeps the
// first load small. It is still served from the embedded bundle (offline).
const TopologyView = lazy(() => import("@/proto/views/Topology").then((m) => ({ default: m.TopologyView })));

type View = "home" | "event" | "ping" | "topology" | "diag" | "admin" | "health";
const VIEWS: { id: View; icon: typeof Activity }[] = [
  { id: "home", icon: House },
  { id: "event", icon: Trophy },
  { id: "ping", icon: Activity },
  { id: "topology", icon: Network },
  { id: "diag", icon: Stethoscope },
  { id: "admin", icon: Shield },
  { id: "health", icon: Radar },
];

// RC.4 G2: the only brand mark of the pages, tiny, bottom right, under
// nothing interactive (pointer events pass through).
function Byline() {
  const { t } = useTranslation();
  return (
    <span className="pointer-events-none fixed bottom-0.5 right-1.5 z-50 select-none text-[10px] leading-none text-slate-600" data-testid="byline" aria-hidden>
      {t("common.byline")}
    </span>
  );
}

export function App() {
  return (
    <>
      <AppBody />
      <Byline />
    </>
  );
}

function AppBody() {
  const { t } = useTranslation();
  const [token] = useState(kioskToken);
  const session = useSession();
  const route = useHashRoute();
  if (token) return <KioskPage token={token} />;
  if (session.isLoading) return <p className="p-6 text-sm text-slate-400">{t("common.loading")}</p>;
  if (session.error) return (
    <div className="p-6">
      <ErrorText error={session.error} />
    </div>
  );
  if (!session.data) return <LoginPage />;
  if (session.data.kind === "kiosk") return <KioskPage />;
  if (route.path.startsWith("/screen/")) return <Screen kind={route.path.slice(8)} params={route.params} />;
  return <Shell />;
}

// Fullscreen big screens (tournament, infra, Ping): no navigation, LIVE
// only, their own language (the screen's, not the operator's).
function Screen({ kind, params }: { kind: string; params: URLSearchParams }) {
  const { i18n } = useTranslation();
  const lang = params.get("lang");
  const inst = useMemo(() => i18n.cloneInstance({ lng: isLanguage(lang) ? lang : i18n.language }), [i18n, lang]);
  return (
    <I18nextProvider i18n={inst}>
      <TimeProvider locked>
        <ScreenFrame kind={kind} ws={params.get("ws") ?? undefined} />
      </TimeProvider>
    </I18nextProvider>
  );
}

function ScreenFrame({ kind, ws: wsParam }: { kind: string; ws?: string }) {
  const { t } = useTranslation();
  // UX-13: without ?ws the screen shows the operator's current Workspace.
  const list = useQuery({ queryKey: ["workspaces"], enabled: !wsParam, queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/v2/workspaces", undefined, signal) });
  const prefs = useQuery({ queryKey: ["preferences"], enabled: !wsParam, queryFn: () => api<Preferences>("GET", "/api/v2/me/preferences") });
  const ws = screenWorkspace(wsParam, list.data, prefs.data?.current_workspace, prefs.isFetched);
  // The infra and Ping screens grow with the display (the tournament
  // screen sizes itself with viewport units).
  const scale = useScreenScale(kind !== "tournament");
  const [full, setFull] = useState(!!document.fullscreenElement);
  useEffect(() => {
    const on = () => setFull(!!document.fullscreenElement);
    document.addEventListener("fullscreenchange", on);
    return () => document.removeEventListener("fullscreenchange", on);
  }, []);
  const actions = full || kind === "tournament" ? null : (
    <span className="inline-flex gap-1 opacity-70 hover:opacity-100">
      <button type="button" className="rounded border border-bg-3 bg-bg-1 px-1.5 py-0.5 text-xs text-slate-300" onClick={() => void document.documentElement.requestFullscreen?.().catch(() => undefined)} data-testid="screen-fullscreen">
        <span className="inline-flex items-center gap-1">
          <Maximize className="h-3 w-3" aria-hidden />
          {t("proto.screen.enterFullscreen")}
        </span>
      </button>
      <a className="rounded border border-bg-3 bg-bg-1 px-1.5 py-0.5 text-xs text-slate-300" href={`#/${kind === "ping" ? "ping" : "home"}`} data-testid="screen-exit">
        {t("proto.screen.exit")}
      </a>
    </span>
  );
  // The controls sit in the flow (tournament: inside its header), never over
  // the clock or the data.
  return (
    <div className={cn("flex h-screen flex-col overflow-hidden", kind !== "tournament" ? "overflow-y-auto" : "max-md:overflow-y-auto")} data-testid={`screen-${kind}`}>
      {kind !== "tournament" && actions ? <div className="flex justify-end px-2 pt-1">{actions}</div> : null}
      <ScaleContext.Provider value={scale}>
        {kind === "tournament" ? <TournamentScreen ws={ws} lead={<EventLead />} /> : kind === "ping" ? <PingView ws={ws} screen /> : <InfraWall ws={ws} />}
      </ScaleContext.Provider>
    </div>
  );
}

function useMinWidth(px: number): boolean {
  const q = `(min-width: ${px}px)`;
  const [wide, setWide] = useState(() => window.matchMedia(q).matches);
  useEffect(() => {
    const m = window.matchMedia(q);
    const on = () => setWide(m.matches);
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, [q]);
  return wide;
}

function Shell() {
  const { t, i18n } = useTranslation();
  const session = useSession();
  const prefs = usePreferences(true);
  const setPrefs = useSetPreferences();
  const logout = useLogout();
  const qc = useQueryClient();
  const route = useHashRoute();
  const wide = useMinWidth(1280);
  // Below this the entries and the time range share a second row: next to
  // the navigation they would wrap or push the page sideways.
  const oneRow = useMinWidth(1800);
  const [menu, setMenu] = useState(false);
  const workspaces = useQuery({ queryKey: ["workspaces"], queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/v2/workspaces", undefined, signal) });
  // UI state lives here: a language switch re-renders text only and never
  // resets the Workspace, view or any page state.
  const [ws, setWs] = useState<string>();
  // dirty: the configuration page holds unsaved draft text.
  const [dirty, setDirty] = useState(false);

  // The stored Workspace is restored only once preferences have settled
  // (success or failure): choosing the first Workspace before the
  // preference arrives would override it.
  useEffect(() => {
    if (ws || !workspaces.data?.length || !prefs.isFetched) return;
    const stored = prefs.data?.current_workspace;
    setWs(workspaces.data.find((w) => w.id === stored)?.id ?? workspaces.data[0]?.id);
  }, [workspaces.data, prefs.data, prefs.isFetched, ws]);

  const role = roleFor(session.data, ws);
  // scope: Workspace × principal × role. A change cancels the previous
  // scope's requests and drops its cache; pages remount (keyed) so a late
  // response of the old scope never renders in the new one.
  const scope = `${session.data?.id ?? ""}|${ws ?? ""}|${role ?? ""}`;
  const last = useRef({ scope, ws });
  if (last.current.scope !== scope) {
    // Synchronously, before the new scope's pages subscribe (idempotent).
    const old = last.current.ws;
    if (old) {
      const mine = { predicate: (q: { queryKey: readonly unknown[] }) => q.queryKey[1] === old };
      void qc.cancelQueries(mine);
      qc.removeQueries(mine);
    }
    last.current = { scope, ws };
  }
  useEffect(() => setDirty(false), [scope]);

  // Leaving unsaved draft text (Workspace, view, tab, sign-out) asks first.
  const guarded = (fn: () => void) => () => {
    if (dirty && !window.confirm(t("config.leaveUnsaved"))) return;
    setDirty(false);
    fn();
  };
  const view: View = (VIEWS.find((v) => `/${v.id}` === route.path)?.id ?? "home") as View;
  // Permissions are enforced by the server per request (roles); a page the
  // role may not read shows its denied state, the navigation hides nothing.
  const go = (v: View) =>
    guarded(() => {
      setMenu(false);
      route.go(`/${v}`, { tab: v === "admin" ? (route.params.get("tab") ?? undefined) : undefined });
    })();

  const changeLanguage = (l: string) => {
    void i18n.changeLanguage(l);
    setPrefs.mutate({ language: l });
  };
  const changeWs = (id: string) =>
    guarded(() => {
      setWs(id);
      setPrefs.mutate({ current_workspace: id });
    })();

  const navButtons = (
    <nav className={cn("flex gap-0.5", wide ? "flex-nowrap" : "flex-col")} aria-label={t("proto.nav.main")}>
      {VIEWS.map(({ id, icon: Icon }) => (
        <button
          key={id}
          type="button"
          data-testid={`top-${id}`}
          onClick={() => go(id)}
          aria-current={view === id ? "page" : undefined}
          className={cn(
            "inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded px-2 text-[13px]",
            view === id ? "bg-bg-3 text-slate-50" : "text-slate-400 hover:bg-bg-2 hover:text-slate-200",
          )}
        >
          <Icon className="h-3.5 w-3.5" aria-hidden />
          {t(`proto.nav.${id}`)}
        </button>
      ))}
    </nav>
  );

  const leave = (path: string, params: Record<string, string>) =>
    guarded(() => {
      setMenu(false);
      route.go(path, params);
    });
  const alerts = <AlertsEntry ws={ws} onOpen={leave("/diag", { tool: "alerts" })} />;
  // The home page has these as its own buttons.
  const pages = view === "home" ? null : (
    <>
      <PrecheckEntry onOpen={leave("/event", { mode: "precheck" })} />
      <ScreensEntry ws={ws} />
    </>
  );

  let body: ReactNode = null;
  if (view === "home") body = <HomeView ws={ws} />;
  else if (view === "ping") body = <PingView ws={ws} />;
  else if (view === "topology") body = (
      <Suspense fallback={<p className="p-2 text-xs text-slate-400">{t("common.loading")}</p>}>
        <TopologyView ws={ws} />
      </Suspense>
    );
  else if (view === "diag") body = <DiagnosticsView ws={ws} />;
  else if (view === "health") body = <HealthView ws={ws} />;
  else body = <ControlView ws={ws} scope={scope} role={role} onDirty={setDirty} guarded={guarded} />;

  // RC.4 D1: the event page is immersive: no navigation, no Workspace
  // switcher, no product title (the way back is its own header button).
  if (view === "event") return <EventView ws={ws} />;
  const timeVisible = view !== "home" && view !== "admin" && view !== "health";
  return (
    <TimeProvider>
      <div className="flex min-h-screen flex-col">
        <header className="sticky top-0 z-30 border-b border-bg-3 bg-bg-1/95 backdrop-blur">
          <div className="flex items-center gap-2 px-3 py-1.5">
            {!wide ? (
              <button type="button" className="inline-flex h-8 w-8 items-center justify-center rounded text-slate-300 hover:bg-bg-2" onClick={() => setMenu((m) => !m)} aria-label={t("proto.nav.menu")} aria-expanded={menu} data-testid="nav-menu">
                {menu ? <X className="h-4 w-4" aria-hidden /> : <Menu className="h-4 w-4" aria-hidden />}
              </button>
            ) : null}
            {workspaces.data && workspaces.data.length > 0 && ws ? (
              <Select testId="workspace-select" label={t("common.selectWorkspace")} value={ws} onValueChange={changeWs} options={workspaces.data.map((w) => ({ value: w.id, label: w.name || w.id }))} />
            ) : (
              <span className="text-xs text-slate-400">{workspaces.isLoading ? t("common.loading") : t("common.noWorkspaces")}</span>
            )}
            {wide ? navButtons : null}
            <div className="ml-auto flex min-w-0 items-center gap-2">
              {oneRow && timeVisible ? <TimePicker /> : null}
              {oneRow ? (
                <>
                  {alerts}
                  {pages}
                </>
              ) : null}
              <Select testId="language-select" label={t("common.language")} value={i18n.language} onValueChange={changeLanguage} className="min-w-[5.5rem]" options={LANGUAGES.map((l: Language) => ({ value: l, label: t(`common.languages.${l}`) }))} />
              {role ? (
                <span className="hidden sm:inline-flex">
                  <Badge testId="role-badge">{t(`common.roles.${role}` as "common.roles.viewer")}</Badge>
                </span>
              ) : null}
              <span className="hidden text-xs text-slate-400 md:inline" data-testid="signed-in">
                {t("common.signedInAs", { name: session.data?.username ?? "" })}
              </span>
              <Button size="sm" variant="ghost" data-testid="logout" onClick={guarded(() => logout.mutate())} aria-label={t("common.signOut")}>
                <LogOut className="h-3.5 w-3.5" aria-hidden />
                <span className="hidden lg:inline">{t("common.signOut")}</span>
              </Button>
            </div>
          </div>
          {!oneRow ? (
            <div className="flex flex-wrap items-center gap-2 border-t border-bg-3 px-3 py-1">
              {alerts}
              {wide ? pages : null}
              {timeVisible ? (
                <div className="ml-auto">
                  <TimePicker compact={!wide} />
                </div>
              ) : null}
            </div>
          ) : null}
          {!wide && menu ? (
            <div className="grid gap-2 border-t border-bg-3 px-3 py-2">
              {navButtons}
              {pages ? <div className="flex flex-wrap gap-2 border-t border-bg-3 pt-2">{pages}</div> : null}
            </div>
          ) : null}
        </header>
        <main className="w-full min-w-0 flex-1 p-2">{body}</main>
      </div>
    </TimeProvider>
  );
}

// RC.4 D1: the immersive event page (the referees' view): the applied
// stage (D-R01: the same source as the fullscreen screen and the Kiosk),
// the way back to the console and the event name, nothing else. Choosing
// the layout and positions happens in 管理 → 本场布局. The pre-check
// (#/event?mode=precheck) opens from the console's top bar; in the live
// view its result shows in the seats' states.
function EventView({ ws }: { ws?: string }) {
  const route = useHashRoute();
  const stage = useStage(ws);
  const configured = findLayout(stage.data?.stage_layout)?.id ?? null;
  const precheck = route.params.get("mode") === "precheck";
  return (
    <div className="flex h-screen flex-col overflow-hidden max-md:h-auto max-md:min-h-screen max-md:overflow-visible" data-testid="view-event" data-configured={configured ?? ""}>
      <TimeProvider locked>
        {precheck ? (
          <div className="flex min-h-0 flex-1 flex-col gap-1 p-1.5">
            <div className="flex items-center gap-2 px-1">
              <EventLead href="#/event" />
              <span className="truncate font-semibold text-slate-100">{stage.data?.workspace_name}</span>
            </div>
            <div className="min-h-0 flex-1 overflow-auto">
              <ReadinessBoard ws={ws} />
            </div>
          </div>
        ) : (
          <TournamentScreen ws={ws} lead={<EventLead />} />
        )}
      </TimeProvider>
    </div>
  );
}
