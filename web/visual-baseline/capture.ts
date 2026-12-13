import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Page } from "@playwright/test";
import { api, closeBrowser, login, measure, open, save, settle, type Lang, type Size, SIZES } from "./browser.ts";
import { LAYOUT_GROUPS } from "./scenarios.ts";

// Visual baseline only (Refs #191): drives the real product (running from
// stack.ts) through every page, scenario, layout, resolution and language
// and writes PNGs plus manifest.json. A capture that cannot be produced is
// recorded as NOT VERIFIED with its reason; nothing is substituted.
//
//   VB_OUT=/tmp/vb-out node --experimental-strip-types web/visual-baseline/capture.ts

const OUT = process.env.VB_OUT ?? "visual-baseline-out";
const PROM = process.env.VB_PROM ?? "http://127.0.0.1:18292";
const ONLY = process.env.VB_ONLY ? new RegExp(process.env.VB_ONLY) : null;

interface Entry {
  file: string;
  section: string;
  page: string;
  scenario: string;
  scale: string;
  size: string;
  lang: Lang;
  user: string;
  route: string;
  note?: string;
  metrics?: Awaited<ReturnType<typeof measure>>;
}
const manifest: Entry[] = [];
const notVerified: { section: string; item: string; reason: string }[] = [];

const SCALE: Record<string, string> = { pmgc: "large-64", cup5: "small-5v5", six: "six-team", blank: "unconfigured" };

interface Cap {
  section: string;
  page: string;
  scenario: string;
  route: string;
  ws?: string;
  user?: string | null;
  lang?: Lang;
  size?: Size;
  full?: boolean;
  wait?: number;
  note?: string;
  prep?: (page: Page, ctx: { sess: { cookie: string; csrf: string } }) => Promise<void>;
  /** extra screenshots after prep: [suffix, action] */
  steps?: [string, (page: Page) => Promise<void>, string?][];
}

function fname(c: Cap, suffix = ""): string {
  const s = SIZES[c.size ?? "1080p"];
  return `${c.section}/${c.page}${suffix ? `-${suffix}` : ""}__${c.scenario}__${s.width}x${s.height}__${c.lang ?? "zh-CN"}.png`;
}

async function cap(c: Cap) {
  const id = fname(c);
  if (ONLY && !ONLY.test(id)) return;
  const size = c.size ?? "1080p";
  const lang = c.lang ?? "zh-CN";
  let opened: Awaited<ReturnType<typeof open>> | null = null;
  try {
    opened = await open(c.route, { user: c.user === undefined ? "admin" : c.user, ws: c.ws, lang, size });
    const { page } = opened;
    await settle(page, c.wait ?? 3500);
    if (c.prep) {
      await c.prep(page, { sess: opened.sess });
      await settle(page, 1500);
    }
    const record = async (file: string, note?: string) => {
      await save(page, join(OUT, file), c.full ?? false);
      manifest.push({ file, section: c.section, page: c.page, scenario: c.scenario, scale: SCALE[c.ws ?? ""] ?? SCALE[c.scenario.split("-")[0] ?? ""] ?? "n/a", size: `${SIZES[size].width}x${SIZES[size].height}`, lang, user: c.user === null ? "anonymous" : (c.user ?? "admin"), route: c.route, note, metrics: await measure(page).catch(() => undefined) });
    };
    await record(id, c.note);
    for (const [suffix, act, note] of c.steps ?? []) {
      const f = fname(c, suffix);
      try {
        await act(page);
        await settle(page, 1500);
        await record(f, note);
      } catch (e) {
        notVerified.push({ section: c.section, item: f, reason: String(e).split("\n")[0]?.slice(0, 300) ?? "" });
      }
    }
    console.log(`ok  ${id}`);
  } catch (e) {
    notVerified.push({ section: c.section, item: id, reason: String(e).split("\n")[0]?.slice(0, 300) ?? "" });
    console.log(`ERR ${id}: ${String(e).split("\n")[0]}`);
  } finally {
    await opened?.ctx.close();
  }
}

async function scenario(ctl: Record<string, unknown>, waitMs = 16000) {
  await fetch(`${PROM}/__control`, { method: "POST", body: JSON.stringify(ctl) });
  await new Promise((r) => setTimeout(r, waitMs));
}

