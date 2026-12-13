// UI-R1 visual comparison review book builder (design research only).
// Usage:
//   node build-book.mjs <baselineShotsDir> <protoOutDir> <outDir> [productMetrics.json]
// baselineShotsDir: tools/v2/visual-baseline run.sh output "shots" directory (real product, synthetic data),
//                   or ../reference/product-135b19a (pre-converted base-*.jpg committed for the review artifact)
// protoOutDir:      capture.mjs output directory (contains proto/*.jpg and proto-metrics.json)
// outDir:           destination; writes book.html, book.css-free single page, img/*.jpg
// Nothing here touches the product build; output belongs in a scratch directory, not in git.
import { createRequire } from "node:module";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const require = createRequire(import.meta.url);
const { chromium } = require("playwright");
const here = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(here, "..");
const [baseDir, protoDir, outDir, prodMetricsFile] = process.argv.slice(2);
if (!baseDir || !protoDir || !outDir) {
  console.error("usage: node build-book.mjs <baselineShotsDir> <protoOutDir> <outDir> [productMetrics.json]");
  process.exit(2);
}
fs.mkdirSync(path.join(outDir, "img"), { recursive: true });

const PM = JSON.parse(fs.readFileSync(path.join(protoDir, "proto-metrics.json"), "utf8"));
const pm = Object.fromEntries(PM.map((r) => [r.id, r]));
const prod = prodMetricsFile && fs.existsSync(prodMetricsFile) ? JSON.parse(fs.readFileSync(prodMetricsFile, "utf8")) : null;

