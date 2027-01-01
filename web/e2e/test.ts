import { test as base, type BrowserContext } from "@playwright/test";
import { call, signIn, type Session } from "./monitor";
import { resolveBase } from "./server";

// The browser tests share one server and its accounts. What one test leaves
// behind must not decide how the next one ends, on a slow computer either.
// Specs that open a browser take test and expect from here.
export { expect, type Browser, type Page, type Route } from "@playwright/test";

// The accounts whose sign-in page tests use (account.spec.ts changes the
// password of the fourth, which it alone uses).
const ACCOUNTS = ["admin", "oper", "view"];

// The language of an account is stored on the server and wins over the one of
// the browser: a test that chose English would leave it to all after it.
export async function forgetLanguage(sessions: Map<string, Session>, name: string, base?: string) {
  const target = resolveBase(base);
  const key = `${target}\0${name}`;
  const path = "/api/me/preferences";
  const once = async () => {
    const sess = sessions.get(key) ?? (await signIn(name, target));
    sessions.set(key, sess);
    if ((await call("GET", path, sess, undefined, target)).language) await call("PUT", path, sess, { language: "" }, target);
  };
  await once().catch(() => {
    sessions.delete(key); // expired
    return once();
  });
}

// A page asks for new readings until its window is closed. An answer that a
// test changes on its way (route.fetch) can no longer be read after that, so
// the window waits for those under way. Errors in them still fail the test.
function closeAfterAnswers(ctx: BrowserContext): BrowserContext {
  const close = ctx.close.bind(ctx);
  ctx.close = async (options) => {
    await Promise.all([ctx, ...ctx.pages()].map((x) => x.unrouteAll({ behavior: "wait" })));
    await close(options);
  };
  return ctx;
}

export const test = base.extend<{ browserLanguage: void }, { sessions: Map<string, Session> }>({
  sessions: [
    // eslint-disable-next-line no-empty-pattern
    async ({}, use) => {
      await use(new Map());
    },
    { scope: "worker" },
  ],
  browser: [
    async ({ browser }, use) => {
      const open = browser.newContext.bind(browser);
      browser.newContext = async (options) => closeAfterAnswers(await open(options));
      await use(browser);
    },
    { scope: "worker" },
  ],
  // Every test starts in the language of its browser.
  browserLanguage: [
    async ({ baseURL, sessions }, use) => {
      const target = resolveBase(baseURL);
      for (const name of ACCOUNTS) await forgetLanguage(sessions, name, target);
      await use();
    },
    { auto: true },
  ],
});
