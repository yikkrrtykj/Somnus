import { Suspense, lazy, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Activity, Gauge, LogOut, Menu, Network, Radar, Shield, Stethoscope, Trophy, X } from "lucide-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Workspace } from "@/lib/api";
import { inLanguage, languageAsked, movedTo, screenAt } from "@/lib/screen";
import { setVisitorLanguage, setVisitorWorkspace, visitorWorkspace } from "@/lib/visitor";
import { roleFor, useLogout, usePreferences, useSession, useSetPreferences } from "@/lib/session";
import { LANGUAGES, isLanguage, startLanguage, type Language } from "@/i18n";
import { Account } from "@/components/Account";
import { BrandIcon } from "@/components/Brand";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import { ErrorText } from "@/components/ErrorText";
import { FollowVersion, NewVersion, PageError, useNewVersion } from "@/components/PageError";
import { AlertsEntry } from "@/components/TopEntries";
import { TopSearch } from "@/components/TopSearch";
import { SignIn } from "@/pages/Login";
import { ScreenPage, screenDomains } from "@/pages/Screen";
import { ask, AskHost } from "@/components/Ask";
import { limitDomains, onRevoked, reconnect } from "@/live/live";
import { reload, reloadSoon } from "@/lib/version";
import { cn } from "@/lib/utils";
import { leaveQuestion } from "@/lib/questions";
import { consoleScale, ScaleContext, useScreenScale } from "@/proto/scale";
import { parseRange, TimeProvider, useHashRoute } from "@/proto/time";
import { TimePicker } from "@/proto/ui";
import { InfraWall } from "@/proto/views/InfraWall";
import { PingView } from "@/proto/views/Ping";
import { EventLead, TournamentScreen } from "@/proto/views/Bigscreen";
import { findLayout } from "@/live/layouts";
import { useStage } from "@/live/tournament";
import { ControlView } from "@/proto/views/Control";
import { HealthView } from "@/proto/views/Health";
import { DiagnosticsView } from "@/proto/views/Diagnostics";
import { DeviceView } from "@/proto/views/Device";
import { ReportPage } from "@/proto/views/Incidents";

// Cytoscape is only needed on the topology view: a separate chunk keeps the
// first load small. It is still served from the embedded bundle (offline).
const TopologyView = lazy(() => import("@/proto/views/Topology").then((m) => ({ default: m.TopologyView })));

type View = "event" | "infra" | "ping" | "topology" | "diag" | "admin" | "health";
const VIEWS: { id: View; icon: typeof Activity }[] = [
  { id: "infra", icon: Gauge },
  { id: "event", icon: Trophy },
  { id: "ping", icon: Activity },
  { id: "topology", icon: Network },
  { id: "diag", icon: Stethoscope },
  { id: "admin", icon: Shield },
  { id: "health", icon: Radar },
];

// RC.4 G2: who made it, tiny, bottom right, under
// nothing interactive (pointer events pass through). Not over a report; the
// bar of the configuration has its own above it (Config.tsx).
function Byline() {
  const { t } = useTranslation();
  return (
    <span className="pointer-events-none print:hidden [body:has([data-testid=report])_&]:hidden max-md:[body:has([data-testid=seat-replay])_&]:hidden fixed bottom-0.5 right-1.5 z-50 [body:has([data-testid=config-change-bar])_&]:hidden select-none text-xs leading-none text-[#6E6E6E]" data-testid="byline" aria-hidden>
      {t("common.byline")}
    </span>
  );
}

export function App() {
  return (
    <>
      <AppBody />
      <AskHost />
      <Byline />
    </>
  );
}

