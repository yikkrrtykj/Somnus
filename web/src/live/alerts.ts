import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { useSignedIn } from "@/lib/session";

// V2.0-E E3: alert events and Feishu notification deliveries. Reading is a
// metrics read; a test notification is a configuration write (Admin /
// Operator) and in shadow mode is recorded but never sent.

export type AlertCategory =
  | "infra"
  | "player_ping" // retired: only in events stored before it was
  | "ap_icmp"
  | "ap_controller"
  | "isp_bandwidth"
  | "wan_data"
  | "device_resource"
  | "port_traffic"
  | "network";

export interface AlertEvent {
  id: string;
  key: string;
  category: AlertCategory;
  subject: string;
  detail: Record<string, string> | null;
  problem_since: string;
  opened_at: string;
  resolved_at: string | null;
  resolution: "recovered" | "withdrawn" | null;
  phase?: "pending" | "firing" | "recovering" | "";
  // When somebody said that they look after it.
  acked_at: string | null;
  // The state of its card, "" without one.
  delivery: NotificationDelivery["state"] | "";
}

export interface NotificationDelivery {
  id: string;
  event_id: string | null;
  kind: "firing" | "resolved" | "test" | "report";
  channel: "feishu";
  state:
    | "pending"
    | "sending"
    | "sent"
    | "failed"
    | "uncertain"
    | "suppressed_shadow"
    | "suppressed_disabled"
    | "suppressed_lifecycle"
    | "suppressed_target_changed"
    | "suppressed_muted";
  attempts: number;
  next_attempt_at: string | null;
  last_error: string | null;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface AlertsResponse {
  events: AlertEvent[];
  status: {
    shadow_mode: boolean;
    // "on", or why the server sends nothing whatever the page says.
    sending: "on" | "shadow" | "disabled" | "held";
    stats: {
      sent: number;
      failed: number;
      uncertain?: number;
      suppressed: number;
      persist_failures?: number;
      fired: number;
      resolved: number;
    };
  };
}

// The server lists open events first, newest first, and at most limit
// (500 at the most).
export function useAlerts(ws: string | undefined, limit = 50) {
  return useQuery({
    queryKey: ["alerts", ws, limit],
    enabled: !!ws,
    refetchInterval: 5000,
    queryFn: ({ signal }) =>
      api<AlertsResponse>(
        "GET",
        `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/alerts?limit=${limit}`,
        undefined,
        signal,
      ),
  });
}

// Where and when a message was sent is for who is signed in.
export function useDeliveries(ws: string | undefined) {
  const signedIn = useSignedIn();
  return useQuery({
    queryKey: ["deliveries", ws],
    enabled: !!ws && signedIn === true,
    refetchInterval: 5000,
    queryFn: ({ signal }) =>
      api<{ deliveries: NotificationDelivery[]; shadow_mode: boolean }>(
        "GET",
        `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/notifications/deliveries?limit=20`,
        undefined,
        signal,
      ),
  });
}

export function useNotifyTest(ws: string | undefined) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      api<NotificationDelivery>(
        "POST",
        `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/notifications/test`,
      ),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ["deliveries", ws] }),
  });
}

// useNotifyResume lets a server on restored data send again.
export function useNotifyResume(ws: string | undefined) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      api<{ sending: string }>(
        "POST",
        `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/notifications/resume`,
      ),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["alerts", ws] }),
  });
}

// SiteRecord is something that happened and is no alert.
export interface SiteRecord {
  at: string;
  kind: "new_device" | "moved" | "config_changed" | "restarted" | "ap_channel" | "ap_restarted" | "ap_upgraded";
  subject: string;
  device_id?: string;
  from?: string;
  to?: string;
  port_id?: string;
  text?: string;
}

export interface AlertHistory {
  events: AlertEvent[];
  records: SiteRecord[];
}

