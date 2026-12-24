import { expect, test } from "@playwright/test";
import { doubleSeats, slowSeats, type PlayerSeat, type PlayersView } from "../src/live/players";

// The hint "seats on a slow port" of the latency tool (no browser).

const seat = (n: number, link?: PlayerSeat["link"]): PlayerSeat => ({ team: 7, seat: n, status: "online", seat_port: { device: "stage-a", if_index: n }, link, entries: [] });
const view = (seats: PlayerSeat[]): PlayersView => ({ layout: { id: "match-5v5", team_size: 5 }, rows: [[7]], teams: [{ team: 7, seats, counts: {} }], discovery: "arp_fdb" });

test("slow seats: less than 1 Gbit/s or half duplex, never a normal or unknown link", () => {
  expect(slowSeats(null)).toEqual([]);
  expect(slowSeats(view([seat(1), seat(2, { speed_mbps: 1000 }), seat(3, { speed_mbps: 100 })]))).toEqual([]);
  expect(slowSeats(view([seat(1, { speed_mbps: 100, slow: true }), seat(2, { speed_mbps: 1000 }), seat(3, { half_duplex: true })]))).toEqual([
    { team: 7, seat: 1, half: false, mbps: 100, device: "stage-a" },
    { team: 7, seat: 3, half: true, mbps: undefined, device: "stage-a" },
  ]);
});

test("seats with a PC on both switches: the switch in use and the other one", () => {
  expect(doubleSeats(null)).toEqual([]);
  expect(doubleSeats(view([seat(1), { ...seat(2), other_port: { device: "spare-a", if_index: 2 } }]))).toEqual([{ team: 7, seat: 2, device: "stage-a", other: "spare-a" }]);
});
