import { useInfiniteQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";

// V2.1 switch logs (Refs #231): GET /syslog, newest first, paged by the
// oldest id read. A metrics read; without identity-value rights the source
// and addresses in the text arrive tokenised and the API refuses filtering
// by source or searching the text, so the page offers neither.

export interface SyslogMessage {
  id: number;
  received_at: string;
  source: string;
  severity: number;
  text: string;
}

export interface SyslogStatus {
  receiver: {
    listening?: string;
    error?: string;
    received: number;
    accepted: number;
    unknown_source: number;
    unknown_sources?: string[] | null;
  };
  store: { written: number; dropped: number; queued: number };
  tracker_dropped: number;
}

export interface SyslogPage {
  messages: SyslogMessage[] | null;
  status: SyslogStatus;
}

export interface SyslogFilter {
  q: string;
  severity: number | null;
  source: string;
  // The moment around which to look, in seconds; without: the newest.
  at?: number;
}

// How far around a moment the logs are listed, in seconds.
export const LOG_AROUND = 300;

export const SYSLOG_PAGE = 200;

export function syslogPath(ws: string, f: SyslogFilter, before?: number): string {
  const p = new URLSearchParams();
  if (f.q.trim()) p.set("q", f.q.trim());
  if (f.severity !== null) p.set("severity", String(f.severity));
  if (f.source.trim()) p.set("source", f.source.trim());
  if (f.at) {
    p.set("start", new Date((f.at - LOG_AROUND) * 1000).toISOString());
    p.set("end", new Date((f.at + LOG_AROUND) * 1000).toISOString());
  }
  if (before) p.set("before", String(before));
  p.set("limit", String(SYSLOG_PAGE));
  return `/api/v2/workspaces/${encodeURIComponent(ws)}/syslog?${p.toString()}`;
}

// The next page starts below the oldest id read; a short page is the end.
export function nextBefore(page: SyslogPage): number | undefined {
  const m = page.messages ?? [];
  return m.length === SYSLOG_PAGE ? m[m.length - 1]?.id : undefined;
}

export function useSyslog(ws: string | undefined, f: SyslogFilter) {
  return useInfiniteQuery({
    queryKey: ["syslog", ws, f.q.trim(), f.severity, f.source.trim(), f.at ?? 0],
    enabled: !!ws,
    retry: false,
    // The newest page follows new messages; older pages are read on demand.
    refetchInterval: f.at && Date.now() / 1000 > f.at + LOG_AROUND ? false : 10_000,
    initialPageParam: 0,
    getNextPageParam: (last: SyslogPage) => nextBefore(last),
    queryFn: ({ pageParam, signal }) => api<SyslogPage>("GET", syslogPath(ws ?? "", f, pageParam || undefined), undefined, signal),
  });
}

// Syslog severities 0..7 (RFC 5424), lower is worse; SEVERITY_KEYS names
// each for its translation.
export const SEVERITIES = [0, 1, 2, 3, 4, 5, 6, 7] as const;
export const SEVERITY_KEYS = ["emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"] as const;
type SeverityKey = (typeof SEVERITY_KEYS)[number];
// A message without a PRI part has severity -1 ("none"): it is not an
// emergency and is never shown red.
export const severityKey = (s: number): `proto.diag.logs.sev.${SeverityKey | "none"}` =>
  s < 0 ? "proto.diag.logs.sev.none" : `proto.diag.logs.sev.${SEVERITY_KEYS[Math.min(Math.trunc(s), 7)] ?? "debug"}`;
const severityTone = (s: number): string =>
  s < 0 ? "text-slate-400" : s <= 3 ? "text-state-critical" : s === 4 ? "text-state-degraded" : s === 5 ? "text-slate-200" : "text-slate-400";

// A port that came up is good news, whatever severity the switch gives it.
export const logTone = (m: SyslogMessage): string => (/changed state to up\W*$/i.test(m.text) ? "text-slate-300" : severityTone(m.severity));
