// The time on the server. Every time stamp and end of validity on a page is
// the server's; the clock of the PC in front of it may be minutes off (a rented
// notebook), which must not make current data look expired. Every answer says
// the time it was sent at (Date, in whole seconds) and arrives a little later,
// so the furthest one is the closest. How far it was is kept for a while only:
// the clocks drift, and that of the server may be set back.
const KEEP_MS = 120_000;

let current = -Infinity;
let before = -Infinity;
let since = 0;

// Told when the clock is found to be off, not of every small correction: a
// page that is opened judges by its PC until the first answer.
const listeners = new Set<() => void>();
export function onClockSet(f: () => void): () => void {
  listeners.add(f);
  return () => listeners.delete(f);
}

// heard takes the time the server says, in Unix ms; mono is the running time
// of this page, which nobody sets.
export function heard(serverMs: number, mono = performance.now()) {
  if (!Number.isFinite(serverMs)) return;
  const was = serverNow(mono);
  if (mono - since > KEEP_MS) {
    before = current;
    current = -Infinity;
    since = mono;
  }
  current = Math.max(current, serverMs - mono);
  if (Math.abs(serverNow(mono) - was) > 1_500) for (const f of listeners) f();
}

// heardFrom reads the time off an answer.
export function heardFrom(r: Response) {
  heard(Date.parse(r.headers.get("Date") ?? ""));
}

// serverNow is that of this PC until the server has answered.
export function serverNow(mono = performance.now()): number {
  const ahead = Math.max(current, before);
  return Number.isFinite(ahead) ? mono + ahead : Date.now();
}
