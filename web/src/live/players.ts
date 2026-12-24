// The published players view: per seat of the applied layout, its port and
// the addresses found there.

export interface PlayerEntry {
  address?: string;
  mac?: string;
  status: string;
  position?: string;
  position_reasons?: string[];
  ping_key?: string;
  ping_state?: string;
  loss?: number | null;
  probed?: boolean;
}

export interface PlayerSeat {
  team: number;
  seat: number;
  status: string;
  seat_port?: { device: string; if_index: number; origin?: string };
  // What the seat port negotiated, while it is up and the switch says so.
  link?: { speed_mbps?: number; half_duplex?: boolean; slow?: boolean };
  // The port of a spare switch with another PC on it.
  other_port?: { device: string; if_index: number };
  entries: PlayerEntry[];
}

export interface PlayersView {
  layout: { id: string; team_size: number };
  rows: number[][];
  teams: { team: number; seats: PlayerSeat[]; counts: Record<string, number> }[];
  discovery: string;
}

// Seats with a PC on both switches: the one shown, and the other.
export function doubleSeats(view: PlayersView | null | undefined): { team: number; seat: number; device?: string; other: string }[] {
  return (view?.teams ?? []).flatMap((x) => x.seats.flatMap((s) => (s.other_port ? [{ team: x.team, seat: s.seat, device: s.seat_port?.device, other: s.other_port.device }] : [])));
}

// A seat can work on a bad cable: its port then negotiates less than
// 1 Gbit/s or half duplex. A hint for the operator, never a seat state.
export interface SlowSeat {
  team: number;
  seat: number;
  half: boolean;
  mbps?: number;
  device?: string;
}

export function slowSeats(view: PlayersView | null | undefined): SlowSeat[] {
  return (view?.teams ?? []).flatMap((x) =>
    x.seats
      .filter((s) => s.link?.half_duplex || s.link?.slow)
      .map((s) => ({ team: x.team, seat: s.seat, half: !!s.link?.half_duplex, mbps: s.link?.speed_mbps, device: s.seat_port?.device })),
  );
}
