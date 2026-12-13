import { appendFileSync } from "node:fs";
import { createServer, type Server } from "node:http";

// Visual baseline only (Refs #191): a deterministic stand-in for the
// Prometheus HTTP query API the real binary reads. It is NOT field evidence:
// every series is synthetic and registered by scenarios.ts.
//
// Unlike the E2E fake (web/e2e/fakeprom.ts) it is a generic registry: each
// registered series has its full label set and a value generator; a raw
// range selector {__name__=~"a|b",job="j",label=~"x|y"}[Ns] returns every
// registered series whose labels satisfy all matchers, with samples at the
// series step inside the window. query_range answers the WAN rate
// expression from the same series' rate generator.
//
// A control endpoint (POST /__control) switches scenario overrides for the
// capture driver: per-address profiles (down, slow, lossy), stale sources
// (no samples newer than 10 minutes), a source error (HTTP 503) and empty
// results.

export type Gen = (t: number) => number | null;
export interface Def {
  labels: Record<string, string>;
  step: number;
  /** address used by control overrides (down/slow/lossy/stale) */
  addr?: string;
  /** workspace the series belongs to (stale/error scoped per workspace) */
  ws: string;
  gen: Gen;
  /** bits per second, for WAN rate() query_range */
  rate?: (t: number) => number;
}

export interface Control {
  profiles: Record<string, "down" | "slow" | "lossy" | "good">;
  staleWs: string[];
  staleAddrs: string[];
  errorWs: string[];
  emptyWs: string[];
  /** when the current overrides were set (seconds): a "down" WAN port freezes its counters here */
  since?: number;
}

export const control: Control = { profiles: {}, staleWs: [], staleAddrs: [], errorWs: [], emptyWs: [] };
const defs: Def[] = [];

export function register(d: Def) {
  defs.push(d);
}

/** Adds labels to the series of one job/address, as the real file_sd
 * publication does once the product has assigned an id (custom-ping:
 * instance and custom_id become the target's custom_id). */
export function relabel(job: string, addr: string, extra: Record<string, string>): number {
  let n = 0;
  for (const d of defs) if (d.labels.job === job && d.labels.target_ip === addr) { Object.assign(d.labels, extra); n++; }
  return n;
}

export function registered(): number {
  return defs.length;
}

interface Matcher {
  label: string;
  op: string;
  test: (v: string) => boolean;
}

function unquote(s: string): string {
  return JSON.parse(`"${s}"`) as string;
}

function parseMatchers(body: string): Matcher[] {
  const out: Matcher[] = [];
  const re = /([a-zA-Z_][a-zA-Z0-9_]*)\s*(=~|!~|!=|=)\s*"((?:[^"\\]|\\.)*)"/g;
  for (let m = re.exec(body); m; m = re.exec(body)) {
    const label = m[1] as string;
    const op = m[2] as string;
    let v = unquote(m[3] ?? "");
    if (op === "=" || op === "!=") {
      out.push({ label, op, test: op === "=" ? (x) => x === v : (x) => x !== v });
      continue;
    }
    let flags = "";
    const ci = /^\(\?i:(.*)\)$/s.exec(v);
    if (ci) {
      v = ci[1] ?? "";
      flags = "i";
    }
    const rx = new RegExp(`^(?:${v})$`, flags);
    out.push({ label, op, test: op === "=~" ? (x) => rx.test(x) : (x) => !rx.test(x) });
  }
  return out;
}

function matches(d: Def, ms: Matcher[]): boolean {
  return ms.every((m) => m.test(d.labels[m.label] ?? ""));
}

// Samples the generator honours the control overrides through the address.
function value(d: Def, t: number): number | null {
  return d.gen(t);
}

const STALE_AGE = 600;

function isStale(d: Def): boolean {
  return control.staleWs.includes(d.ws) || (d.addr !== undefined && control.staleAddrs.includes(d.addr));
}

type Series = { metric: Record<string, string>; values: [number, string][] };

function raw(q: string, at: number): Series[] | "error" {
  const sel = /\{([^}]*)\}\[(\d+)s\]\s*$/.exec(q);
  if (!sel) return [];
  const ms = parseMatchers(sel[1] ?? "");
  const win = Number(sel[2]);
  const hit = defs.filter((d) => matches(d, ms));
  if (hit.some((d) => control.errorWs.includes(d.ws))) return "error";
  const out: Series[] = [];
  for (const d of hit) {
    if (control.emptyWs.includes(d.ws)) continue;
    const end = isStale(d) ? at - STALE_AGE : at;
    const values: [number, string][] = [];
    for (let t = Math.floor(end / d.step) * d.step; t > at - win; t -= d.step) {
      const v = value(d, t);
      if (v !== null) values.unshift([t, String(v)]);
    }
    if (values.length) out.push({ metric: d.labels, values });
  }
  return out;
}

function range(q: string, start: number, end: number, step: number): Series[] | "error" {
  const inner = /rate\(\{([^}]*)\}\[\d+s\]\)/.exec(q);
  if (!inner) return [];
  const ms = parseMatchers(inner[1] ?? "");
  const hit = defs.filter((d) => d.rate && matches(d, ms));
  if (hit.some((d) => control.errorWs.includes(d.ws))) return "error";
  const out: Series[] = [];
  for (const d of hit) {
    if (control.emptyWs.includes(d.ws)) continue;
    const last = isStale(d) ? end - STALE_AGE : end;
    const values: [number, string][] = [];
    for (let t = start; t <= last; t += step) values.push([t, String(d.rate?.(t) ?? 0)]);
    const { __name__: _n, ...metric } = d.labels;
    out.push({ metric, values });
  }
  return out;
}

export function startFakeProm(port: number): Promise<Server> {
  const srv = createServer((req, res) => {
    let body = "";
    req.on("data", (c: Buffer) => (body += c.toString()));
    req.on("end", () => {
      const url = new URL(req.url ?? "/", "http://x");
      res.setHeader("Content-Type", "application/json");
      if (url.pathname === "/__control") {
        if (req.method === "POST") Object.assign(control, { profiles: {}, staleWs: [], staleAddrs: [], errorWs: [], emptyWs: [], since: Date.now() / 1000 }, JSON.parse(body || "{}"));
        res.end(JSON.stringify(control));
        return;
      }
      const form = new URLSearchParams(req.method === "POST" ? body : url.search);
      const q = form.get("query") ?? "";
      if (process.env.VB_PROM_LOG) appendFileSync(process.env.VB_PROM_LOG, `${url.pathname} ${q}\n`);
      const now = Date.now() / 1000;
      let result: Series[] | "error" = [];
      if (url.pathname === "/api/v1/query") {
        result = /\[\d+s\]\s*$/.test(q) ? raw(q, Number(form.get("time") ?? now)) : [];
      } else if (url.pathname === "/api/v1/query_range") {
        result = range(q, Number(form.get("start")), Number(form.get("end")), Number(form.get("step")) || 60);
      } else {
        res.statusCode = 404;
        res.end(JSON.stringify({ status: "error", errorType: "not_found", error: "not found" }));
        return;
      }
      if (result === "error") {
        res.statusCode = 503;
        res.end(JSON.stringify({ status: "error", errorType: "unavailable", error: "visual baseline: simulated source error" }));
        return;
      }
      res.end(JSON.stringify({ status: "success", data: { resultType: "matrix", result } }));
    });
  });
  return new Promise((ok) => srv.listen(port, "127.0.0.1", () => ok(srv)));
}
