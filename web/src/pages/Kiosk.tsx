import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { KeyRound, WifiOff } from "lucide-react";
import { Button } from "@/components/ui/button";
import { api, setCsrf, type Principal } from "@/lib/api";
import { KIOSK_SCREENS, kioskFailure, kioskRetryDelay, kioskScreen, type KioskFailure, type KioskScreen, type ScreenAddress } from "@/lib/kiosk";
import { useSession } from "@/lib/session";
import { cn } from "@/lib/utils";
import { isLanguage } from "@/i18n";
import { useLive } from "@/live/live";
import { useStage } from "@/live/tournament";
import { ScaleContext, useScreenScale } from "@/proto/scale";
import { TimeProvider } from "@/proto/time";
import { TournamentScreen } from "@/proto/views/Bigscreen";
import { InfraWall } from "@/proto/views/InfraWall";
import { PingView } from "@/proto/views/Ping";

export const SCREEN_LABEL = { tournament: "proto.event.openTournament", infra: "proto.event.openInfra", ping: "proto.event.openPing" } as const satisfies Record<KioskScreen, string>;

// The kiosk token travels in the URL fragment (never sent to the server or
// logged by proxies) and is removed from the address bar after reading.
export function kioskToken(): string | null {
  const m = /^#kiosk=([A-Za-z0-9_\-.~]+)$/.exec(window.location.hash);
  if (!m) return null;
  history.replaceState(null, "", window.location.pathname + window.location.search);
  return m[1] ?? null;
}

// C11: the big screen's language is its own configuration (bigscreen
// projection), never an operator's preference.
// at: opened by a short address, which stays usable: the page signs itself
// in again whenever its session is gone, until the code is revoked.
export function KioskPage({ token, at }: { token?: string; at?: ScreenAddress }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const session = useSession();
  const [attempt, setAttempt] = useState(0);
  const [retryAt, setRetryAt] = useState<number | null>(null);
  const exchange = useMutation({
    mutationFn: (credential: { token: string } | { code: string }) => api<{ principal: Principal; csrf_token: string }>("POST", "/api/v2/auth/kiosk", credential),
    onSuccess: (r) => {
      setAttempt(0);
      setCsrf(r.csrf_token);
      qc.setQueryData(["session"], r.principal);
      // What failed for want of a session is read again now.
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== "session" });
    },
  });
  // Somebody signed in here as a user decides first: the screen would sign
  // them out.
  const [agreed, setAgreed] = useState(false);
  const user = at && !agreed && session.data?.kind === "user" ? session.data : null;
  const mine = session.data?.kind === "kiosk" && (!at || session.data.screen_code === at.code);
  useEffect(() => {
    if (token && exchange.isIdle) exchange.mutate({ token });
  }, [token, exchange]);
  useEffect(() => {
    if (at && !session.isLoading && !user && !mine && (exchange.isIdle || exchange.isSuccess)) exchange.mutate({ code: at.code });
  }, [at, session.isLoading, user, mine, exchange]);
  // A refused credential stays refused; a busy or unreachable server is
  // retried with back-off (a screen on site recovers without anyone).
  const exchangeFailure = kioskFailure(exchange.error);
  useEffect(() => {
    if ((!token && !at) || !exchangeFailure || exchangeFailure === "invalid") {
      setRetryAt(null);
      return;
    }
    const delay = kioskRetryDelay(attempt);
    setRetryAt(Date.now() + delay);
    const id = setTimeout(() => {
      setAttempt((a) => a + 1);
      exchange.reset();
    }, delay);
    return () => clearTimeout(id);
    // exchange.reset is stable; submittedAt marks each new failed attempt.
  }, [token, at, exchangeFailure, exchange.submittedAt]);
  const ws = mine ? session.data?.bindings[0]?.workspace_id : undefined;
  const kind = kioskScreen(at?.screen ?? null, session.data?.screens);
  // The infrastructure and Ping screens grow with the display, as in the
  // console.
  const scale = useScreenScale(!!ws && !!kind && kind !== "tournament");
  // D-R04: the same stage projection as every tournament screen (refetched,
  // so an Apply reaches the Kiosk without a reload); seats from the
  // Kiosk-safe tournament projection. No sample data, no addresses on any
  // of the screens.
  const screen = useStage(ws);
  useEffect(() => {
    const l = screen.data?.language;
    if (isLanguage(l) && i18n.language !== l) void i18n.changeLanguage(l);
  }, [screen.data, i18n]);
  // A session that ends later (expired or revoked credential) is the same
  // case as a refused link. The stream says so at once: ask who we are, and
  // a short address then tries its code again.
  const screenFailure = kioskFailure(screen.error);
  const ended = useLive(ws).phase === "denied" || screenFailure === "invalid";
  useEffect(() => {
    if (at && ended) void qc.invalidateQueries({ queryKey: ["session"] });
  }, [at, ended, qc]);
  if (user) return <SignedInNotice name={user.username ?? ""} onOpen={() => setAgreed(true)} />;
  const failure = exchangeFailure ?? (screenFailure === "invalid" ? "invalid" : !screen.data ? screenFailure : null);
  if (failure && !(failure !== "invalid" && screen.data)) return <KioskNotice failure={failure} retryAt={retryAt} code={!!at} />;
  if (at && ws && !kind) return <ScreenChoice code={at.code} screens={session.data?.screens ?? []} />;
  // The big screen: read only (the kiosk principal cannot write, enforced
  // by the server), LIVE only, in the screen's configured language.
  return (
    <div
      className={cn("flex h-screen flex-col overflow-hidden", kind === "infra" || kind === "ping" ? "overflow-y-auto" : "max-md:overflow-y-auto [@media(max-height:500px)]:overflow-y-auto")}
      data-testid="kiosk"
      data-screen={kind ?? "tournament"}
    >
      {screen.data ? (
        // RC.4 D1: the event name only (in the screen header): no way back,
        // no controls.
        <div className={kind === "infra" || kind === "ping" ? undefined : "md:min-h-0 md:flex-1"} data-testid="kiosk-screen" data-language={screen.data.language}>
          <TimeProvider locked>
            <ScaleContext.Provider value={scale}>
              {kind === "ping" ? <PingView ws={ws} screen /> : kind === "infra" ? <InfraWall ws={ws} title={screen.data.workspace_name} /> : <TournamentScreen ws={ws} kiosk />}
            </ScaleContext.Provider>
          </TimeProvider>
        </div>
      ) : (
        <p className="p-6 text-sm text-slate-400">{t("common.loading")}</p>
      )}
    </div>
  );
}