// b = baseline file relative to shots dir; p = prototype capture ids. First p is the recommendation.
const SECTIONS = [
  { h: "0. 第二轮审查修订（rev2）", doc: "DECISION-REPORT §13", rows: [
    { t: "5v5 A 趋势高度 48 / 64（推荐）/ 80px @1080p", b: [], p: ["rev2-5v5-A-ch64-fhd", "rev2-5v5-A-ch48-fhd", "rev2-5v5-A-ch80-fhd"] },
    { t: "5v5 A 趋势高度 @4K", b: [], p: ["rev2-5v5-A-ch64-uhd", "rev2-5v5-A-ch48-uhd", "rev2-5v5-A-ch80-uhd"] },
    { t: "时间窗 15（推荐，现有合同）/ 10 分钟（需后端）· V1 兼容 5 s 采样", b: [], p: ["rev2-5v5-A-win15", "rev2-5v5-A-win10", "rev2-5v5-A-step5-v1"] },
    { t: "数据源故障（斜纹）与缺样本 / 丢包 / 离线区分", b: [], p: ["rev2-5v5-src"] },
    { t: "64 人两层：登录态完整 IP（最长 IPv4）@1080p / 1440×900", b: [], p: ["rev2-tournament-64-2layer-A-ipw-fhd", "rev2-tournament-64-2layer-A-ipw-wx", "rev2-tournament-64-2layer-B-ipw-fhd", "rev2-tournament-64-2layer-B-ipw-wx"] },
    { t: "64 人 233：登录态完整 IP", b: [], p: ["rev2-tournament-64-233-A-ipw-fhd", "rev2-tournament-64-233-A-ipw-wx", "rev2-tournament-64-233-B-ipw-fhd", "rev2-tournament-64-233-B-ipw-wx"] },
    { t: "64 人 332：登录态完整 IP", b: [], p: ["rev2-tournament-64-332-A-ipw-fhd", "rev2-tournament-64-332-A-ipw-wx", "rev2-tournament-64-332-B-ipw-fhd", "rev2-tournament-64-332-B-ipw-wx"] },
    { t: "六队完整 IP · 64 人 Kiosk（IP 仍为 0）", b: [], p: ["rev2-tournament-6-A-ipw", "rev2-tournament-64-2layer-kiosk-ipw"] },
    { t: "每选手统计与事件移到 诊断 → 延迟历史", b: [], p: ["rev2-diag-lat-stats"] },
    { t: "共享时间选择器：框选缩放进入历史 / 预设 1h 历史", b: [], p: ["rev2-ping-zoom-history", "rev2-ping-history-1h"] },
    { t: "高级 JSON：明文凭据被拒绝 / 封装形式", b: [], p: ["rev2-admin-C-json-plaintext", "rev2-admin-C-json-sealed"] },
  ] },
  { h: "1. Event · 5v5", doc: "DECISION-REPORT §2.2", rows: [
    { t: "1080p 赛事全屏", b: ["match-5v5/screen-tournament__1080p__zh-CN__admin.png"], p: ["event-match-5v5-A-anom", "event-match-5v5-B-anom"] },
    { t: "1080p 正常场景", b: [], p: ["event-match-5v5-A-normal", "event-match-5v5-B-normal"] },
    { t: "4K", b: ["match-5v5/screen-tournament__4k__zh-CN__admin.png"], p: ["event-match-5v5-A-anom-uhd"] },
    { t: "1440×900 / 2560×1440", b: [], p: ["event-match-5v5-A-anom-wx", "event-match-5v5-A-anom-qhd"] },
    { t: "Kiosk", b: ["match-5v5/kiosk__1080p__zh-CN__kiosk.png"], p: ["event-match-5v5-A-anom-kiosk"] },
    { t: "English", b: ["match-5v5/screen-tournament__1080p__en-US__admin.png"], p: ["event-match-5v5-A-anom-en"] },
    { t: "ISP 1 / 3 / 4 条", b: [], p: ["event-match-5v5-A-normal-isp1", "event-match-5v5-A-normal-isp3", "event-match-5v5-A-normal-isp4"] },
    { t: "纵轴固定 0–100ms（Owner 选项 O1）/ 数据源断开", b: [], p: ["event-match-5v5-A-anom-fixed100", "event-match-5v5-A-src"] },
    { t: "控制台内嵌（非全屏）", b: ["match-5v5/event-live__1080p__zh-CN__admin.png"], p: ["event-match-5v5-A-console"] },
    { t: "移动端 390×844", b: ["match-5v5/screen-tournament__mobile__zh-CN__admin.png"], p: ["event-match-5v5-A-anom-mob"] },
  ] },
  { h: "2. Event · 六队", doc: "DECISION-REPORT §2.3", rows: [
    { t: "1080p", b: ["tournament-6/screen-tournament__1080p__zh-CN__admin.png"], p: ["event-tournament-6-A-anom", "event-tournament-6-B-anom"] },
    { t: "4K / 2560×1440", b: ["tournament-6/screen-tournament__4k__zh-CN__admin.png"], p: ["event-tournament-6-A-anom-uhd", "event-tournament-6-A-anom-qhd"] },
    { t: "English / 1440×900", b: [], p: ["event-tournament-6-A-anom-en", "event-tournament-6-A-anom-wx"] },
    { t: "移动端", b: ["tournament-6/screen-tournament__mobile__zh-CN__admin.png"], p: ["event-tournament-6-A-anom-mob"] },
  ] },
  { h: "3. Event · 64 人两层", doc: "DECISION-REPORT §2.4", rows: [
    { t: "1080p", b: ["large-64-2layer/screen-tournament__1080p__zh-CN__admin.png"], p: ["event-tournament-64-2layer-A-anom", "event-tournament-64-2layer-B-anom"] },
    { t: "4K / 1440×900", b: ["large-64-2layer/screen-tournament__4k__zh-CN__admin.png"], p: ["event-tournament-64-2layer-A-anom-uhd", "event-tournament-64-2layer-A-anom-wx"] },
    { t: "赛前检查", b: ["large-64-2layer/event-precheck__1080p__zh-CN__admin.png"], p: ["event-tournament-64-2layer-precheck"] },
    { t: "Kiosk", b: ["large-64-2layer/kiosk__1080p__zh-CN__kiosk.png"], p: ["event-tournament-64-2layer-A-anom-kiosk"] },
    { t: "移动端", b: ["large-64-2layer/screen-tournament__mobile__zh-CN__admin.png"], p: ["event-tournament-64-2layer-A-anom-mob"] },
  ] },
  { h: "4. Event · 64 人 233", doc: "DECISION-REPORT §2.4", rows: [
    { t: "1080p", b: ["large-64/screen-tournament__1080p__zh-CN__admin.png"], p: ["event-tournament-64-233-A-anom", "event-tournament-64-233-B-anom"] },
    { t: "2560×1440 / 4K", b: ["large-64/screen-tournament__1440p__zh-CN__admin.png", "large-64/screen-tournament__4k__zh-CN__admin.png"], p: ["event-tournament-64-233-A-anom-qhd", "event-tournament-64-233-A-anom-uhd"] },
    { t: "English", b: ["large-64/screen-tournament__1080p__en-US__admin.png"], p: ["event-tournament-64-233-A-anom-en"] },
  ] },
  { h: "5. Event · 64 人 332", doc: "DECISION-REPORT §2.4", rows: [
    { t: "1080p", b: ["large-64-332/screen-tournament__1080p__zh-CN__admin.png"], p: ["event-tournament-64-332-A-anom", "event-tournament-64-332-B-anom"] },
    { t: "4K", b: ["large-64-332/screen-tournament__4k__zh-CN__admin.png"], p: ["event-tournament-64-332-A-anom-uhd"] },
  ] },
  { h: "6. Infra", doc: "DECISION-REPORT §3", rows: [
    { t: "1080p（产品为 15 分钟预热后）", b: ["large-64/infra-warm__1080p__zh-CN__admin.png"], p: ["infra-A-anom", "infra-B-anom"] },
    { t: "单防火墙 / 4 ISP + 展开历史", b: [], p: ["infra-A-anom-single", "infra-A-anom-isp4-hist"] },
    { t: "1440×900 / 2560×1440", b: ["large-64/infra__1440p__zh-CN__admin.png"], p: ["infra-A-anom-wx", "infra-A-anom-qhd"] },
    { t: "English / 数据源断开", b: ["large-64/infra-warm__1080p__en-US__admin.png"], p: ["infra-A-anom-en", "infra-A-src"] },
    { t: "移动端", b: ["large-64/infra__mobile__zh-CN__admin.png"], p: ["infra-A-anom-mob"] },
  ] },
  { h: "7. Ping", doc: "DECISION-REPORT §4", rows: [
    { t: "产品（预热后）/ 原型 30 目标", b: ["large-64/ping-warm__1080p__zh-CN__admin.png"], p: ["ping-A-30-anom", "ping-B-30-anom"] },
    { t: "10 目标", b: [], p: ["ping-A-10-anom", "ping-B-10-anom"] },
    { t: "60 目标", b: [], p: ["ping-A-60-anom", "ping-B-60-anom"] },
    { t: "多目标对比", b: ["large-64/ping-compare-warm__1080p__zh-CN__admin.png"], p: ["ping-A-30-compare"] },
    { t: "自定义 Ping / 2560×1440 60 目标", b: [], p: ["ping-custom", "ping-A-60-qhd"] },
    { t: "移动端", b: ["large-64/ping__mobile__zh-CN__admin.png"], p: ["ping-A-30-mob"] },
  ] },
  { h: "8. Admin", doc: "DECISION-REPORT §7", rows: [
    { t: "配置管理主界面", b: ["large-64/admin-config__1080p__zh-CN__admin.png"], p: ["admin-A-isp", "admin-A-sw"] },
    { t: "防火墙 / Cisco DHCP 模块", b: [], p: ["admin-A-fw", "admin-A-dhcp"] },
    { t: "设备身份确认", b: ["large-64/admin-identity__1080p__zh-CN__admin.png"], p: ["admin-A-ident"] },
    { t: "版本与恢复 / 凭据", b: [], p: ["admin-A-rev", "admin-A-cred"] },
    { t: "赛事布局", b: ["large-64/admin-stage__1080p__zh-CN__admin.png"], p: ["admin-A-layout"] },
    { t: "B 首次部署向导", b: [], p: ["admin-B-step0", "admin-B-step7", "admin-B-step8"] },
    { t: "C 高级 JSON / English / 移动端", b: [], p: ["admin-C-json", "admin-A-isp-en", "admin-A-isp-mob"] },
  ] },
  { h: "9. Diagnostics / Cisco DHCP", doc: "DECISION-REPORT §6", rows: [
    { t: "DHCP（SSH）", b: ["dhcp-cisco-ssh/diag-dhcp-leases__1080p__zh-CN__admin.png"], p: ["diag-A-dhcp-anom"] },
    { t: "冷却中 / Telnet", b: ["dhcp-cisco-telnet/diag-dhcp-pools__1080p__zh-CN__admin.png"], p: ["diag-A-dhcp-cooldown", "diag-A-dhcp-telnet"] },
    { t: "延迟历史", b: ["large-64/diag-seat-warm__1080p__zh-CN__admin.png"], p: ["diag-A-lat"] },
    { t: "iPerf3 / 告警与通知", b: [], p: ["diag-A-iperf", "diag-A-alert-anom"] },
    { t: "B 诊断总览", b: ["large-64/diag__1080p__zh-CN__admin.png"], p: ["diag-B-overview"] },
    { t: "English / 移动端", b: ["dhcp-cisco-telnet/diag-dhcp-pools__mobile__zh-CN__admin.png"], p: ["diag-A-dhcp-en", "diag-A-dhcp-mob"] },
  ] },
  { h: "10. Topology", doc: "DECISION-REPORT §5", rows: [
    { t: "1080p", b: ["large-64/topology__1080p__zh-CN__admin.png"], p: ["topo-A-anom", "topo-B-anom"] },
    { t: "选中设备 Inspector", b: ["large-64/topology-node__1080p__zh-CN__admin.png"], p: ["topo-A-node"] },
    { t: "English / 1440×900", b: [], p: ["topo-A-en", "topo-A-wx"] },
  ] },
  { h: "11. System Health", doc: "DECISION-REPORT §8", rows: [
    { t: "1080p", b: ["large-64/health__1080p__zh-CN__admin.png"], p: ["health-normal", "health-anom"] },
    { t: "数据源断开 / English", b: [], p: ["health-src", "health-src-en"] },
    { t: "移动端", b: ["large-64/health__mobile__zh-CN__admin.png"], p: ["health-src-mob"] },
  ] },
];

