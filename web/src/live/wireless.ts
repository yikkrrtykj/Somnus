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