function AppBody() {
  const { t } = useTranslation();
  const [moved] = useState(() => movedTo(window.location.pathname, window.location.hash));
  const [screen] = useState(() => {
    const kind = screenAt(window.location.pathname);
    if (kind) limitDomains(screenDomains(kind, window.location.hash));
    return kind;
  });
  const session = useSession();
  // Who reads changed (signed in, signed out, session over): what the pages
  // hold came with the rights of before.
  const who = session.data === undefined ? undefined : (session.data?.id ?? "");
  const last = useRef(who);
  useEffect(() => {
    if (last.current !== undefined && last.current !== who) reconnect();
    last.current = who;
  }, [who]);
  useEffect(() => {
    if (moved) window.location.replace(moved);
  }, [moved]);
  // An address inside the console typed or followed while it is open.
  useEffect(() => {
    const on = () => {
      const to = movedTo(window.location.pathname, window.location.hash);
      if (to) window.location.replace(to);
    };
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  if (moved) return null;
  if (screen)
    return (
      <>
        <FollowVersion />
        <ScreenPage kind={screen} />
      </>
    );
  if (session.isLoading) return <p className="p-6 text-sm text-slate-400">{t("common.loading")}</p>;
  if (session.error) return (
    <div className="p-6">
      <ErrorText error={session.error} />
    </div>
  );
  return <Shell />;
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
  // Watching needs no account. Signed in, the language and the Workspace
  // are the account's; otherwise this browser remembers them.
  const signedIn = !!session.data;
  const prefs = usePreferences(signedIn);
  const setPrefs = useSetPreferences();
  const logout = useLogout();
  const qc = useQueryClient();
  const route = useHashRoute();
  const wide = useMinWidth(1280);
  const [menu, setMenu] = useState(false);
  const workspaces = useQuery({ queryKey: ["workspaces"], queryFn: ({ signal }) => api<Workspace[]>("GET", "/api/workspaces", undefined, signal) });
  // UI state lives here: a language switch re-renders text only and never
  // resets the Workspace, view or any page state.
  const [ws, setWs] = useState<string>();
  // dirty: the configuration page holds unsaved draft text.
  const [dirty, setDirty] = useState(false);

  // A session that ended is asked for again, and the page goes on as a
  // visitor's; not while unsaved text would be lost with it.
  const unsaved = useRef(dirty);
  unsaved.current = dirty;
  useEffect(() => {
    onRevoked(() => {
      if (!unsaved.current) void qc.invalidateQueries({ queryKey: ["session"] });
    });
    return () => onRevoked(() => undefined);
  }, [qc]);

  // The stored Workspace is restored only once preferences have settled
  // (success or failure): choosing the first Workspace before the
  // preference arrives would override it.
  const settled = !signedIn || prefs.isFetched;
  // Everybody sees every running Workspace; an account starts with one it
  // has a part in.
  const own = useCallback((list: Workspace[]) => list.find((w) => roleFor(session.data, w.id)), [session.data]);
  useEffect(() => {
    if (!workspaces.data?.length || !settled) return;
    // Signing out may leave one that only the account could see.
    if (ws && (signedIn || workspaces.data.some((w) => w.id === ws))) return;
    const stored = signedIn ? prefs.data?.current_workspace : visitorWorkspace();
    setWs((workspaces.data.find((w) => w.id === stored) ?? own(workspaces.data) ?? workspaces.data[0])?.id);
  }, [workspaces.data, prefs.data, settled, signedIn, ws, own]);
  // Signing in on the page goes to the account's own Workspace, unless one
  // was picked before: that is the one this is about, and the account
  // keeps it.
  const picked = useRef(false);
  const adopted = useRef(signedIn);
  useEffect(() => {
    if (!signedIn) adopted.current = false;
    else if (!adopted.current && prefs.isFetched && workspaces.data) {
      adopted.current = true;
      const stored = workspaces.data.find((w) => w.id === prefs.data?.current_workspace)?.id;
      const theirs = roleFor(session.data, ws) ? ws : own(workspaces.data)?.id;
      if (ws && stored !== ws) {
        if (picked.current) setPrefs.mutate({ current_workspace: ws });
        else if (stored ?? theirs) setWs(stored ?? theirs);
      }
      picked.current = false;
    }
  }, [signedIn, session.data, own, prefs.isFetched, prefs.data, workspaces.data, ws, setPrefs]);

  // A big screen opened in this browser starts with the same one.
  useEffect(() => {
    if (ws) setVisitorWorkspace(ws);
  }, [ws]);

  const role = roleFor(session.data, ws);
  // A new installation has no event yet: an administrator starts with one,
  // and nobody else has anything to watch.
  const none = workspaces.data?.length === 0 && (role === "admin" || !signedIn);
  useEffect(() => {
    if (none && route.path !== "/admin") route.go("/admin");
  }, [none, route]);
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
  const guarded = (fn: () => void) => async () => {
    if (dirty && !(await ask(leaveQuestion(t)))) return;
    setDirty(false);
    fn();
  };
  // The page of one device belongs to the topology in the navigation.
  const device = route.path === "/device";
  const scale = useScreenScale(route.path !== "/event" && route.path !== "/report", consoleScale);
  const view: View = device ? "topology" : ((VIEWS.find((v) => `/${v.id}` === route.path)?.id ?? "infra") as View);
  // The pages that hang on a wall take a new version by themselves; on the
  // others somebody may be filling something in.
  const newVersion = useNewVersion();
  const watched = view === "infra" || view === "event";
  useEffect(() => (newVersion && watched ? reloadSoon() : undefined), [newVersion, watched]);
  // Permissions are enforced by the server per request (roles); a page the
  // role may not read shows its denied state, the navigation hides nothing.
  const go = (v: View) =>
    guarded(() => {
      setMenu(false);
      route.go(`/${v}`);
    })();

  // A page whose address asks for a language is shown in it, and so is what
  // is opened from there; elsewhere the reader's own applies again.
  const asked = languageAsked(window.location);
  const theirs = signedIn && isLanguage(prefs.data?.language) ? prefs.data.language : undefined;
  const account = useRef(theirs);
  account.current = theirs;
  // was: the language the page before asked for; chose: picked on the page.
  const was = useRef<string | null>(null);
  const chose = useRef(false);
  useEffect(() => {
    const lang = asked ?? (was.current && !chose.current ? (account.current ?? startLanguage()) : null);
    was.current = asked;
    chose.current = false;
    if (lang && i18n.language !== lang) void i18n.changeLanguage(lang);
  }, [asked, i18n]);
  useEffect(() => {
    if (!asked) return;
    const on = (e: Event) => {
      const a = e.target instanceof Element ? e.target.closest('a[href^="#/"]') : null;
      if (a) a.setAttribute("href", inLanguage(a.getAttribute("href") ?? "", asked));
    };
    const events = ["pointerdown", "click"] as const;
    for (const n of events) document.addEventListener(n, on, true);
    return () => events.forEach((n) => document.removeEventListener(n, on, true));
  }, [asked]);

  const changeLanguage = (l: string) => {
    // Chosen on the page: the address no longer asks for another one.
    if (asked) {
      chose.current = true;
      const q = new URLSearchParams(route.params);
      q.delete("lang");
      const s = q.toString();
      history.replaceState(null, "", `#${route.path}${s ? `?${s}` : ""}`);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    }
    void i18n.changeLanguage(l);
    if (signedIn) setPrefs.mutate({ language: l });
    else setVisitorLanguage(l);
  };
  const remember = (id: string) => {
    if (signedIn) setPrefs.mutate({ current_workspace: id });
    else picked.current = true;
  };
  const changeWs = (id: string) =>
    guarded(() => {
      setWs(id);
      remember(id);
    })();

  // The list of events and the import open another one, with its draft.
  const openWs = (id: string, draft?: string) =>
    guarded(() => {
      setWs(id);
      remember(id);
      route.go("/admin", { mod: "event", draft });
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
            "inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded px-2 text-sm",
            view === id ? "bg-bg-3 text-slate-50" : "text-slate-400 hover:bg-bg-2 hover:text-slate-200",
          )}
        >
          <Icon className="h-3.5 w-3.5 min-[1280px]:max-[1599px]:hidden" aria-hidden />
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
  const search = (
    <TopSearch
      ws={ws}
      go={(href) =>
        guarded(() => {
          setMenu(false);
          window.location.hash = inLanguage(href, languageAsked(window.location));
        })()
      }
    />
  );

  let body: ReactNode = null;
  if (view === "infra") body = <InfraWall ws={ws} framed />;
  else if (view === "ping") body = <PingView ws={ws} />;
  else if (device) body = <DeviceView key={route.params.get("id")} ws={ws} />;
  else if (view === "topology") body = (
      <Suspense fallback={<p className="p-2 text-xs text-slate-400">{t("common.loading")}</p>}>
        <TopologyView ws={ws} />
      </Suspense>
    );
  else if (view === "diag") body = <DiagnosticsView ws={ws} />;
  else if (view === "health") body = <HealthView ws={ws} />;
  else if (!signedIn) body = <SignIn />;
  else body = <ControlView ws={ws} scope={scope} role={role} onDirty={setDirty} onOpenWorkspace={openWs} />;

  // RC.4 D1: the event page is immersive: no navigation, no Workspace
  // switcher, no product title (the event name is the way back).
  if (view === "event") return <EventView ws={ws} />;
  // A saved report is a document, not a page of the console.
  if (route.path === "/report") return <ReportPage ws={route.params.get("ws") ?? ws} id={route.params.get("id") ?? ""} />;
  // The alerts have their own, longer periods, and the replay its moment.
  const timeVisible = view !== "infra" && view !== "admin" && view !== "health" && !(view === "diag" && ["alerts", "replay", "logs"].includes(route.params.get("tool") ?? ""));
  return (
    <TimeProvider initial={parseRange(route.params.get("range"))}>
      <ScaleContext.Provider value={scale}>
      <div className="flex min-h-screen flex-col">
        <header className="sticky top-0 z-30 border-b border-bg-3 bg-bg-1" data-testid="top-bar">
          <div className="flex items-center gap-2 px-3 py-1.5" data-testid="top-row-1">
            <button type="button" className="flex shrink-0 items-center gap-2 rounded pr-1 font-semibold text-slate-50 hover:text-white" onClick={() => go("infra")} data-testid="brand" title={t("proto.nav.home")} aria-label={`${t("common.appName")} ${t("proto.nav.home")}`}>
              <BrandIcon size={22} />
              <span className="hidden text-lg leading-none sm:inline">{t("common.appName")}</span>
            </button>
            {!wide ? (
              <button type="button" className="inline-flex h-8 w-8 items-center justify-center rounded text-slate-300 hover:bg-bg-2" onClick={() => setMenu((m) => !m)} aria-label={t("proto.nav.menu")} aria-expanded={menu} data-testid="nav-menu">
                {menu ? <X className="h-4 w-4" aria-hidden /> : <Menu className="h-4 w-4" aria-hidden />}
              </button>
            ) : null}
            {workspaces.data && workspaces.data.length > 0 && ws ? (
              <Select testId="workspace-select" label={t("common.selectWorkspace")} value={ws} onValueChange={changeWs} className="min-w-[5rem] max-w-[16rem] border-transparent" options={workspaces.data.map((w) => ({ value: w.id, label: w.name || w.id }))} />
            ) : (
              <span className="text-xs text-slate-400">{workspaces.isLoading ? t("common.loading") : t("common.noWorkspaces")}</span>
            )}
            {wide ? navButtons : null}
            <div className="ml-auto flex shrink-0 items-center gap-2 min-[1280px]:max-[1365px]:gap-0.5">
              {wide ? (
                <>
                  {search}
                  {alerts}
                </>
              ) : null}
              <Select testId="language-select" label={t("common.language")} value={i18n.language} onValueChange={changeLanguage} className="min-w-[5.5rem] border-transparent max-sm:min-w-0" options={LANGUAGES.map((l: Language) => ({ value: l, label: t(`common.languages.${l}`) }))} />
              {role ? (
                <span className="hidden sm:inline-flex min-[1280px]:max-[1599px]:hidden">
                  <Badge testId="role-badge">{t(`common.roles.${role}` as "common.roles.viewer")}</Badge>
                </span>
              ) : null}
              {signedIn ? (
                <>
                  <Account name={session.data?.username ?? ""} />
                  <Button size="sm" variant="ghost" data-testid="logout" onClick={guarded(() => logout.mutate())} aria-label={t("common.signOut")}>
                    <LogOut className="h-3.5 w-3.5" aria-hidden />
                    <span className="hidden lg:inline">{t("common.signOut")}</span>
                  </Button>
                </>
              ) : null}
            </div>
          </div>
          {/* The time has a row of its own: it is longer for a past period. */}
          {!wide || timeVisible ? (
            <div className="flex flex-wrap items-center gap-2 border-t border-bg-3 px-3 py-1" data-testid="top-row-2">
              {wide ? null : alerts}
              {wide ? null : search}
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
            </div>
          ) : null}
          {newVersion && !watched ? <NewVersion onReload={guarded(reload)} /> : null}
        </header>
        <main className={cn("w-full min-w-0 flex-1", view === "infra" ? "flex flex-col" : view === "admin" ? "flex flex-col px-2 pt-2" : "p-2")}>
          {/* A page that fails leaves the navigation usable. */}
          <PageError key={`${scope}|${view}`}>{body}</PageError>
        </main>
      </div>
      </ScaleContext.Provider>
    </TimeProvider>
  );
}

// RC.4 D1: the immersive event page (the referees' view): the applied
// stage (D-R01: the same source as the big screen),
// the event name (the way back to the console), nothing else. Choosing
// the layout and positions happens in the event page of the configuration.
function EventView({ ws }: { ws?: string }) {
  const stage = useStage(ws);
  const configured = findLayout(stage.data?.stage_layout)?.id ?? null;
  return (
    <div className="flex h-screen flex-col overflow-y-auto overflow-x-hidden max-md:h-auto max-md:min-h-screen max-md:overflow-visible" data-testid="view-event" data-configured={configured ?? ""}>
      <TimeProvider locked>
        <TournamentScreen ws={ws} lead={<EventLead />} />
      </TimeProvider>
    </div>
  );
}
