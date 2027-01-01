import { useEffect, useState, useSyncExternalStore } from "react";
import { ApiError, api } from "@/lib/api";
import { onClockSet, serverNow } from "@/lib/clock";

// 2.0-D D1: the unified live snapshot of a Workspace (GET /live) kept
// current by its event stream (GET /stream, SSE). One store per Workspace
// is shared by every component of the page, and a page nobody sees has none
// (park); the stream reconnects with
// Last-Event-ID (the browser does) or, after a refused connection, with a
// bounded back-off. Credentials are the session cookie only (never in the
// URL). A domain the reader may not read is absent: "denied", never empty.

export interface DomainState<T = unknown> {
  available: boolean;
  version: number;
  config_generation: number;
  computed_at?: string;
  valid_until?: string;
  expired: boolean;
  body?: T;
}

export interface LiveSnapshot {
  workspace_id: string;
  seq: number;
  event_id: string;
  composed_at: string;
  domains: Record<string, DomainState>;
}

// Data states of a view (FRONTEND-CONTRACT 5.x): Loading, Valid, Stale,
// Unavailable (source down / not yet published), Denied (no right),
// Unconfigured (the Workspace has never published a configuration: UX-09,
// reason workspace_unconfigured; or decided by the domain body, see the
// callers).
export type DataStatus = "loading" | "valid" | "stale" | "unavailable" | "unconfigured" | "denied" | "error";

type Phase = "loading" | "ready" | "unavailable" | "unconfigured" | "denied" | "error";

export const REASON_WORKSPACE_UNCONFIGURED = "workspace_unconfigured";

interface Store {
  ws: string;
  phase: Phase;
  snap?: LiveSnapshot;
  error?: ApiError;
  connected: boolean;
  listeners: Set<() => void>;
  refs: number;
  es?: EventSource;
  timer?: ReturnType<typeof setTimeout>;
  abort?: AbortController;
  retries: number;
  closed: boolean;
  parked: boolean; // the page is hidden: no stream
  version: number; // bumps on every change (useSyncExternalStore snapshot)
  heard: number; // when the stream last said something (Date.now)
  readAt: number; // when the snapshot was last asked for (Date.now)
  reread?: { timer?: ReturnType<typeof setTimeout>; abort: AbortController; again: boolean };
  watch?: ReturnType<typeof setInterval>;
  watching?: AbortController;
  // The sequence each domain is of: that of its last event, or of the last
  // snapshot taken as a whole.
  whole: number;
  seqs: Record<string, number>;
}

const stores = new Map<string, Store>();

// A big screen asks only for the domains it draws; the console for all.
let query = "";
export function limitDomains(domains: readonly string[]) {
  query = `?domains=${domains.join(",")}`;
}

// The server ended a stream: the session behind it is over, or the
// Workspace no longer runs.
let revoked = () => undefined as void;
export function onRevoked(f: () => void) {
  revoked = f;
}

// A new stream came after an old one: the service was started again.
const restarted = new Set<() => void>();
export function onNewStream(f: () => void): () => void {
  restarted.add(f);
  return () => restarted.delete(f);
}

// Signing in or out changes what may be read: every open page starts again
// with what the reader may see now.
export function reconnect() {
  for (const s of stores.values()) {
    s.es?.close();
    if (s.timer) clearTimeout(s.timer);
    stopReads(s);
    s.snap = undefined;
    s.error = undefined;
    s.phase = "loading";
    s.connected = false;
    s.retries = 0;
    void load(s);
    connect(s);
    emit(s);
  }
}

function emit(s: Store) {
  s.version++;
  for (const l of s.listeners) l();
}

// The stream a snapshot belongs to: its event id without the sequence
// (<epoch>-<workspace digest>-<workspace generation>). A restarted service
// starts a new epoch whose sequence and domain versions begin again, so
// numbers are only comparable within one stream.
export function streamOf(eventId: string | undefined): string {
  if (!eventId) return "";
  const i = eventId.lastIndexOf("-");
  return i < 0 ? eventId : eventId.slice(0, i);
}

// The sequence of the stream counts every change of every domain, also that
// one came or went, which the version of a domain does not tell.
const seqOf = (s: Store, domain: string) => s.seqs[domain] ?? s.whole;

