// What this browser remembers for who watches without signing in: the
// language and the Workspace. Signed in, both are the account's own.
const LANGUAGE = "somnus.language";
const WORKSPACE = "somnus.workspace";

// Up to 2.3.1 what a browser remembers was called monitor.*: it goes along.
try {
  for (const old of Object.keys(localStorage).filter((k) => k.startsWith("monitor."))) {
    const now = `somnus.${old.slice("monitor.".length)}`;
    if (localStorage.getItem(now) === null) localStorage.setItem(now, localStorage.getItem(old)!);
    localStorage.removeItem(old);
  }
} catch {
  /* storage unavailable */
}

function get(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function set(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    /* storage unavailable: chosen again next time */
  }
}

export const visitorLanguage = () => get(LANGUAGE);
export const setVisitorLanguage = (l: string) => set(LANGUAGE, l);
export const visitorWorkspace = () => get(WORKSPACE);
export const setVisitorWorkspace = (ws: string) => set(WORKSPACE, ws);