const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

function md(src) {
  // Minimal Markdown for our own reports: headings, tables, lists, quotes, code, bold, inline code, links.
  const inline = (s) => esc(s)
    .replace(/`([^`]+)`/g, "<code>$1</code>")
    .replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>")
    .replace(/\[([^\]]+)\]\(([^)]+)\)/g, (m, t, u) => '<a href="' + (u.endsWith(".md") ? "#" + u.replace(/\W/g, "") : u) + '">' + t + "</a>");
  const out = []; const L = src.split("\n"); let i = 0;
  while (i < L.length) {
    const l = L[i];
    if (/^```/.test(l)) { const b = []; i++; while (i < L.length && !/^```/.test(L[i])) b.push(L[i++]); i++; out.push("<pre>" + esc(b.join("\n")) + "</pre>"); continue; }
    const h = l.match(/^(#{1,4}) (.*)/); if (h) { out.push("<h" + (h[1].length + 1) + ">" + inline(h[2]) + "</h" + (h[1].length + 1) + ">"); i++; continue; }
    if (/^\|/.test(l)) {
      const rows = []; while (i < L.length && /^\|/.test(L[i])) rows.push(L[i++]);
      const cells = (r) => r.replace(/^\||\|$/g, "").split("|").map((c) => c.trim());
      const head = cells(rows[0]); const body = rows.slice(2).map(cells);
      out.push("<table><thead><tr>" + head.map((c) => "<th>" + inline(c) + "</th>").join("") + "</tr></thead><tbody>" + body.map((r) => "<tr>" + r.map((c) => "<td>" + inline(c) + "</td>").join("") + "</tr>").join("") + "</tbody></table>");
      continue;
    }
    if (/^> /.test(l)) { const b = []; while (i < L.length && /^> /.test(L[i])) b.push(inline(L[i++].slice(2))); out.push("<blockquote>" + b.join("<br>") + "</blockquote>"); continue; }
    if (/^\s*([-*]|\d+\.) /.test(l)) {
      const items = []; const ordered = /^\s*\d+\./.test(l);
      while (i < L.length && /^\s*([-*]|\d+\.) /.test(L[i])) { const ind = L[i].match(/^\s*/)[0].length; items.push((ind ? '<li class="sub">' : "<li>") + inline(L[i].replace(/^\s*([-*]|\d+\.) /, "")) + "</li>"); i++; }
      out.push((ordered ? "<ol>" : "<ul>") + items.join("") + (ordered ? "</ol>" : "</ul>")); continue;
    }
    if (!l.trim()) { i++; continue; }
    const p = []; while (i < L.length && L[i].trim() && !/^(#|\||> |```|\s*([-*]|\d+\.) )/.test(L[i])) p.push(inline(L[i++]));
    out.push("<p>" + p.join("<br>") + "</p>");
  }
  return out.join("\n");
}