function setSnapshot(s: Store, snap: LiveSnapshot) {
  // An older snapshot never replaces a newer one of the same stream (late
  // GET after events), but for a domain no event has brought since; a
  // snapshot of a new stream (service restarted, Workspace recreated) always
  // does.
  if (s.snap && streamOf(snap.event_id) === streamOf(s.snap.event_id) && snap.seq < s.snap.seq) {
    const domains = { ...s.snap.domains };
    for (const [d, st] of Object.entries(snap.domains))
      if (snap.seq >= seqOf(s, d)) {
        domains[d] = st;
        s.seqs[d] = snap.seq;
      }
    s.snap = { ...s.snap, domains };
    return;
  }
  const other = s.snap && streamOf(snap.event_id) !== streamOf(s.snap.event_id);
  s.snap = snap;
  s.whole = snap.seq;
  s.seqs = {};
  s.phase = "ready";
  s.error = undefined;
  if (other) for (const f of restarted) f();
}

function patchDomain(s: Store, domain: string, seq: number, state: DomainState) {
  if (!s.snap || seq < seqOf(s, domain)) return;
  s.seqs[domain] = seq;
  s.snap = { ...s.snap, seq: Math.max(s.snap.seq, seq), domains: { ...s.snap.domains, [domain]: state } };
}

function failure(e: unknown): { phase: Phase; error?: ApiError } {
  if (e instanceof ApiError) {
    if (e.status === 401 || e.status === 403 || e.status === 404) return { phase: "denied", error: e };
    if (e.status === 503) return { phase: e.reason === REASON_WORKSPACE_UNCONFIGURED ? "unconfigured" : "unavailable", error: e };
    return { phase: "error", error: e };
  }
  return { phase: "error" };
}

function readLive(s: Store, signal: AbortSignal): Promise<LiveSnapshot> {
  return api<LiveSnapshot>("GET", `/api/workspaces/${encodeURIComponent(s.ws)}/live${query}`, undefined, signal);
}

async function load(s: Store) {
  s.abort?.abort();
  const ac = new AbortController();
  s.abort = ac;
  s.readAt = Date.now();
  try {
    const snap = await readLive(s, ac.signal);
    if (s.closed || ac.signal.aborted) return;
    setSnapshot(s, snap);
  } catch (e) {
    if (s.closed || ac.signal.aborted) return;
    const f = failure(e);
    // Keep the last good snapshot through a transient failure (it turns
    // stale by its own valid_until), never blank the page.
    if (!s.snap || f.phase === "denied") {
      if (f.phase === "denied") stopReads(s);
      s.phase = f.phase;
      s.error = f.error;
    }
  }
  emit(s);
}

// How often a page without a stream reads the snapshot.
const POLL_MS = 10_000;

// The server does not send an event over its size limit, it only says so
// (resync, event_too_large). The page then reads the snapshot itself: at once,
// and while such events keep coming every REREAD_MS, before what it shows is no
// longer valid.
const REREAD_MS = 5_000;

function reread(s: Store) {
  if (s.reread) {
    s.reread.again = true;
    return;
  }
  const r: NonNullable<Store["reread"]> = { abort: new AbortController(), again: false };
  s.reread = r;
  r.timer = setTimeout(
    () => {
      s.readAt = Date.now();
      r.again = false;
      readLive(s, r.abort.signal)
        .then(
          (snap) => {
            if (!r.abort.signal.aborted) setSnapshot(s, snap);
          },
          (e) => {
            r.again = failure(e).phase !== "denied";
          },
        )
        .finally(() => {
          if (s.reread !== r) return;
          s.reread = undefined;
          emit(s);
          if (r.again) reread(s);
        });
    },
    Math.max(0, s.readAt + REREAD_MS - Date.now()),
  );
}

// No answer to what was asked for so far is taken any more.
function stopReads(s: Store) {
  s.abort?.abort();
  s.watching?.abort();
  clearTimeout(s.reread?.timer);
  s.reread?.abort.abort();
  s.reread = undefined;
}

// A server that lost its power, a pulled cable or a laptop that slept leaves
// a stream open that nothing will ever come through, and the browser does not
// notice for minutes. System Health alone says something every ten seconds.
// After SILENT_MS without a word the snapshot is read every WATCH_MS, and as
// soon as that works the stream is opened anew.
const SILENT_MS = 20_000;
const WATCH_MS = 4_000;

