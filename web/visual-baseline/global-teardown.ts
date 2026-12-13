import type { Server } from "node:http";
import { existsSync, readFileSync, rmSync } from "node:fs";
import { STATE } from "./global-setup";

export default async function globalTeardown() {
  (globalThis as { vbProm?: Server }).vbProm?.close();
  if (!existsSync(STATE)) return;
  const { pids, dir } = JSON.parse(readFileSync(STATE, "utf8")) as { pids: number[]; dir: string };
  for (const pid of pids) {
    try {
      process.kill(pid, "SIGTERM");
    } catch {
      /* already gone */
    }
  }
  await new Promise((r) => setTimeout(r, 500));
  if (!process.env.VB_KEEP) rmSync(dir, { recursive: true, force: true });
  rmSync(STATE, { force: true });
}