async function applyStage(ws: string, layout: string) {
  const sess = await login("admin");
  const path = `/api/v2/workspaces/${ws}/config`;
  const active = await api(sess, "GET", path);
  const config = structuredClone(active.config) as Record<string, any>;
  const groups = LAYOUT_GROUPS[layout] as number[][];
  config.bigscreen = { ...(config.bigscreen ?? {}), layout, stage_groups: groups };
  config.monitor = { ...(config.monitor ?? {}), players: { ...(config.monitor?.players ?? {}), layout, team_order: groups.flat() } };
  const revision = (active.revision as { revision: number }).revision;
  const d = await api(sess, "POST", `${path}/drafts`, { expected_version: 0, base_revision: revision, body: config });
  const pf = await api(sess, "POST", `${path}/drafts/${d.id as string}/preflight`);
  if (!pf.ok) throw new Error(`preflight ${layout}: ${JSON.stringify(pf).slice(0, 400)}`);
  const ap = await api(sess, "POST", `${path}/apply`, { draft_id: d.id, preflight_id: pf.id, expected_revision: revision, request_key: `vb-${Date.now()}` });
  const op = (ap.operation as { id: string }).id;
  for (let i = 0; i < 100; i++) {
    const o = await api(sess, "GET", `${path}/operations/${op}`);
    if (o.state === "applied") break;
    if (o.state === "failed" || o.state === "recovered") throw new Error(`apply ${layout}: ${o.state}`);
    await new Promise((r) => setTimeout(r, 300));
  }
  await new Promise((r) => setTimeout(r, 8000));
}

async function kioskToken(ws: string): Promise<string> {
  const sess = await login("admin");
  const r = await api(sess, "POST", `/api/v2/workspaces/${ws}/kiosk-credentials`, { ttl_seconds: 7200 });
  return r.token as string;
}

const click = (tid: string) => async (p: Page) => {
  await p.getByTestId(tid).first().click();
};
const clickText = (txt: string | RegExp) => async (p: Page) => {
  await p.getByText(txt).first().click();
};

// ---------------------------------------------------------------------

async function eventSet(ws: string, layout: string, scen: string) {
  const s = `${scen}`;
  await cap({ section: "03-event", page: `event-${layout}`, scenario: s, route: "/#/event", ws });
  for (const size of ["1080p", "1440p", "4k"] as Size[]) {
    await cap({ section: "03-event", page: `screen-${layout}`, scenario: s, route: `/#/screen/tournament?ws=${ws}`, ws, size, note: "全屏赛事大屏" });
  }
  try {
    const token = await kioskToken(ws);
    for (const size of ["1080p", "4k"] as Size[]) {
      await cap({ section: "03-event", page: `kiosk-${layout}`, scenario: s, route: `/#kiosk=${token}`, user: null, size, note: "Kiosk（匿名只读凭据）" });
    }
  } catch (e) {
    notVerified.push({ section: "03-event", item: `kiosk-${layout}`, reason: String(e).slice(0, 200) });
  }
}