const browser = await chromium.launch();
const page = await browser.newPage();
async function toJpeg(png, dst, maxW = 1600) {
  const b64 = fs.readFileSync(png).toString("base64");
  const res = await page.evaluate(async ([d, mw]) => {
    const im = new Image(); im.src = "data:image/png;base64," + d; await im.decode();
    const s = Math.min(1, mw / im.naturalWidth); const c = document.createElement("canvas");
    c.width = Math.round(im.naturalWidth * s); c.height = Math.round(im.naturalHeight * s);
    c.getContext("2d").drawImage(im, 0, 0, c.width, c.height);
    return { url: c.toDataURL("image/jpeg", 0.8), w: im.naturalWidth, h: im.naturalHeight };
  }, [b64, maxW]);
  fs.writeFileSync(dst, Buffer.from(res.url.split(",")[1], "base64"));
  return res;
}

const missing = [];
function metric(id) {
  const r = pm[id]; if (!r) return "";
  const bits = [r.w + "×" + r.h, "图表 " + r.chartPct + "%", "读数 " + r.readPct + "%", "面板 " + r.panelPct + "%", "最小字号 " + Math.round(r.minFont * 10) / 10 + "px"];
  if (r.rttPx) bits.push("RTT " + r.rttPx.toFixed(1) + "px");
  if (r.seats) bits.push("座位 " + r.seatsVisible + "/" + r.seats);
  if (r.targets) bits.push("首屏目标 " + r.targetsVisible + "/" + r.targets);
  if (r.ipTotal) bits.push("IP " + r.ipShown + "/" + r.ipTotal);
  if (r.sparePct) bits.push("卡片下方剩余 " + r.sparePct + "%");
  const bad = [r.errs?.length && "错误", r.hOverflow && "横向溢出", r.vOverflow && "纵向溢出", r.unexpectedTrunc?.length && "截断", r.overlaps && "重叠", r.teamOverflow && "队伍卡溢出"].filter(Boolean);
  bits.push(bad.length ? '<b class="bad">' + bad.join("/") + "</b>" : '<span class="ok">检查 0 问题</span>');
  return bits.join(" · ");
}

