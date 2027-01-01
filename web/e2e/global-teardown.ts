import type { Server } from "node:http";
import { existsSync, readFileSync, rmSync } from "node:fs";
import { STATE } from "./global-setup";
import { HAS_EXTERNAL_BASE } from "./server";

export default async function globalTeardown() {
  if (HAS_EXTERNAL_BASE) return;
  (globalThis as { fakeProm?: Server }).fakeProm?.close();
  if (!existsSync(STATE)) return;
  const { pid, dir } = JSON.parse(readFileSync(STATE, "utf8")) as { pid: number; dir: string };
  try {
    process.kill(pid, "SIGTERM");
  } catch {
    /* already gone */
  }
  await new Promise((r) => setTimeout(r, 500));
  rmSync(dir, { recursive: true, force: true });
  rmSync(STATE, { force: true });
}
