import { chromium, type Browser, type BrowserContext, type Page } from "@playwright/test";
import { mkdirSync } from "node:fs";
import { dirname } from "node:path";

// Visual baseline only (Refs #191): browser helpers for the capture driver.
// Every page is the real product served by the running binary; the helpers
// only sign in, store the Workspace / language preference through the
// product API (the same PUT /api/v2/me/preferences the UI sends) and save
// screenshots.

export const BASE = process.env.VB_BASE ?? "http://127.0.0.1:18291";
export const PASSWORD = "visual baseline horse battery";

export const SIZES = {
  "1080p": { width: 1920, height: 1080 },
  "1440p": { width: 2560, height: 1440 },
  "4k": { width: 3840, height: 2160 },
  mobile: { width: 390, height: 844 },
} as const;
export type Size = keyof typeof SIZES;
export type Lang = "zh-CN" | "en-US";

export async function login(user: string): Promise<{ cookie: string; csrf: string }> {
  const r = await fetch(`${BASE}/api/v2/auth/login`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ username: user, password: PASSWORD }) });
  if (!r.ok) throw new Error(`login ${user}: ${r.status}`);
  const cookie = (r.headers.get("set-cookie") ?? "").split(";")[0] ?? "";
  const csrf = ((await r.json()) as { data: { csrf_token: string } }).data.csrf_token;
  return { cookie, csrf };
}

export async function api(sess: { cookie: string; csrf: string }, method: string, path: string, body?: unknown): Promise<Record<string, unknown>> {
  const r = await fetch(`${BASE}${path}`, { method, headers: { "Content-Type": "application/json", Cookie: sess.cookie, "X-CSRF-Token": sess.csrf }, body: body === undefined ? undefined : JSON.stringify(body) });
  const j = (await r.json().catch(() => ({}))) as Record<string, unknown>;
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${JSON.stringify(j).slice(0, 500)}`);
  return (j.data ?? {}) as Record<string, unknown>;
}

let browser: Browser | null = null;
export async function getBrowser(): Promise<Browser> {
  browser ??= await chromium.launch();
  return browser;
}
export async function closeBrowser() {
  await browser?.close();
  browser = null;
}

export interface Opened {
  ctx: BrowserContext;
  page: Page;
  sess: { cookie: string; csrf: string };
}

// open signs user in, stores the Workspace and language preference, and
// opens hash route (e.g. "/#/infra") at the given size. user=null opens an
// anonymous context (login page, Kiosk).
export async function open(route: string, opts: { user?: string | null; ws?: string; lang?: Lang; size?: Size } = {}): Promise<Opened> {
  const size = opts.size ?? "1080p";
  const lang = opts.lang ?? "zh-CN";
  const b = await getBrowser();
  const mobile = size === "mobile";
  const ctx = await b.newContext({ locale: lang, viewport: SIZES[size], deviceScaleFactor: 1, isMobile: mobile, hasTouch: mobile });
  let sess = { cookie: "", csrf: "" };
  if (opts.user !== null) {
    sess = await login(opts.user ?? "admin");
    await api(sess, "PUT", "/api/v2/me/preferences", { language: lang, ...(opts.ws ? { current_workspace: opts.ws } : {}) });
    const [name, value] = sess.cookie.split("=");
    await ctx.addCookies([{ name: name ?? "", value: value ?? "", url: BASE }]);
    // The UI keeps the CSRF token of its session in sessionStorage (set by
    // the login form); a context signed in through the API needs it too.
    await ctx.addInitScript((csrf) => sessionStorage.setItem("monitor.csrf", csrf), sess.csrf);
  }
  const page = await ctx.newPage();
  await page.goto(`${BASE}${route}`);
  await page.waitForLoadState("networkidle").catch(() => undefined);
  return { ctx, page, sess };
}

export async function settle(page: Page, ms = 2500) {
  await page.waitForLoadState("networkidle", { timeout: 8000 }).catch(() => undefined);
  await page.waitForTimeout(ms);
}

export async function save(page: Page, file: string, fullPage = false) {
  mkdirSync(dirname(file), { recursive: true });
  // A full-page capture of a scrolled page would draw the sticky top bar
  // at the scroll offset, in the middle of the image.
  if (fullPage) await page.evaluate(() => window.scrollTo(0, 0));
  await page.screenshot({ path: file, fullPage, animations: "disabled" });
}

// overflow reports horizontal page overflow and clipped text (evidence for
// the review, not a pass/fail gate).
export async function measure(page: Page): Promise<{ overflowX: number; scrollH: number; clipped: number; tinyText: number }> {
  return await page.evaluate(() => {
    const doc = document.documentElement;
    let clipped = 0;
    let tiny = 0;
    for (const el of Array.from(document.querySelectorAll<HTMLElement>("body *"))) {
      if (!el.offsetParent || !el.childNodes.length) continue;
      const hasText = Array.from(el.childNodes).some((n) => n.nodeType === 3 && (n.textContent ?? "").trim());
      if (!hasText) continue;
      const cs = getComputedStyle(el);
      if (el.scrollWidth > el.clientWidth + 1 && (cs.overflow === "hidden" || cs.textOverflow === "ellipsis" || cs.overflowX === "hidden")) clipped++;
      if (parseFloat(cs.fontSize) < 11) tiny++;
    }
    return { overflowX: Math.max(0, doc.scrollWidth - doc.clientWidth), scrollH: doc.scrollHeight, clipped, tinyText: tiny };
  });
}
