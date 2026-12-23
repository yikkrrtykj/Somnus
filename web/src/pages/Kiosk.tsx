import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { KeyRound, WifiOff } from "lucide-react";
import { api, setCsrf, type Principal } from "@/lib/api";
import { kioskFailure, kioskRetryDelay, kioskScreen, readKioskLink, type KioskFailure } from "@/lib/kiosk";
import { useSession } from "@/lib/session";
import { cn } from "@/lib/utils";
import { isLanguage } from "@/i18n";
import { useStage } from "@/live/tournament";
import { ScaleContext, useScreenScale } from "@/proto/scale";
import { TimeProvider, useHashRoute } from "@/proto/time";
import { TournamentScreen } from "@/proto/views/Bigscreen";
import { InfraWall } from "@/proto/views/InfraWall";
import { PingView } from "@/proto/views/Ping";

// The kiosk token travels in the URL fragment (never sent to the server or
// logged by proxies) and is removed from the address bar after reading;
// which screen it opens stays there, so a reload shows the same one.
export function kioskToken(): string | null {
  const link = readKioskLink(window.location.hash);
  if (!link) return null;
  history.replaceState(null, "", window.location.pathname + window.location.search + (link.screen ? `#/screen/${link.screen}` : ""));
  return link.token;
}

// C11: the big screen's language is its own configuration (bigscreen
// projection), never an operator's preference.
export function KioskPage({ token }: { token?: string }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const session = useSession();
  const [attempt, setAttempt] = useState(0);
  const [retryAt, setRetryAt] = useState<number | null>(null);
  const exchange = useMutation({
    mutationFn: (tk: string) => api<{ principal: Principal; csrf_token: string }>("POST", "/api/v2/auth/kiosk", { token: tk }),
    onSuccess: (r) => {
      setCsrf(r.csrf_token);
      qc.setQueryData(["session"], r.principal);
    },
  });
  useEffect(() => {
    if (token && exchange.isIdle) exchange.mutate(token);
  }, [token, exchange]);
  // A refused credential stays refused; a busy or unreachable server is
  // retried with back-off (a screen on site recovers without anyone).
  const exchangeFailure = kioskFailure(exchange.error);
  useEffect(() => {
    if (!token || !exchangeFailure || exchangeFailure === "invalid") {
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
  }, [token, exchangeFailure, exchange.submittedAt]);
  const ws = session.data?.kind === "kiosk" ? session.data.bindings[0]?.workspace_id : undefined;
  const kind = kioskScreen(useHashRoute().path, session.data?.screens);
  // The infrastructure and Ping screens grow with the display, as in the
  // console.
  const scale = useScreenScale(!!ws && kind !== "tournament");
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
  // case as a refused link.
  const screenFailure = kioskFailure(screen.error);
  const failure = exchangeFailure ?? (screenFailure === "invalid" ? "invalid" : !screen.data ? screenFailure : null);
  if (failure && !(failure !== "invalid" && screen.data)) return <KioskNotice failure={failure} retryAt={retryAt} />;
  // The big screen: read only (the kiosk principal cannot write, enforced
  // by the server), LIVE only, in the screen's configured language.
  return (
    <div className={cn("flex h-screen flex-col overflow-hidden", kind === "tournament" ? "max-md:overflow-y-auto" : "overflow-y-auto")} data-testid="kiosk" data-screen={kind}>
      {screen.data ? (
        // RC.4 D1: the event name only (in the screen header): no way back,
        // no controls.
        <div className={kind === "tournament" ? "md:min-h-0 md:flex-1" : undefined} data-testid="kiosk-screen" data-language={screen.data.language}>
          <TimeProvider locked>
            <ScaleContext.Provider value={scale}>
              {kind === "tournament" ? <TournamentScreen ws={ws} kiosk /> : kind === "ping" ? <PingView ws={ws} screen /> : <InfraWall ws={ws} title={screen.data.workspace_name} />}
            </ScaleContext.Provider>
          </TimeProvider>
        </div>
      ) : (
        <p className="p-6 text-sm text-slate-400">{t("common.loading")}</p>
      )}
    </div>
  );
}

// The full-screen notice a Kiosk shows instead of the screen: large enough
// to read from across the hall, and saying what to do about it.
function KioskNotice({ failure, retryAt }: { failure: KioskFailure; retryAt: number | null }) {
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
      <p className="text-[clamp(20px,2.2vw,64px)] font-semibold text-slate-100">{invalid ? t("kiosk.invalidTitle") : t(failure === "busy" ? "kiosk.rateLimited" : "kiosk.offline")}</p>
      {invalid ? <p className="max-w-3xl text-[clamp(14px,1.2vw,36px)] text-slate-400">{t("kiosk.invalidHint")}</p> : null}
      {!invalid && left !== null ? (
        <p className="text-[clamp(12px,0.9vw,28px)] tabular-nums text-slate-500" data-testid="kiosk-retry">
          {t("kiosk.retryIn", { s: left })}
        </p>
      ) : null}
    </div>
  );
}
