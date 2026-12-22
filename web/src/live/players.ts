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
  entries: PlayerEntry[];
}

export interface PlayersView {
  layout: { id: string; team_size: number };
  rows: number[][];
  teams: { team: number; seats: PlayerSeat[]; counts: Record<string, number> }[];
  discovery: string;
}
