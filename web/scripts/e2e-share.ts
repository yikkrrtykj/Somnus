// The browser test files of one of several machines, evenly by how long they
// take: node scripts/e2e-share.ts <machine> <machines>. Every file of e2e/ goes
// to exactly one machine; one that is not listed counts as short.
import { readdirSync } from "node:fs";

// Seconds on a GitHub runner (Dec 30, 2026), those over 5 s.
const SECONDS: Record<string, number> = {
  "d-views": 200, "ui-r2-config": 151, "event-windows": 120, "rc4-apply-measure": 78, "event-layouts": 72, "infra-beat": 69, "event-ping": 69,
  "event-beat": 61, "prom-down": 60, "rc4-event": 34, "dhcp-ssh": 34, "event-band": 16, "topo-names": 15, "cr05": 11, "port-pages": 12, "c12": 10,
  "ux-rc3-views": 9, "lan-access": 9, "alerts": 9, "snmp-reader": 8,
};

export function share(files: string[], machines: number): string[][] {
  const cost = (f: string) => SECONDS[f.replace(".spec.ts", "")] ?? 3;
  const out = Array.from({ length: machines }, () => ({ s: 0, files: [] as string[] }));
  for (const f of [...files].sort((a, b) => cost(b) - cost(a) || a.localeCompare(b))) {
    const least = out.reduce((a, b) => (b.s < a.s ? b : a));
    least.files.push(f);
    least.s += cost(f);
  }
  return out.map((m) => m.files.sort());
}

const [machine, machines] = process.argv.slice(2).map(Number);
const all = readdirSync(new URL("../e2e", import.meta.url)).filter((f) => f.endsWith(".spec.ts"));
const mine = machines ? share(all, machines)[(machine ?? 0) - 1] : undefined;
if (!mine?.length) {
  console.error("usage: e2e-share.ts <machine> <machines>");
  process.exit(1);
}
console.log(mine.map((f) => `e2e/${f}`).join("\n"));
