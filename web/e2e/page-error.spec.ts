import { expect, test, type Page } from "./test";

// After an upgrade the files of the old version are gone from the server, and
// a page that was open all the time asks for them: the topology, loaded when it
// is first opened, left the whole window blank.
test("a page whose file is gone loads itself anew", async ({ page }) => {
  let gone = true;
  await page.route("**/assets/Topology-*.js", async (route) => {
    if (gone) await route.fulfill({ status: 404, body: "" });
    else await route.fallback();
  });
  await page.goto("/#/ping");
  await expect(page.getByTestId("top-topology")).toBeVisible();
  await page.getByTestId("top-topology").click();
  await expect(page.getByTestId("page-error")).toBeVisible();
  // The navigation still works.
  await expect(page.getByTestId("top-infra")).toBeVisible();
  gone = false;
  await expect(page.getByTestId("view-topology")).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId("page-error")).toHaveCount(0);
});

test("a page that failed is left by the navigation", async ({ page }) => {
  await page.route("**/assets/Topology-*.js", (route) => route.fulfill({ status: 404, body: "" }));
  await page.goto("/#/ping");
  await page.getByTestId("top-topology").click();
  await expect(page.getByTestId("page-error")).toBeVisible();
  await page.getByTestId("top-ping").click();
  await expect(page.getByTestId("page-error")).toHaveCount(0);
  await expect(page.getByTestId("view-ping")).toBeVisible();
});

// The server is started again with another version of the pages: another stream
// of events, and another index.
async function upgradable(page: Page) {
  let upgraded = false;
  await page.addInitScript(() => {
    class Stream extends EventTarget {
      static CLOSED = 2;
      readyState = 1;
      onopen = null;
      onerror = null;
      constructor() {
        super();
        (window as unknown as { stream: Stream }).stream = this;
      }
      close() {
        this.readyState = 2;
      }
    }
    (window as unknown as { EventSource: unknown }).EventSource = Stream;
  });
  await page.route(
    (u) => u.pathname === "/",
    async (route) => {
      if (!upgraded || route.request().resourceType() === "document") return route.fallback();
      await route.fulfill({ contentType: "text/html", body: '<!doctype html><script type="module" src="/assets/index-NEW.js"></script>' });
    },
  );
  return async () => {
    upgraded = true;
    await page.evaluate(async () => {
      const ws = ((await (await fetch("/api/workspaces")).json()) as { data: { id: string }[] }).data[0]!.id;
      const live = ((await (await fetch(`/api/workspaces/${ws}/live`)).json()) as { data: { event_id: string } }).data;
      live.event_id = `another-${live.event_id}`;
      (window as unknown as { stream: EventTarget }).stream.dispatchEvent(new MessageEvent("snapshot", { data: JSON.stringify(live) }));
    });
  };
}

test("a big screen takes the new version by itself", async ({ page }) => {
  const upgrade = await upgradable(page);
  await page.goto("/infra");
  await expect(page.getByTestId("screen-infra")).toBeVisible();
  await page.waitForFunction(() => "stream" in window);
  const loaded = page.waitForEvent("load", { timeout: 30_000 });
  await upgrade();
  await loaded;
  await expect(page.getByTestId("screen-infra")).toBeVisible();
});

test("elsewhere the new version is offered", async ({ page }) => {
  const upgrade = await upgradable(page);
  await page.goto("/#/ping");
  await expect(page.getByTestId("view-ping")).toBeVisible();
  await page.waitForFunction(() => "stream" in window);
  let loads = 0;
  page.on("load", () => loads++);
  await upgrade();
  await expect(page.getByTestId("new-version")).toBeVisible();
  await page.waitForTimeout(2_500);
  expect(loads).toBe(0);
  await page.getByTestId("new-version-reload").click();
  await expect.poll(() => loads).toBe(1);
  await expect(page.getByTestId("view-ping")).toBeVisible();
  await expect(page.getByTestId("new-version")).toHaveCount(0);
});

// A webhook that is no longer valid: the group stays quiet, as if all were well.
test("cards that Feishu refuses are told on every page", async ({ page }) => {
  await page.addInitScript(() => {
    (window as unknown as { EventSource: unknown }).EventSource = undefined;
  });
  await page.route("**/api/workspaces/*/live*", async (route) => {
    const res = await route.fetch();
    const body = (await res.json()) as { data: { domains: { system_health: { body: { component_states: Record<string, unknown> } } } } };
    body.data.domains.system_health.body.component_states.feishu = { state: "down", reason: "feishu_failed:feishu_19021" };
    await route.fulfill({ response: res, json: body });
  });
  await page.goto("/#/health?lang=zh");
  const row = page.getByTestId("health-comp-feishu");
  await expect(row).toHaveAttribute("data-state", "down");
  await expect(row).toContainText("飞书发送");
  await expect(row).toContainText("签名校验失败");
  await expect(page.getByTestId("top-feishu-failed")).toBeVisible();
});

// What is typed into a page that is fine stays there while the rest loads.
test("the sign-in form keeps what is typed while the events load", async ({ page }) => {
  let go = () => undefined as void;
  const held = new Promise<void>((r) => (go = r));
  await page.route("**/api/workspaces", async (route) => {
    await held;
    await route.fallback();
  });
  await page.goto("/#/admin");
  const name = page.getByTestId("sign-in").locator('input[name="username"]');
  await name.fill("somebody");
  const list = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/workspaces");
  const live = page.waitForResponse((r) => r.url().includes("/live"));
  go();
  await list;
  await live;
  await expect(name).toHaveValue("somebody");
});