let body = "";
let nb = 0;
for (const sec of SECTIONS) {
  body += '<section><h2 id="' + esc(sec.h.replace(/\W/g, "")) + '">' + esc(sec.h) + ' <small>' + esc(sec.doc) + "</small></h2>";
  for (const row of sec.rows) {
    body += '<div class="row"><h3>' + esc(row.t) + '</h3><div class="pair">';
    for (const b of row.b) {
      const src = path.join(baseDir, b);
      const name = "base-" + b.replace(/[\/]/g, "_").replace(/\.png$/, ".jpg");
      let r;
      if (fs.existsSync(src)) r = await toJpeg(src, path.join(outDir, "img", name));
      else if (fs.existsSync(path.join(baseDir, name))) { fs.copyFileSync(path.join(baseDir, name), path.join(outDir, "img", name)); r = await page.evaluate(async (d) => { const im = new Image(); im.src = "data:image/jpeg;base64," + d; await im.decode(); return { w: im.naturalWidth, h: im.naturalHeight }; }, fs.readFileSync(path.join(baseDir, name)).toString("base64")); }
      else { missing.push(b); continue; }
      nb++;
      body += '<figure class="base"><figcaption><span class="tag b">当前产品 RC.2+P1</span> ' + esc(b) + " · " + r.w + "×" + r.h + '</figcaption><a href="img/' + name + '"><img loading="lazy" src="img/' + name + '"></a></figure>';
    }
    row.p.forEach((id, k) => {
      const src = path.join(protoDir, "proto", id + ".jpg");
      if (!fs.existsSync(src)) { missing.push(id); return; }
      fs.copyFileSync(src, path.join(outDir, "img", "proto-" + id + ".jpg"));
      const tag = /^rev2-/.test(id) ? '<span class="tag r">原型 · rev2</span>' : k === 0 && /-A-|^admin-A|^diag-A/.test(id) ? '<span class="tag r">原型 · 推荐</span>' : /-B-|^admin-[BC]|^diag-B|^topo-B|^infra-B|^ping-B/.test(id) ? '<span class="tag a">原型 · 备选</span>' : '<span class="tag r">原型</span>';
      body += '<figure><figcaption>' + tag + " " + esc(id) + "<br><small>" + metric(id) + '</small></figcaption><a href="img/proto-' + id + '.jpg"><img loading="lazy" src="img/proto-' + id + '.jpg"></a></figure>';
    });
    body += "</div></div>";
  }
  body += "</section>";
}

