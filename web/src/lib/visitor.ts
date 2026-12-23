// What this browser remembers for who watches without signing in: the
// language and the Workspace. Signed in, both are the account's own.
const LANGUAGE = "monitor.language";
const WORKSPACE = "monitor.workspace";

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
