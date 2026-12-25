import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import i18n, { startLanguage, isLanguage, type Language } from "@/i18n";
import { api, ApiError, setCsrf, type Preferences, type Principal } from "./api";
import { languageAsked } from "./screen";

export function useSession() {
  return useQuery({
    queryKey: ["session"],
    queryFn: async () => {
      try {
        return await api<Principal>("GET", "/api/v2/auth/session");
      } catch (e) {
        if (e instanceof ApiError && e.status === 401) return null;
        throw e;
      }
    },
  });
}

// Everybody may watch; what changes something, or shows what is not for
// everybody, needs an account. undefined while that is being asked.
export function useSignedIn(): boolean | undefined {
  const s = useSession();
  return s.data === undefined ? undefined : s.data !== null;
}

export function roleFor(p: Principal | null | undefined, ws: string | undefined): string | null {
  if (!p) return null;
  if (p.bindings.some((b) => b.role === "admin" && !b.workspace_id)) return "admin";
  return p.bindings.find((b) => b.workspace_id === ws)?.role ?? null;
}

// The stored preference wins over the language of this browser
// (FRONTEND-CONTRACT 4.4).
export function usePreferences(enabled: boolean) {
  const q = useQuery({ queryKey: ["preferences"], enabled, queryFn: () => api<Preferences>("GET", "/api/v2/me/preferences") });
  useEffect(() => {
    if (!q.data) return;
    const lng: Language = languageAsked(window.location) ?? (isLanguage(q.data.language) ? q.data.language : startLanguage());
    if (i18n.language !== lng) void i18n.changeLanguage(lng);
  }, [q.data]);
  return q;
}

export function useSetPreferences() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (u: Partial<Preferences>) => api<Preferences>("PUT", "/api/v2/me/preferences", u),
    onSuccess: (p) => qc.setQueryData(["preferences"], p),
  });
}

export function useLogin() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (c: { username: string; password: string }) => api<{ principal: Principal; csrf_token: string }>("POST", "/api/v2/auth/login", c),
    onSuccess: (r) => {
      setCsrf(r.csrf_token);
      // A new principal never sees the previous user's cached data (the
      // session query itself stays: the shell observes it).
      const others = { predicate: (q: { queryKey: readonly unknown[] }) => q.queryKey[0] !== "session" };
      void qc.cancelQueries(others);
      qc.removeQueries(others);
      qc.setQueryData(["session"], r.principal);
    },
  });
}

export function useLogout() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api<void>("POST", "/api/v2/auth/logout"),
    onSettled: async () => {
      setCsrf(null);
      // An answer from before the sign-out must not bring the user back.
      await qc.cancelQueries({ queryKey: ["session"] });
      // The session query is kept (set to null) so every observer of it
      // goes on as a visitor; everything else is dropped.
      qc.setQueryData(["session"], null);
      const others = { predicate: (q: { queryKey: readonly unknown[] }) => q.queryKey[0] !== "session" };
      void qc.cancelQueries(others);
      qc.removeQueries(others);
    },
  });
}