let prodTable = "";
if (prod) {
  const rows = (Array.isArray(prod) ? prod : Object.values(prod)).filter((r) => r.layout); // event screens only; console pages are not comparable
  const keys = Object.keys(rows[0] || {}).filter((k) => typeof rows[0][k] !== "object");
  prodTable = "<h2 id=\"prodmetrics\">当前产品空间测量（同一测量方法）</h2><table><thead><tr>" + keys.map((k) => "<th>" + esc(k) + "</th>").join("") + "</tr></thead><tbody>" + rows.map((r) => "<tr>" + keys.map((k) => "<td>" + esc(r[k] ?? "") + "</td>").join("") + "</tr>").join("") + "</tbody></table>";
}

const protoTable = "<h2 id=\"protometrics\">原型量化检查（${PM.length} 个状态）</h2><table><thead><tr><th>状态</th><th>视口</th><th>图表%</th><th>读数%</th><th>面板%</th><th>最小字号</th><th>RTT px</th><th>座位</th><th>登录态 IP</th><th>首屏目标</th><th>问题</th></tr></thead><tbody>" +
  PM.map((r) => "<tr><td>" + esc(r.id) + "</td><td>" + r.w + "×" + r.h + "</td><td>" + r.chartPct + "</td><td>" + r.readPct + "</td><td>" + r.panelPct + "</td><td>" + r.minFont + "</td><td>" + (r.rttPx ? r.rttPx.toFixed(1) : "") + "</td><td>" + (r.seats ? r.seatsVisible + "/" + r.seats : "") + "</td><td>" + (r.ipTotal ? r.ipShown + "/" + r.ipTotal : "") + "</td><td>" + (r.targets ? r.targetsVisible + "/" + r.targets : "") + "</td><td>" +
    ((r.errs?.length || 0) + (r.hOverflow ? 1 : 0) + (r.vOverflow ? 1 : 0) + (r.unexpectedTrunc?.length || 0) + (r.overlaps || 0) + (r.teamOverflow || 0) + (r.ipTexts || 0) + (r.links || 0)) + "</td></tr>").join("") + "</tbody></table>";

const spec = fs.readFileSync(path.join(root, "DESIGN-SPEC.md"), "utf8");
const report = fs.readFileSync(path.join(root, "DECISION-REPORT.md"), "utf8");
const toc = SECTIONS.map((s) => '<a href="#' + esc(s.h.replace(/\W/g, "")) + '">' + esc(s.h) + "</a>").join("");