async function main() {
  mkdirSync(OUT, { recursive: true });
  const started = new Date().toISOString();
  await scenario({}, 1000);
  const warm = Number(process.env.VB_WARMUP_SECONDS ?? 0);
  if (warm) {
    console.log(`warming up ${warm}s so history windows hold samples`);
    await new Promise((r) => setTimeout(r, warm * 1000));
  }

  // ---- 09-common: login, navigation, menus --------------------------
  await cap({ section: "09-common", page: "login", scenario: "anonymous", route: "/#/infra", user: null });
  await cap({ section: "09-common", page: "login-error", scenario: "anonymous", route: "/#/infra", user: null, prep: async (p) => {
    await p.locator('input[name="username"]').fill("admin");
    await p.locator('input[name="password"]').fill("wrong-password");
    await p.getByTestId("login-submit").click();
  } });
  await cap({ section: "09-common", page: "topnav-workspace-menu", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", prep: async (p) => {
    await p.getByRole("combobox").first().click();
  } });
  await cap({ section: "09-common", page: "topnav-language-menu", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", prep: click("language-select") });
  await cap({ section: "09-common", page: "time-range-custom", scenario: "pmgc-normal", route: "/#/ping", ws: "pmgc", prep: clickText(/^自定义$/) });
  await cap({ section: "09-common", page: "permission-viewer-admin", scenario: "pmgc-referee", route: "/#/admin?tab=config", ws: "pmgc", user: "referee", note: "viewer 角色访问管理" });
  await cap({ section: "09-common", page: "permission-operator-import", scenario: "pmgc-operator", route: "/#/admin?tab=import", ws: "pmgc", user: "oper" });
  await cap({ section: "09-common", page: "loading", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", wait: 0, note: "首屏加载瞬间（未等待数据）" });

  // ---- 01-infra -----------------------------------------------------
  await cap({ section: "01-infra", page: "infra", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", full: true, wait: 5000 });
  await cap({ section: "01-infra", page: "infra-viewport", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", wait: 5000, note: "首屏（不滚动）可见内容" });
  await cap({ section: "01-infra", page: "infra-range-24h", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", full: true, prep: clickText(/^24小时$/), note: "全局时间范围 24 小时（历史深度受模拟环境运行时长限制）" });
  for (const size of ["1080p", "1440p", "4k"] as Size[]) await cap({ section: "01-infra", page: "screen-infra", scenario: "pmgc-normal", route: "/#/screen/infra?ws=pmgc", ws: "pmgc", size });
  await cap({ section: "01-infra", page: "infra", scenario: "cup5-normal", route: "/#/infra", ws: "cup5", full: true, note: "单防火墙、单 ISP" });
  await cap({ section: "01-infra", page: "infra", scenario: "six-ispb-down-switch-offline", route: "/#/infra", ws: "six", full: true, note: "备用 ISP 端口 down；PLAYER-SW-2 离线" });
  await cap({ section: "01-infra", page: "infra", scenario: "blank-unconfigured", route: "/#/infra", ws: "blank", full: true });

  // ---- 02-ping ------------------------------------------------------
  await cap({ section: "02-ping", page: "ping", scenario: "pmgc-normal", route: "/#/ping", ws: "pmgc", full: true, wait: 5000 });
  await cap({ section: "02-ping", page: "ping-viewport", scenario: "pmgc-normal", route: "/#/ping", ws: "pmgc", wait: 5000 });
  await cap({ section: "02-ping", page: "ping-history", scenario: "pmgc-normal", route: "/#/ping", ws: "pmgc", full: true, prep: async (p) => {
    await p.locator("[data-testid^=ping-card-]:not([data-testid$=-rtt])").first().click();
  }, steps: [
    ["compare", async (p) => {
      const cards = p.locator("[data-testid^=ping-card-]:not([data-testid$=-rtt])");
      await cards.nth(1).click({ modifiers: ["Control"] });
      await cards.nth(2).click({ modifiers: ["Control"] });
    }, "多目标对比（Ctrl+点击）"],
    ["range-1h", clickText(/^1小时$/)],
  ] });
  for (const size of ["1080p", "1440p", "4k"] as Size[]) await cap({ section: "02-ping", page: "screen-ping", scenario: "pmgc-normal", route: "/#/screen/ping?ws=pmgc", ws: "pmgc", size });
  await cap({ section: "02-ping", page: "ping", scenario: "cup5-normal", route: "/#/ping", ws: "cup5", full: true });
  await cap({ section: "02-ping", page: "ping", scenario: "six-ispb-down-switch-offline", route: "/#/ping", ws: "six", full: true });
  await cap({ section: "02-ping", page: "ping", scenario: "blank-unconfigured", route: "/#/ping", ws: "blank", full: true });

  // ---- 03-event: five layouts --------------------------------------
  await eventSet("pmgc", "tournament-64-233", "pmgc-normal");
  await cap({ section: "03-event", page: "precheck", scenario: "pmgc-normal", route: "/#/event?mode=precheck", ws: "pmgc", full: true });
  await cap({ section: "03-event", page: "stage-setup", scenario: "pmgc-normal", route: "/#/admin?tab=stage", ws: "pmgc", full: true, note: "本场布局与队伍位置" });
  await cap({ section: "03-event", page: "event-referee", scenario: "pmgc-referee", route: "/#/event", ws: "pmgc", user: "referee", note: "viewer（裁判只读）" });
  await cap({ section: "03-event", page: "event-referee-admin", scenario: "pmgc-referee", route: "/#/admin?tab=stage", ws: "pmgc", user: "referee", full: true });
  await eventSet("six", "tournament-6", "six-normal");
  await cap({ section: "03-event", page: "precheck", scenario: "six-normal", route: "/#/event?mode=precheck", ws: "six", full: true });
  await eventSet("cup5", "match-5v5", "cup5-normal");
  await cap({ section: "03-event", page: "precheck", scenario: "cup5-normal", route: "/#/event?mode=precheck", ws: "cup5", full: true });
  for (const layout of ["tournament-64-2layer", "tournament-64-332"]) {
    try {
      await applyStage("pmgc", layout);
      await eventSet("pmgc", layout, "pmgc-normal");
    } catch (e) {
      notVerified.push({ section: "03-event", item: layout, reason: String(e).slice(0, 300) });
    }
  }
  await applyStage("pmgc", "tournament-64-233").catch((e) => notVerified.push({ section: "03-event", item: "restore 233", reason: String(e) }));

  // ---- 04-topology --------------------------------------------------
  const locate = (name: string) => async (p: Page) => {
    await p.getByPlaceholder(/名称或地址|Name or address/).fill(name);
    await p.getByTestId("topo-locate").click();
  };
  await cap({ section: "04-topology", page: "topology", scenario: "pmgc-normal", route: "/#/topology", ws: "pmgc", wait: 5000, steps: [
    ["search-locate", locate("PLAYER-SW-3"), "搜索并定位节点"],
    ["inspector-device", async (p) => {
      await p.keyboard.press("Enter");
      const box = await p.getByTestId("topo-canvas").boundingBox();
      if (!(await p.getByTestId("inspector").isVisible().catch(() => false)) && box) await p.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
      await p.getByTestId("inspector").waitFor({ timeout: 5000 });
    }, "设备 Inspector"],
    ["inspector-port", async (p) => {
      await p.locator("[data-testid=inspector-port], [data-testid^=inspector-ports] button, [data-testid^=inspector-ports] tr").first().click();
    }, "端口 Inspector"],
    ["zoom-in", async (p) => {
      await p.getByTestId("inspector-close").click().catch(() => undefined);
      await p.getByTestId("topo-zoom-in").click();
      await p.getByTestId("topo-zoom-in").click();
    }],
  ] });
  await cap({ section: "04-topology", page: "topology", scenario: "six-ispb-down-switch-offline", route: "/#/topology", ws: "six", wait: 5000 });
  await cap({ section: "04-topology", page: "topology", scenario: "cup5-normal", route: "/#/topology", ws: "cup5", wait: 5000 });
  await cap({ section: "04-topology", page: "topology", scenario: "blank-unconfigured", route: "/#/topology", ws: "blank" });

  // ---- 05-diagnostics ----------------------------------------------
  await cap({ section: "05-diagnostics", page: "diagnostics", scenario: "pmgc-normal", route: "/#/diag", ws: "pmgc", full: true, wait: 5000 });
  await cap({ section: "05-diagnostics", page: "diagnostics-latency-query", scenario: "pmgc-normal", route: "/#/diag", ws: "pmgc", full: true, prep: async (p) => {
    await p.getByTestId("diag-team").selectOption({ index: 2 });
    await p.waitForTimeout(800);
    await p.getByTestId("diag-seat").selectOption({ index: 1 });
  }, note: "选手延迟查询（3 队 2 号位）" });
  await cap({ section: "05-diagnostics", page: "iperf-run", scenario: "pmgc-normal", route: "/#/diag", ws: "pmgc", full: true, prep: async (p) => {
    await p.getByTestId("iperf-start").click();
    await p.waitForTimeout(6000);
  }, note: "iPerf3 执行（测试服务器为合成地址，不可达）" });
  await cap({ section: "05-diagnostics", page: "diagnostics", scenario: "six-normal", route: "/#/diag", ws: "six", full: true, note: "DHCP 未配置、iPerf 关闭" });
  await cap({ section: "05-diagnostics", page: "diagnostics", scenario: "pmgc-referee", route: "/#/diag", ws: "pmgc", user: "referee", full: true, note: "viewer 权限" });
  await cap({ section: "05-diagnostics", page: "diagnostics", scenario: "pmgc-operator", route: "/#/diag", ws: "pmgc", user: "oper", full: true });

  // ---- 06-dhcp-cisco ------------------------------------------------
  const dhcpPanel = async (p: Page) => {
    await p.getByTestId("dhcp-state").scrollIntoViewIfNeeded().catch(() => undefined);
  };
  await cap({ section: "06-dhcp-cisco", page: "dhcp-ssh", scenario: "pmgc-normal", route: "/#/diag", ws: "pmgc", prep: async (p) => {
    await dhcpPanel(p);
    await p.getByTestId("dhcp-refresh").click();
    await p.waitForTimeout(5000);
    await dhcpPanel(p);
  }, steps: [
    ["leases-cooldown", async (p) => {
      await p.getByTestId("dhcp-leases").click();
      await p.waitForTimeout(1500);
    }, "刷新后立即查询租约：与地址池刷新共用 30 秒设备级频控"],
    ["leases-arp", async (p) => {
      await p.waitForTimeout(31_000); // outlive the per-device cooldown
      await p.getByTestId("dhcp-leases").click();
      await p.waitForTimeout(5000);
      await p.getByTestId("dhcp-lease-table").scrollIntoViewIfNeeded().catch(() => undefined);
    }, "租约与 ARP（IP/MAC 对应）"],
    ["rate-limited", async (p) => {
      await p.getByTestId("dhcp-refresh").click();
      await p.waitForTimeout(1500);
    }, "设备级查询频率限制"],
  ] });
  await cap({ section: "06-dhcp-cisco", page: "dhcp-ssh-full", scenario: "pmgc-normal", route: "/#/diag", ws: "pmgc", full: true, wait: 6000 });
  await cap({ section: "06-dhcp-cisco", page: "dhcp-telnet", scenario: "cup5-normal", route: "/#/diag", ws: "cup5", full: true, prep: async (p) => {
    await p.getByTestId("dhcp-refresh").click();
    await p.waitForTimeout(5000);
  } });
  await cap({ section: "06-dhcp-cisco", page: "dhcp-unconfigured", scenario: "six-normal", route: "/#/diag", ws: "six", prep: dhcpPanel });
  await cap({ section: "06-dhcp-cisco", page: "config-dhcp-ssh", scenario: "pmgc-normal", route: "/#/admin?tab=config", ws: "pmgc", prep: async (p) => {
    await p.getByTestId("new-draft").click();
    await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
  }, steps: [
    ["probe-hostkey", async (p) => {
      await p.getByTestId("dhcp-config-probe-hostkey").click();
      await p.waitForTimeout(4000);
      await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
    }, "SSH 主机公钥探测"],
    ["test-login", async (p) => {
      await p.getByTestId("dhcp-config-test-login").click();
      await p.waitForTimeout(5000);
      await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
    }, "登录测试"],
    ["test-login-failure", async (p) => {
      await p.getByTestId("dhcp-port").fill("18399");
      await p.getByTestId("dhcp-config-test-login").click();
      await p.waitForTimeout(6000);
      await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
    }, "连接失败（端口无服务）"],
    ["legacy-ssh", async (p) => {
      await p.getByTestId("dhcp-ssh-legacy").click();
      await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
    }, "Legacy SSH 兼容选项"],
  ] });
  await cap({ section: "06-dhcp-cisco", page: "config-dhcp-telnet", scenario: "cup5-normal", route: "/#/admin?tab=config", ws: "cup5", prep: async (p) => {
    await p.getByTestId("new-draft").click();
    await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
  } });
  await cap({ section: "06-dhcp-cisco", page: "config-dhcp-kind-menu", scenario: "pmgc-normal", route: "/#/admin?tab=config", ws: "pmgc", prep: async (p) => {
    await p.getByTestId("new-draft").click();
    await p.getByTestId("config-dhcp-section").scrollIntoViewIfNeeded();
    await p.getByTestId("dhcp-kind").click();
  }, note: "DHCP 类型下拉（含 Kea 入口，如实记录）" });

  // ---- 07-admin -----------------------------------------------------
  for (const tab of ["config", "stage", "identity", "workspaces", "import", "settings"]) {
    await cap({ section: "07-admin", page: `admin-${tab}`, scenario: "pmgc-normal", route: `/#/admin?tab=${tab}`, ws: "pmgc", full: true });
  }
  await cap({ section: "07-admin", page: "admin-config", scenario: "blank-unconfigured", route: "/#/admin?tab=config", ws: "blank", full: true });
  await cap({ section: "07-admin", page: "config-draft", scenario: "pmgc-normal", route: "/#/admin?tab=config", ws: "pmgc", full: true, prep: click("new-draft"), steps: [
    ["edited-diff", async (p) => {
      const ta = p.getByTestId("draft-body");
      const v = JSON.parse(await ta.inputValue());
      v.basics.event_name = "PMGC-scale Finals Day 2 (synthetic)";
      await ta.fill(JSON.stringify(v, null, 2));
      await p.getByTestId("save-draft").click();
      await p.waitForTimeout(1500);
    }, "编辑草稿并保存"],
    ["preflight-pass", async (p) => {
      await p.getByTestId("run-preflight").click();
      await p.getByTestId("preflight-result").waitFor({ timeout: 10000 });
    }, "Preflight 通过"],
    ["apply", async (p) => {
      await p.getByTestId("apply").click();
      await p.waitForTimeout(400);
    }, "Apply 进行中"],
    ["applied", async (p) => {
      await p.getByTestId("tracked-operation").waitFor({ timeout: 15000 });
      await p.waitForTimeout(6000);
    }, "Applied"],
  ] });
  await cap({ section: "07-admin", page: "config-preflight-fail", scenario: "pmgc-normal", route: "/#/admin?tab=config", ws: "pmgc", full: true, prep: async (p) => {
    await p.getByTestId("new-draft").click();
    const ta = p.getByTestId("draft-body");
    const v = JSON.parse(await ta.inputValue());
    v.infra.business_vlans[0].vlan = 5000;
    v.infra.firewall.ha_mode = "standalone";
    await ta.fill(JSON.stringify(v, null, 2));
    await p.getByTestId("save-draft").click();
    await p.waitForTimeout(1500);
    await p.getByTestId("run-preflight").click();
    await p.getByTestId("preflight-result").waitFor({ timeout: 10000 });
  }, note: "Preflight 失败（VLAN 越界、HA 模式无效）" });
  await cap({ section: "07-admin", page: "config-invalid-json", scenario: "pmgc-normal", route: "/#/admin?tab=config", ws: "pmgc", prep: async (p) => {
    await p.getByTestId("new-draft").click();
    await p.getByTestId("draft-body").fill('{"basics": ');
  } });
  await cap({ section: "07-admin", page: "config-notify", scenario: "pmgc-normal", route: "/#/admin?tab=config", ws: "pmgc", prep: async (p) => {
    await p.getByTestId("new-draft").click();
    await p.getByTestId("config-notify-section").scrollIntoViewIfNeeded();
  }, note: "飞书通知配置（未启用，不发送）" });
  await cap({ section: "07-admin", page: "identity-review", scenario: "pmgc-normal", route: "/#/admin?tab=identity", ws: "pmgc", full: true, prep: async (p) => {
    await p.getByTestId("review-row").first().click().catch(() => undefined);
  }, note: "设备身份未确认（同一地址两个主机名）" });
  await cap({ section: "07-admin", page: "admin-config", scenario: "pmgc-operator", route: "/#/admin?tab=config", ws: "pmgc", user: "oper", full: true });

  // ---- 08-system-health --------------------------------------------
  await cap({ section: "08-system-health", page: "health", scenario: "pmgc-normal", route: "/#/health", ws: "pmgc", full: true, wait: 5000 });
  await cap({ section: "08-system-health", page: "health", scenario: "blank-unconfigured", route: "/#/health", ws: "blank", full: true });

  // ---- 10-mobile / 11-english --------------------------------------
  for (const [v, r] of [["infra", "/#/infra"], ["ping", "/#/ping"], ["event", "/#/event"], ["topology", "/#/topology"], ["diag", "/#/diag"], ["admin-config", "/#/admin?tab=config"], ["health", "/#/health"]] as const) {
    await cap({ section: "10-mobile", page: v, scenario: "pmgc-normal", route: r, ws: "pmgc", size: "mobile", full: true });
    await cap({ section: "11-english", page: v, scenario: "pmgc-normal", route: r, ws: "pmgc", lang: "en-US", full: v !== "event" && v !== "topology" });
  }
  await cap({ section: "10-mobile", page: "login", scenario: "anonymous", route: "/#/infra", user: null, size: "mobile" });
  await cap({ section: "10-mobile", page: "nav-menu", scenario: "pmgc-normal", route: "/#/infra", ws: "pmgc", size: "mobile", prep: async (p) => {
    await p.getByRole("button", { name: /菜单|menu/i }).first().click();
  } });
  await cap({ section: "11-english", page: "screen-tournament-64-233", scenario: "pmgc-normal", route: "/#/screen/tournament?ws=pmgc&lang=en-US", ws: "pmgc", lang: "en-US" });
  await cap({ section: "11-english", page: "screen-tournament-6", scenario: "six-normal", route: "/#/screen/tournament?ws=six&lang=en-US", ws: "six", lang: "en-US" });
  await cap({ section: "11-english", page: "precheck", scenario: "pmgc-normal", route: "/#/event?mode=precheck", ws: "pmgc", lang: "en-US", full: true });
  await cap({ section: "11-english", page: "login", scenario: "anonymous", route: "/#/infra", user: null, lang: "en-US" });

  // ---- anomaly scenarios (pmgc) ------------------------------------
  const anomalies: [string, Record<string, unknown>, string][] = [
    ["pmgc-isp-down", { profiles: { "172.16.64.1#11": "down", "203.0.113.1": "down" } }, "CT-1G WAN 端口 down、网关不可达"],
    ["pmgc-switch-offline", { profiles: { "172.16.64.33": "down", "172.16.64.22": "down" } }, "PLAYER-SW-3、STAGE-B-3850 离线（ICMP/SNMP 无响应）"],
    ["pmgc-stale", { staleWs: ["pmgc"] }, "数据源 10 分钟无新样本"],
    ["pmgc-source-error", { errorWs: ["pmgc"] }, "Prometheus 查询返回 503"],
    ["pmgc-empty", { emptyWs: ["pmgc"] }, "查询成功但无任何样本"],
  ];
  for (const [name, ctl, note] of anomalies) {
    await scenario(ctl, name === "pmgc-stale" ? 25000 : 16000);
    await cap({ section: "01-infra", page: "infra", scenario: name, route: "/#/infra", ws: "pmgc", full: true, note });
    await cap({ section: "02-ping", page: "ping", scenario: name, route: "/#/ping", ws: "pmgc", full: true, note });
    await cap({ section: "03-event", page: "event-tournament-64-233", scenario: name, route: "/#/event", ws: "pmgc", note });
    if (name !== "pmgc-isp-down") await cap({ section: "08-system-health", page: "health", scenario: name, route: "/#/health", ws: "pmgc", full: true, note });
    if (name === "pmgc-switch-offline") await cap({ section: "04-topology", page: "topology", scenario: name, route: "/#/topology", ws: "pmgc", note });
  }
  await scenario({}, 1000);

  writeFileSync(join(OUT, "manifest.json"), JSON.stringify({ started, finished: new Date().toISOString(), entries: manifest, not_verified: notVerified }, null, 1));
  console.log(`captured ${manifest.length}, not verified ${notVerified.length}`);
  await closeBrowser();
}

main().catch(async (e) => {
  console.error(e);
  writeFileSync(join(OUT, "manifest.json"), JSON.stringify({ entries: manifest, not_verified: notVerified, fatal: String(e) }, null, 1));
  await closeBrowser();
  process.exit(1);
});
