import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { STAGES, applyConfig, applyStage, call, signIn } from "./harness";
import { VB_PROM_PORT } from "./scenario-prom";

// The pages with a WatchGuard firewall: a cluster of two, then a single one
// that does not tell its memory. "Run workflow" with only = "WatchGuard".
const DIR = join(process.env.VB_OUT ?? "/tmp/monitor-visual-baseline", "shots", "watchguard");
mkdirSync(DIR, { recursive: true });

const firewall = (make: string) => fetch(`http://127.0.0.1:${VB_PROM_PORT}/__vb/firewall`, { method: "POST", body: JSON.stringify({ make }) });
type Node = { id: string; kind: string; name: string; ha_unit?: string; ha_vip?: boolean };

test("WatchGuard", async ({ browser }) => {
  test.setTimeout(1_200_000);
  const sess = await signIn();
  await applyStage(sess, STAGES[0]!);
  const noResource = (c: Record<string, unknown>) => {
    const infra = c.infra as { resources: { address: string }[] };
    c.infra = { ...infra, resources: infra.resources.filter((r) => r.address !== "192.0.2.2") };
  };
  const nodes = async () => ((await call("GET", "/api/v2/workspaces/demo/live", sess)) as { domains: { topology: { body: { nodes: Node[] } } } }).domains.topology.body.nodes.filter((n) => n.kind === "firewall");
  // The resources are read less often than the roles.
  const memory = async (address: string) => {
    const j = (await call("GET", "/api/v2/workspaces/demo/live", sess)) as { domains: { infra: { body: { snapshot: { resources: { address: string; vendor?: string; memory_used_fraction: { state: string } }[] | null } } } } };
    const r = j.domains.infra.body.snapshot.resources?.find((x) => x.address === address);
    return `${r?.vendor} ${r?.memory_used_fraction.state}`;
  };
  // The page of a device follows a little later.
  const page = async (id: string) => {
    const j = (await call("GET", `/api/v2/workspaces/demo/topology/nodes/${id}`, sess)) as { infra?: { resources?: { memory_used_fraction: { state: string } } } };
    return j.infra?.resources?.memory_used_fraction.state;
  };
  const ha = async () => ((await call("GET", "/api/v2/workspaces/demo/live", sess)) as { domains: { infra: { body: { snapshot: { ha: { vendor?: string; status: string } } } } } }).domains.infra.body.snapshot.ha;
  const shoot = async (shots: [string, string, (p: Page) => Promise<void>][]) => {
    for (const [size, viewport] of [["desktop", { width: 1440, height: 900 }], ["phone", { width: 390, height: 844 }]] as const) {
      const ctx = await browser.newContext({ locale: "zh-CN", viewport, deviceScaleFactor: size === "phone" ? 2 : 1, timezoneId: "Asia/Shanghai" });
      const page = await ctx.newPage();
      await page.goto("/");
      await page.getByTestId("workspace-select").click();
      await page.getByTestId("workspace-select-demo").click();
      for (const [name, route, see] of shots) {
        await page.goto(route);
        await see(page);
        await page.waitForTimeout(2500);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), `${name} ${size}: runs off to the side`).toBe(true);
        await page.screenshot({ path: join(DIR, `${name}__${size}.png`), fullPage: size === "phone" });
      }
      await ctx.close();
    }
  };
  try {
    await firewall("watchguard");
    await applyConfig(sess, noResource);
    await expect.poll(async () => (await ha()).vendor, { timeout: 120_000 }).toBe("watchguard");
    await expect.poll(async () => (await nodes()).find((n) => n.ha_unit === "fw-a")?.id ?? "", { timeout: 60_000 }).not.toBe("");
    await expect.poll(() => memory("192.0.2.3"), { timeout: 180_000 }).toBe("watchguard ok");
    const unit = (await nodes()).find((n) => n.ha_unit === "fw-a")!;
    await expect.poll(() => page(unit.id), { timeout: 90_000 }).toBe("ok");
    await shoot([
      ["cluster-unit", `/#/device?id=${unit.id}`, async (p) => {
        await expect(p.getByTestId("device-role")).toHaveText("主机");
        await expect(p.getByTestId("device-mem")).toContainText("%");
      }],
      ["cluster-roles", "/#/diag?tool=infra", async (p) => {
        await expect(p.getByTestId("fw-unit-fw-a")).toContainText("主");
        await p.getByTestId("infra-firewall").scrollIntoViewIfNeeded();
      }],
      ["cluster-topology", `/#/topology?node=${unit.id}`, async (p) => expect(p.getByText("fw-a").first()).toBeVisible()],
    ]);
    await firewall("watchguard-single");
    await applyConfig(sess, (c) => {
      const infra = c.infra as { firewall: Record<string, unknown> };
      c.infra = { ...infra, firewall: { name: "fw", vip: "192.0.2.2", ha_mode: "none", units: [] } };
    });
    await expect.poll(async () => (await ha()).status, { timeout: 120_000 }).toBe("single_unit");
    await expect.poll(() => memory("192.0.2.2"), { timeout: 420_000 }).toBe("watchguard unsupported");
    const single = (await nodes()).find((n) => n.ha_vip) ?? (await nodes())[0]!;
    await expect.poll(() => page(single.id), { timeout: 90_000 }).toBe("unsupported");
    await shoot([["single", `/#/device?id=${single.id}`, async (p) => expect(p.getByTestId("device-mem")).toContainText("设备不提供")]]);
  } finally {
    await firewall("hillstone");
  }
});