const html = `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Monitor V2 UI-R1 视觉对比审查册</title>
<meta name="claude:search" content="Monitor V2 UI-R1 视觉对比审查册：当前产品截图与设计原型截图逐页对比，含设计规范与设计决策报告">
<style>
:root{color-scheme:dark;--bg0:#0B0E14;--bg1:#12161F;--bg2:#181E2A;--line:#232B3A;--t1:#E6EAF2;--t2:#AEB7C7;--t3:#7E889A;--acc:#4C9AFF;--ok:#10B981;--warn:#F59E0B;--crit:#EF4444}
*{box-sizing:border-box}body{margin:0;background:var(--bg0);color:var(--t1);font:14px/1.55 Inter,"Segoe UI","PingFang SC","Microsoft YaHei",system-ui,sans-serif}
header{position:sticky;top:0;z-index:5;background:var(--bg1);border-bottom:1px solid var(--line);padding:8px 16px;display:flex;gap:12px;align-items:center;flex-wrap:wrap}
header b{font-size:15px}header nav{display:flex;gap:4px;flex-wrap:wrap}header a{color:var(--t2);text-decoration:none;padding:2px 8px;border-radius:4px;font-size:12px}header a:hover{background:var(--bg2);color:var(--t1)}
.badge{border:1px dashed var(--warn);color:var(--warn);padding:1px 8px;border-radius:4px;font-size:12px}
main{padding:16px 24px;max-width:2000px;margin:0 auto}
section{margin:24px 0 40px}h2{font-size:18px;border-bottom:1px solid var(--line);padding-bottom:6px}h2 small{color:var(--t3);font-weight:400;font-size:12px}
h3{font-size:14px;color:var(--t2);margin:16px 0 8px}
.pair{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,560px),1fr));gap:12px;align-items:start}
figure{margin:0;background:var(--bg1);border:1px solid var(--line);border-radius:6px;overflow:hidden}figure.base{border-color:#3a4252}
figcaption{padding:6px 10px;font-size:12px;color:var(--t2);border-bottom:1px solid var(--line)}figcaption small{color:var(--t3)}
figure img{display:block;width:100%;height:auto}
.tag{display:inline-block;padding:0 6px;border-radius:3px;font-size:11px;font-weight:600}.tag.b{background:#2a3140;color:var(--t1)}.tag.r{background:#0f3d2e;color:#6EE7B7}.tag.a{background:#1d2c46;color:#93C5FD}
.ok{color:#6EE7B7}.bad{color:#F87171}
table{border-collapse:collapse;width:100%;font-size:12px;margin:8px 0 16px;display:block;overflow-x:auto}th,td{border-bottom:1px solid var(--line);padding:4px 8px;text-align:left;vertical-align:top}th{color:var(--t3);font-weight:500;background:var(--bg1);position:sticky;top:0}
.doc{background:var(--bg1);border:1px solid var(--line);border-radius:6px;padding:8px 24px;margin:24px 0}
.doc h2{font-size:20px}.doc h3{font-size:16px;color:var(--t1)}.doc h4{font-size:14px}code{background:var(--bg2);padding:0 4px;border-radius:3px;font-size:12px}
blockquote{margin:8px 0;padding:6px 12px;border-left:3px solid var(--warn);background:var(--bg2);color:var(--t2)}li.sub{margin-left:20px;list-style:circle}a{color:var(--acc)}
.intro{color:var(--t2);max-width:1100px}
</style></head><body>
<header><b>Monitor V2 UI-R1 视觉对比审查册</b><span class="badge">设计原型 / 模拟数据</span><nav>${toc}<a href="#protometrics">原型测量</a>${prod ? '<a href="#prodmetrics">产品测量</a>' : ""}<a href="#spec">设计规范</a><a href="#report">决策报告</a></nav></header>
<main>
<p class="intro">左侧（灰框）为当前产品：main <code>135b19a</code>（RC.2 + #192/#193/#194 P1 修复）在隔离 worktree 中运行仓库自带视觉基线脚本，使用合成数据与模拟 Cisco 交换机。右侧为 UI-R1 交互原型截图，同一布局与同一视口；“推荐”在前，“备选”在后。P2/P3（UX-06～17）仍在修复中，左侧截图中的这些问题不计为 UI-R1 新缺陷。截图数：产品 ${"${NB}"} 张；原型共测量 ${PM.length} 个状态，本册展示其中与产品对应或代表性的部分。点击图片查看原尺寸。</p>
${body}
${protoTable}
${prodTable}
<div class="doc" id="spec">${md(spec)}</div>
<div class="doc" id="report">${md(report)}</div>
</main></body></html>`;
fs.writeFileSync(path.join(outDir, "book.html"), html.replace("${NB}", String(nb)));
await browser.close();
console.log("book written:", path.join(outDir, "book.html"), "baseline images:", nb, "missing:", missing.length ? missing.join(", ") : "none");