const iso = (s: number) => new Date(s * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");
const base = (ws?: string) => `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}`;

// Everything in [from, to] (Unix seconds): the alerts that were open then,
// and the other records.
export function useAlertHistory(ws: string | undefined, [from, to]: [number, number]) {
  return useQuery<AlertHistory>({
    queryKey: ["alert-history", ws, to - from, from, to],
    enabled: !!ws && to > from,
    retry: false,
    placeholderData: (old, prev) => (prev?.queryKey[1] === ws && prev?.queryKey[2] === to - from ? old : undefined),
    queryFn: ({ signal }) => api<AlertHistory>("GET", `${base(ws)}/alert-history?start=${iso(from)}&end=${iso(to)}`, undefined, signal),
  });
}

export interface Mute {
  id: string;
  scope: "all" | "category" | "device" | "alert";
  value: string;
  label: string;
  reason: string;
  created_at: string;
  until: string;
}

export function useMutes(ws: string | undefined) {
  return useQuery({
    queryKey: ["alert-mutes", ws],
    enabled: !!ws,
    refetchInterval: 15_000,
    queryFn: async ({ signal }) => (await api<{ mutes: Mute[] }>("GET", `${base(ws)}/alert-mutes`, undefined, signal)).mutes,
  });
}

export function useAlertActions(ws: string | undefined) {
  const qc = useQueryClient();
  const again = (...keys: string[]) => () => {
    for (const k of keys) void qc.invalidateQueries({ queryKey: [k, ws] });
  };
  return {
    mute: useMutation({ mutationFn: (m: Pick<Mute, "scope" | "value" | "label" | "reason"> & { minutes: number }) => api<Mute>("POST", `${base(ws)}/alert-mutes`, m), onSuccess: again("alert-mutes") }),
    unmute: useMutation({ mutationFn: (id: string) => api("DELETE", `${base(ws)}/alert-mutes/${encodeURIComponent(id)}`), onSuccess: again("alert-mutes") }),
    ack: useMutation({ mutationFn: (a: { id: string; acked: boolean }) => api("PUT", `${base(ws)}/alerts/${encodeURIComponent(a.id)}/ack`, { acked: a.acked }), onSuccess: again("alert-history", "alerts") }),
  };
}

// Offline alerts are the ones that say that something did not answer.
// An Internet line, not a device.
export const isLine = (e: Pick<AlertEvent, "category" | "detail">) => e.category === "infra" && e.detail?.class === "isp";

export const isOffline = (e: Pick<AlertEvent, "category" | "detail">) => e.category === "ap_icmp" || e.category === "ap_controller" || (e.category === "infra" && e.detail?.class !== "wan_data");

export interface Lane {
  subject: string;
  bars: { from: number; to: number; offline: boolean }[];
  // Seconds without an answer in the period, overlaps counted once.
  offline: number;
}

// lanes: the alerts of a period per device, the longest outage first.
export function lanes(events: AlertEvent[], [from, to]: [number, number]): Lane[] {
  const by = new Map<string, Lane>();
  for (const e of events) {
    const a = Math.max(from, Date.parse(e.problem_since) / 1000);
    const b = Math.min(to, e.resolved_at ? Date.parse(e.resolved_at) / 1000 : to);
    if (!(b >= a)) continue;
    const l = by.get(e.subject) ?? { subject: e.subject, bars: [], offline: 0 };
    l.bars.push({ from: a, to: b, offline: isOffline(e) });
    by.set(e.subject, l);
  }
  for (const l of by.values()) {
    l.bars.sort((x, y) => x.from - y.from);
    let end = -Infinity;
    for (const b of l.bars) {
      if (!b.offline) continue;
      l.offline += Math.max(0, b.to - Math.max(b.from, end));
      end = Math.max(end, b.to);
    }
  }
  return [...by.values()].sort((x, y) => y.offline - x.offline || y.bars.length - x.bars.length || x.subject.localeCompare(y.subject, undefined, { numeric: true }));
}
