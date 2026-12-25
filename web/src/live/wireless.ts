import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";

// The devices in the wireless ranges (GET /wireless-devices). team and seat
// are 0 unless the device's MAC is the one of a seat.
export interface WirelessDevice {
  address: string;
  mac: string;
  team: number;
  seat: number;
  state: "up" | "degraded" | "down" | "unknown";
  rtt_ms: number | null;
  loss: number | null;
  // The controller lists it now; null while the controller does not say.
  connected: boolean | null;
  name: string;
  ap: string;
  ssid: string;
  signal_dbm: number | null;
  // 2.4, 5 or 6 (GHz), "" when not known.
  band: string;
}

export interface WirelessView {
  configured: boolean;
  controller: { state: "none" | "reading" | "ok" | "error"; reason?: string };
  devices: WirelessDevice[];
}

export function useWirelessDevices(ws: string | undefined) {
  return useQuery({
    queryKey: ["wireless-devices", ws],
    enabled: !!ws,
    refetchInterval: 5000,
    queryFn: ({ signal }) => api<WirelessView>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/wireless-devices`, undefined, signal),
  });
}

// A device is here while it answers or the controller lists it. The gateway
// keeps the address of one that left for hours, so the rest is only
// "was here". Players first, then by address as the server ordered them.
export function splitDevices(all: WirelessDevice[]): { here: WirelessDevice[]; gone: WirelessDevice[] } {
  const here: WirelessDevice[] = [];
  const gone: WirelessDevice[] = [];
  for (const d of all) (d.connected === true || d.state === "up" || d.state === "degraded" ? here : gone).push(d);
  const seat = (d: WirelessDevice) => (d.team ? d.team * 100 + d.seat : Infinity);
  const known = (a: WirelessDevice, b: WirelessDevice) => (seat(a) === seat(b) ? 0 : seat(a) - seat(b));
  return { here: here.sort(known), gone: gone.sort(known) };
}

export interface AccessPoint {
  name: string;
  model: string;
  address: string;
  state: "up" | "degraded" | "down" | "unknown"; // Ping
  online: boolean; // to the controller
  rtt_ms: number | null;
  clients: number;
  uptime_seconds: number | null;
  // busy: the share of time the channel is in use, by anybody.
  radios: { band: string; channel: number; busy: number | null; clients: number }[];
  device_id: string;
  device: string;
  port_id: string;
  port: string;
}

// apID is what an AP is told by where its MAC is not shown.
export const apID = (a: Pick<AccessPoint, "name" | "address">) => `${a.name}|${a.address}`;

// distinctAPs leaves out an AP that is listed twice, as the controller does
// with one that was set up again: the one that is online counts.
export function distinctAPs<T extends Pick<AccessPoint, "name" | "address" | "online">>(list: T[]): T[] {
  const by = new Map<string, T>();
  for (const a of list) if (a.online || !by.has(apID(a))) by.set(apID(a), a);
  return [...by.values()];
}

export interface APList {
  controller: WirelessView["controller"];
  aps: AccessPoint[];
  trend: { at: string; clients: number }[];
}

export function useAccessPoints(ws: string | undefined) {
  return useQuery({
    queryKey: ["access-points", ws],
    enabled: !!ws,
    refetchInterval: 15_000,
    queryFn: ({ signal }) => api<APList>("GET", `/api/v2/workspaces/${encodeURIComponent(ws ?? "")}/access-points`, undefined, signal),
  });
}

// A signal this weak makes a phone slow whatever the channel does.
export const WEAK_DBM = -75;
export const isWeak = (d: Pick<WirelessDevice, "signal_dbm">) => d.signal_dbm !== null && d.signal_dbm <= WEAK_DBM;

// weakFirst keeps the order of the rest.
export const weakFirst = (list: WirelessDevice[]) => [...list].sort((a, b) => (isWeak(a) ? (a.signal_dbm ?? 0) : 0) - (isWeak(b) ? (b.signal_dbm ?? 0) : 0));
