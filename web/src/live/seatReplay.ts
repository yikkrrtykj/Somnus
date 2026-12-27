import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type { HistorySeries } from "./history";
import type { TimelineEntry } from "./incidents";
import type { SyslogMessage } from "./syslog";

// One seat as it was at a moment (GET /seat-replay): the device that was
// there, the way from its port to the Internet lines and the game servers,
// and what was recorded in the minutes around. The server decides what is
// wrong; the page shows it.

// A nil figure is not known, never zero.
export interface PingFigures {
  probes: number;
  loss: number | null; // 0..1
  rtt_ms: number | null; // the median
  max_ms: number | null;
}

export interface PortFigures {
  up: boolean | null; // false: it was down at some moment of the period
  in_bps: number | null;
  out_bps: number | null;
  errors: number | null;
  discards: number | null;
}

// Before the moment, the minute of it, and after it; null when that is not
// over yet or was not read.
export type Periods<T> = [T | null, T | null, T | null];
export type Bad = "" | "degraded" | "critical";

export interface ReplayPing {
  key: string; // of its curve, empty when the reader cannot open it
  every_s: number;
  periods: Periods<PingFigures>;
  bad_rtt: [Bad, Bad, Bad];
  bad_loss: [Bad, Bad, Bad];
  // When the device was not there: these pings do not count.
  off?: { from: string; to: string }[];
}

export interface ReplayPort {
  device_id: string;
  port_id: string;
  port: string;
  description?: string;
  peer?: string;
  peer_port?: string;
  speed_mbps: number | null;
  every_s: number;
  periods: Periods<PortFigures>;
  bad: [Bad, Bad, Bad];
}

export interface ReplayRate {
  every_s: number;
  periods: Periods<{ in_bps: number | null; out_bps: number | null }>;
}

export type HopKind = "player" | "switch" | "core" | "firewall" | "line" | "server";

export interface Hop {
  id: string;
  kind: HopKind;
  name: string;
  address?: string;
  device_id?: string;
  active?: boolean; // the firewall unit that was in charge
  ping: ReplayPing | null;
  // Why there is no latency.
  reason?: "no_probe" | "no_data" | "failed";
  // The ports that lead on: of a switch towards the core.
  ports?: ReplayPort[];
  rate?: ReplayRate;
}

export interface SeatDevice {
  ip: string;
  mac?: string;
  network: "wired" | "wireless";
  from: string;
  to: string; // empty: still there
}

export interface Finding {
  hop: string; // Hop.id, or "" for the seat itself
  kind: "lost" | "loss" | "slow" | "port_down" | "errors" | "discards" | "speed" | "busy";
  bad: Bad;
  port?: string;
  from: string;
  to: string;
  value: number | null;
}

export interface SeatReplay {
  team: number;
  seat: number;
  at: string;
  from: string;
  to: string;
  device: SeatDevice | null;
  // Who else had the seat on that day, the newest first.
  devices: SeatDevice[];
  access: ReplayPort | null;
  hops: Hop[];
  // Whether the way is the one of the moment, or of now because the records
  // begin later.
  way: "then" | "now" | "unknown";
  findings: Finding[];
  events: TimelineEntry[];
  logs: SyslogMessage[] | null; // null: only for who is signed in
  logs_more: boolean;
  missing: string[];
}

// How far around the moment is read, in seconds.
export const AROUND = 300;

const iso = (s: number) => new Date(s * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");

export function useSeatReplay(ws: string | undefined, team: number, seat: number, at: number) {
  return useQuery<SeatReplay>({
    queryKey: ["seat-replay", ws, team, seat, at],
    enabled: !!ws && team > 0 && seat > 0 && at > 0,
    retry: false,
    // The minutes after a recent moment are still coming in.
    refetchInterval: (q) => (q.state.data && Date.parse(q.state.data.to) < Date.parse(q.state.data.at) + AROUND * 1000 ? 15_000 : false),
    queryFn: ({ signal }) => api<SeatReplay>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/seat-replay?team=${team}&seat=${seat}&at=${iso(at)}`, undefined, signal),
  });
}

// counted is the course without the pings that do not count: a device that is
// unplugged has no loss.
export function counted(s: HistorySeries | undefined, off: ReplayPing["off"]): HistorySeries | undefined {
  if (!s || !off?.length) return s;
  const spans = off.map((o) => [Date.parse(o.from), Date.parse(o.to)] as const);
  const gone = (at: string) => spans.some(([a, b]) => Date.parse(at) >= a && Date.parse(at) <= b);
  return { ...s, segments: s.segments.map((g) => ({ ...g, points: g.points?.map((p) => (gone(p.at) ? { ...p, valid: false } : p)) })) };
}

export const replayHref = (team: number, seat: number, at?: number) => `#/diag?tool=replay&team=${team}&seat=${seat}${at ? `&at=${Math.floor(at)}` : ""}`;