async function watch(s: Store) {
  if (s.parked || Date.now() - s.heard < SILENT_MS || s.phase === "denied" || s.es?.readyState === EventSource.CLOSED) return;
  // A computer that slept may still wait for the one before.
  s.watching?.abort();
  const ac = new AbortController();
  s.watching = ac;
  const timeout = setTimeout(() => ac.abort(), WATCH_MS - 500);
  try {
    const snap = await readLive(s, ac.signal);
    if (s.closed || ac.signal.aborted || (s.phase as Phase) === "denied" || Date.now() - s.heard < SILENT_MS) return;
    setSnapshot(s, snap);
    s.es?.close();
    connect(s);
    emit(s);
  } catch {
    // Not back yet, or refused: the next round, or the stream itself, tells.
  } finally {
    clearTimeout(timeout);
  }
}

function connect(s: Store) {
  if (s.closed || s.parked || typeof EventSource === "undefined") return;
  s.heard = Date.now();
  const es = new EventSource(`/api/workspaces/${encodeURIComponent(s.ws)}/stream${query}`, { withCredentials: true });
  s.es = es;
  es.onopen = () => {
    s.retries = 0;
    s.connected = true;
    s.heard = Date.now();
    emit(s);
  };
  const onSnapshot = (ev: MessageEvent<string>) => {
    s.heard = Date.now();
    try {
      const d = JSON.parse(ev.data) as LiveSnapshot | { available: false };
      if ("domains" in d) setSnapshot(s, d);
      else s.phase = s.snap || s.phase === "unconfigured" ? s.phase : "unavailable";
    } catch {
      return;
    }
    emit(s);
  };
  es.addEventListener("snapshot", onSnapshot as EventListener);
  es.addEventListener("domain", ((ev: MessageEvent<string>) => {
    s.heard = Date.now();
    try {
      const d = JSON.parse(ev.data) as { domain: string; seq: number; state: DomainState };
      patchDomain(s, d.domain, d.seq, d.state);
    } catch {
      return;
    }
    emit(s);
  }) as EventListener);
  // After any other resync a snapshot event follows on the same stream.
  es.addEventListener("resync", ((ev: MessageEvent<string>) => {
    s.heard = Date.now();
    if (ev.data.includes('"event_too_large"')) reread(s);
  }) as EventListener);
  es.addEventListener("revoked", () => {
    es.close();
    s.heard = Date.now();
    // What was asked for before may not be shown any more.
    stopReads(s);
    s.connected = false;
    s.phase = "denied";
    emit(s);
    revoked();
  });
  es.onerror = () => {
    s.connected = false;
    emit(s);
    if (es.readyState === EventSource.CLOSED && !s.closed && s.phase !== "denied") {
      // Refused (e.g. 503 before the first publication, 429 when too many
      // people watch): reload the snapshot and retry with back-off. Until a
      // place is free the page goes on by these reads, so they stay close
      // enough together for the data to remain valid.
      const delay = Math.min(POLL_MS, 2_000 * 2 ** Math.min(s.retries++, 4));
      s.timer = setTimeout(() => {
        void load(s);
        connect(s);
        emit(s);
      }, delay);
    }
  };
}

// A browser opens at most six connections to one address, and a stream holds
// one of them for as long as the page is open: with six tabs open the seventh,
// and every click in the others, would wait for ever. A page that has been
// hidden for HIDDEN_MS gives its stream up and opens it again when it is shown.
// An open stream also kept the session in use, which a small read does now.
const HIDDEN_MS = 10_000;
const KEEP_MS = 5 * 60_000;

function park(s: Store) {
  if (s.parked) return;
  s.parked = true;
  s.es?.close();
  s.es = undefined;
  clearTimeout(s.timer);
  stopReads(s);
  s.connected = false;
  s.retries = 0;
}

let hiding: ReturnType<typeof setTimeout> | undefined;

function onVisibility() {
  clearTimeout(hiding);
  if (document.visibilityState === "hidden") {
    hiding = setTimeout(() => stores.forEach(park), HIDDEN_MS);
    return;
  }
  for (const s of stores.values()) {
    if (!s.parked) continue;
    s.parked = false;
    void load(s);
    connect(s);
  }
}

