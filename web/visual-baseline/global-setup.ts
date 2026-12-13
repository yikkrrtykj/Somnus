import { writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { startScenarioProm } from "./scenario-prom";
import { BASE, STAGES, applyStage, signIn, startServer } from "./harness";

export const STATE = join(tmpdir(), "monitor-vb-state.json");

export default async function globalSetup() {
  (globalThis as { vbProm?: unknown }).vbProm = await startScenarioProm();
  const { procs, dir, hostKey } = startServer();
  writeFileSync(STATE, JSON.stringify({ pids: procs.map((p) => p.pid), dir, hostKey }));
  const deadline = Date.now() + 60_000;
  for (;;) {
    try {
      if ((await fetch(`${BASE}/healthz`)).ok) break;
    } catch {
      /* not listening yet */
    }
    if (Date.now() > deadline) throw new Error("server did not start");
    await new Promise((r) => setTimeout(r, 200));
  }
  await applyStage(await signIn(), STAGES[0]!);
}