// One code for several screens: pick what this window shows.
function ScreenChoice({ code, screens }: { code: string; screens: string[] }) {
  const { t } = useTranslation();
  return (
    <div className="flex h-screen flex-col items-center justify-center gap-4 p-8" data-testid="kiosk-choice">
      {KIOSK_SCREENS.filter((s) => screens.includes(s)).map((s) => (
        <a key={s} href={`/s/${code}/${s}`} className="w-full max-w-md rounded border border-bg-3 bg-bg-1 p-5 text-center text-xl text-slate-100 hover:bg-bg-2" data-testid={`kiosk-choice-${s}`}>
          {t(SCREEN_LABEL[s])}
        </a>
      ))}
    </div>
  );
}

function SignedInNotice({ name, onOpen }: { name: string; onOpen: () => void }) {
  const { t } = useTranslation();
  return (
    <div className="flex h-screen flex-col items-center justify-center gap-4 p-8 text-center" data-testid="kiosk-signed-in">
      <p className="text-lg text-slate-100">{t("kiosk.signedIn", { name })}</p>
      <div className="flex flex-wrap justify-center gap-2">
        <Button onClick={onOpen} data-testid="kiosk-open">
          {t("kiosk.openAnyway")}
        </Button>
        <Button variant="outline" asChild>
          <a href="/">{t("kiosk.toConsole")}</a>
        </Button>
      </div>
    </div>
  );
}

// The full-screen notice a Kiosk shows instead of the screen: large enough
// to read from across the hall, and saying what to do about it.
function KioskNotice({ failure, retryAt, code }: { failure: KioskFailure; retryAt: number | null; code?: boolean }) {
  const { t } = useTranslation();
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, []);
  const invalid = failure === "invalid";
  const Icon = invalid ? KeyRound : WifiOff;
  const left = retryAt ? Math.max(0, Math.ceil((retryAt - now) / 1000)) : null;
  return (
    <div className="flex h-screen flex-col items-center justify-center gap-4 p-8 text-center" data-testid="kiosk-notice" data-failure={failure} role="alert">
      <Icon className={invalid ? "h-16 w-16 text-state-degraded" : "h-16 w-16 text-slate-400"} aria-hidden />
      <p className="text-[clamp(20px,2.2vw,64px)] font-semibold text-slate-100">{invalid ? t(code ? "kiosk.codeTitle" : "kiosk.invalidTitle") : t(failure === "busy" ? "kiosk.rateLimited" : "kiosk.offline")}</p>
      {invalid ? <p className="max-w-3xl text-[clamp(14px,1.2vw,36px)] text-slate-400">{t(code ? "kiosk.codeHint" : "kiosk.invalidHint")}</p> : null}
      {!invalid && left !== null ? (
        <p className="text-[clamp(12px,0.9vw,28px)] tabular-nums text-slate-500" data-testid="kiosk-retry">
          {t("kiosk.retryIn", { s: left })}
        </p>
      ) : null}
    </div>
  );
}