if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", onVisibility);
  setInterval(() => {
    for (const s of stores.values()) if (s.parked && s.phase !== "denied") void fetch(`/api/workspaces/${encodeURIComponent(s.ws)}/live?domains=stage`, { credentials: "same-origin" }).catch(() => undefined);
  }, KEEP_MS);
}

function acquire(ws: string): Store {
  let s = stores.get(ws);
  if (!s) {
    s = { ws, phase: "loading", connected: false, listeners: new Set(), refs: 0, retries: 0, closed: false, parked: typeof document !== "undefined" && document.visibilityState === "hidden", version: 0, heard: Date.now(), readAt: 0, whole: 0, seqs: {} };
    stores.set(ws, s);
    void load(s);
    connect(s);
    const store = s;
    if (typeof EventSource !== "undefined") s.watch = setInterval(() => void watch(store), WATCH_MS);
  }
  s.refs++;
  return s;
}

function release(s: Store) {
  if (--s.refs > 0) return;
  s.closed = true;
  s.es?.close();
  stopReads(s);
  if (s.timer) clearTimeout(s.timer);
  if (s.watch) clearInterval(s.watch);
  stores.delete(s.ws);
}

export interface Live {
  phase: Phase;
  snap?: LiveSnapshot;
  error?: ApiError;
  connected: boolean;
  // Several streams were refused in a row: the page lives on reads.
  polling: boolean;
}

const idle: Live = { phase: "loading", connected: false, polling: false };

export function useLive(ws?: string): Live {
  const [store, setStore] = useState<Store | null>(null);
  useEffect(() => {
    if (!ws) return;
    const s = acquire(ws);
    setStore(s);
    return () => {
      setStore(null);
      release(s);
    };
  }, [ws]);
  const version = useSyncExternalStore(
    (cb) => {
      if (!store) return () => undefined;
      store.listeners.add(cb);
      return () => store.listeners.delete(cb);
    },
    () => store?.version ?? -1,
  );
  void version;
  if (!store) return idle;
  return { phase: store.phase, snap: store.snap, error: store.error, connected: store.connected, polling: !store.connected && store.retries > 2 };
}

// now is the time on the server; it ticks every 5 s so validity is re-evaluated without new events.
export function useNow(periodMs = 5000): number {
  const [now, setNow] = useState(() => serverNow());
  useEffect(() => {
    const tick = () => setNow(serverNow());
    const id = setInterval(tick, periodMs);
    const off = onClockSet(tick);
    return () => {
      clearInterval(id);
      off();
    };
  }, [periodMs]);
  return now;
}

// useNowFrom is now, and moves on by itself the moment validUntil has passed.
export function useNowFrom(now: number, validUntil: string | undefined): number {
  const [at, setAt] = useState(0);
  useEffect(() => {
    const left = Date.parse(validUntil ?? "") - serverNow();
    if (!(left > 0)) return;
    const id = setTimeout(() => setAt(serverNow()), left + 20);
    return () => clearTimeout(id);
  }, [validUntil]);
  return Math.max(now, at);
}

export function expiredAt(validUntil: string | undefined, now: number): boolean {
  if (!validUntil) return true;
  const t = Date.parse(validUntil);
  return !Number.isFinite(t) || t <= now;
}

export interface DomainView<T> {
  status: DataStatus;
  body?: T;
  computedAt?: string;
  validUntil?: string;
}

// domain maps the live phase and one domain's state to a data status.
// A stale body is still returned (shown as last known, marked stale).
export function domainView<T>(live: Live, domain: string, now: number): DomainView<T> {
  if (live.phase === "loading" && !live.snap) return { status: "loading" };
  if (live.phase === "denied") return { status: "denied" };
  if (!live.snap) return { status: live.phase === "error" ? "error" : live.phase === "unconfigured" ? "unconfigured" : "unavailable" };
  const d = live.snap.domains[domain];
  if (!d) return { status: "denied" };
  if (!d.available || d.body === undefined) return { status: "unavailable" };
  const stale = d.expired || expiredAt(d.valid_until, now);
  return { status: stale ? "stale" : "valid", body: d.body as T, computedAt: d.computed_at, validUntil: d.valid_until };
}
