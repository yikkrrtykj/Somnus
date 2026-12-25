import { expect, test } from "@playwright/test";
import { distinctAPs, splitDevices, type WirelessDevice } from "../src/live/wireless";

const d = (address: string, x: Partial<WirelessDevice>): WirelessDevice => ({ address, mac: "", team: 0, seat: 0, state: "unknown", rtt_ms: null, loss: null, connected: null, name: "", ap: "", ssid: "", signal_dbm: null, band: "", ...x });

test("WiFi devices: here while it answers or the controller lists it; players first", () => {
  const { here, gone } = splitDevices([
    d("10.0.2.1", { state: "up" }),
    d("10.0.2.2", { state: "down" }),
    d("10.0.2.3", { state: "down", connected: true }), // a sleeping phone does not answer
    d("10.0.2.4", { state: "up", team: 2, seat: 1 }),
    d("10.0.2.5", { state: "degraded", team: 1, seat: 5 }),
    d("10.0.2.6", { connected: false }),
  ]);
  expect(here.map((x) => x.address)).toEqual(["10.0.2.5", "10.0.2.4", "10.0.2.1", "10.0.2.3"]);
  expect(gone.map((x) => x.address)).toEqual(["10.0.2.2", "10.0.2.6"]);
});

test("an AP listed twice is one on the map, the one that is online", () => {
  const ap = (name: string, address: string, online: boolean) => ({ name, address, online });
  const list = [ap("stage", "10.0.9.2", false), ap("stage", "10.0.9.2", true), ap("stage", "10.0.9.2", false), ap("hall", "10.0.9.2", false)];
  expect(distinctAPs(list)).toEqual([ap("stage", "10.0.9.2", true), ap("hall", "10.0.9.2", false)]);
});
