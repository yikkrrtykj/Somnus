// A page that stays open while the server is upgraded is still the old one:
// the parts it has not loaded yet are gone from the server, and what it shows
// may no longer fit the data. This finds out, and loads the page anew.

// The files the page started with. Parts loaded later add their own links.
const filesOf = (d: ParentNode) =>
  [...d.querySelectorAll('script[src^="/assets/"], link[href^="/assets/"]')].map((e) => e.getAttribute("src") ?? e.getAttribute("href") ?? "");
const started = typeof document === "undefined" ? [] : filesOf(document);

async function index(): Promise<Document | null> {
  try {
    const r = await fetch("/", { cache: "no-store", signal: AbortSignal.timeout(5_000) });
    return r.ok ? new DOMParser().parseFromString(await r.text(), "text/html") : null;
  } catch {
    return null;
  }
}

const ASKS = 6;
const ASK_MS = 5_000;
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

// replaced asks whether the server has another build of the pages now.
export async function replaced(): Promise<boolean> {
  for (let i = 0; i < ASKS; i++) {
    const now = await index();
    if (now) return started.length > 0 && filesOf(now).some((f) => !started.includes(f));
    await wait(ASK_MS);
  }
  return false;
}

// How long to wait before the n-th reload in a row: a page that fails again at
// once must not reload for ever without a pause.
const KEY = "somnus.reloads";
const PAUSES = [1_000, 10_000, 60_000];
const CALM_MS = 5 * 60_000;

function pause(): number {
  try {
    const was = JSON.parse(sessionStorage.getItem(KEY) ?? "null") as { n: number; at: number } | null;
    const n = was && Math.abs(Date.now() - was.at) < CALM_MS ? was.n : 0;
    return PAUSES[Math.min(n, PAUSES.length - 1)] ?? 60_000;
  } catch {
    return 60_000;
  }
}

export function reload() {
  try {
    const was = JSON.parse(sessionStorage.getItem(KEY) ?? "null") as { n: number; at: number } | null;
    const n = was && Math.abs(Date.now() - was.at) < CALM_MS ? was.n + 1 : 1;
    sessionStorage.setItem(KEY, JSON.stringify({ n, at: Date.now() }));
  } catch {
    /* storage unavailable: pause() waits the longest */
  }
  window.location.reload();
}

// reloadSoon loads the page anew once the server answers: a browser that gets
// no answer shows its own error page, and nothing brings a screen back from
// that. It returns how to call it off.
export function reloadSoon(): () => void {
  let off = false;
  void (async () => {
    await wait(pause());
    while (!off) {
      if (await index()) {
        if (!off) reload();
        return;
      }
      await wait(ASK_MS);
    }
  })();
  return () => {
    off = true;
  };
}
