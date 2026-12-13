import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Visual baseline only (Refs #191): builds the offline review book
// (index.html) next to the screenshots of capture.ts. The page embeds the
// manifest, the page inventory and the issue list as JSON and references
// the PNGs by relative path, so it opens from file:// without a server.
//
//   node --experimental-strip-types web/visual-baseline/book.ts <out-dir>

const here = fileURLToPath(new URL(".", import.meta.url));
const out = resolve(process.argv[2] ?? "visual-baseline-out");
const manifest = JSON.parse(readFileSync(join(out, "manifest.json"), "utf8"));
const read = (f: string) => (existsSync(join(here, "review", f)) ? JSON.parse(readFileSync(join(here, "review", f), "utf8")) : []);
const issues = read("issues.json");
const pages = read("pages.json");
const env = {
  commit: process.env.VB_COMMIT ?? "unknown",
  product_commit: process.env.VB_PRODUCT_COMMIT ?? "unknown",
  generated: new Date().toISOString(),
  browser: process.env.VB_BROWSER ?? "Chromium (Playwright)",
  note: "所有截图来自当前产品二进制（内嵌前端）实际运行的浏览器页面；数据为合成模拟数据，不是现场验收证据。",
};

const SECTIONS: [string, string][] = [
  ["01-infra", "01 Infra 基础设施"],
  ["02-ping", "02 Ping 延迟"],
  ["03-event", "03 Event 赛事"],
  ["04-topology", "04 Topology 拓扑"],
  ["05-diagnostics", "05 Diagnostics 诊断"],
  ["06-dhcp-cisco", "06 DHCP（Cisco）"],
  ["07-admin", "07 Admin 管理与配置"],
  ["08-system-health", "08 System Health"],
  ["09-common", "09 公共界面"],
  ["10-mobile", "10 移动端 390×844"],
  ["11-english", "11 English"],
];

const data = JSON.stringify({ manifest, issues, pages, env, sections: SECTIONS }).replace(/</g, "\\u003c");

const html = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Monitor V2 视觉基线</title>
<style>
:root{--bg:#0b0f17;--bg2:#121826;--bg3:#1a2233;--fg:#e2e8f0;--mut:#94a3b8;--line:#263045;--acc:#38bdf8;--p0:#ef4444;--p1:#f97316;--p2:#eab308;--p3:#64748b}
@media (prefers-color-scheme: light){:root:not([data-theme="dark"]){--bg:#f8fafc;--bg2:#ffffff;--bg3:#eef2f7;--fg:#0f172a;--mut:#475569;--line:#d6dde8;--acc:#0369a1}}
:root[data-theme="light"]{--bg:#f8fafc;--bg2:#ffffff;--bg3:#eef2f7;--fg:#0f172a;--mut:#475569;--line:#d6dde8;--acc:#0369a1}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:14px/1.5 system-ui,-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}
header{position:sticky;top:0;z-index:5;background:var(--bg2);border-bottom:1px solid var(--line);padding:10px 16px;display:flex;flex-wrap:wrap;gap:8px 16px;align-items:center}
header h1{font-size:16px;margin:0}header .meta{color:var(--mut);font-size:12px}
.layout{display:flex;min-height:calc(100vh - 52px)}
nav{width:240px;flex:none;border-right:1px solid var(--line);padding:12px 8px;position:sticky;top:52px;height:calc(100vh - 52px);overflow:auto;background:var(--bg2)}
nav button{display:flex;justify-content:space-between;width:100%;text-align:left;background:none;border:0;color:var(--fg);padding:6px 8px;border-radius:6px;cursor:pointer;font:inherit}
nav button:hover{background:var(--bg3)}nav button[aria-current=true]{background:var(--bg3);color:var(--acc)}
nav .cnt{color:var(--mut);font-size:12px}nav hr{border:0;border-top:1px solid var(--line);margin:8px 0}
main{flex:1;min-width:0;padding:16px}
.filters{display:flex;flex-wrap:wrap;gap:8px;margin-bottom:12px}
.filters select,.filters input{background:var(--bg2);color:var(--fg);border:1px solid var(--line);border-radius:6px;padding:4px 8px;font:inherit}
.group{margin:0 0 20px}.group h3{font-size:14px;margin:0 0 8px;display:flex;gap:8px;align-items:baseline}.group h3 small{color:var(--mut);font-weight:400}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(300px,1fr));gap:12px}
.card{background:var(--bg2);border:1px solid var(--line);border-radius:8px;overflow:hidden;display:flex;flex-direction:column}
.card img{width:100%;height:190px;object-fit:cover;object-position:top;cursor:zoom-in;background:#000;display:block}
.card .cap{padding:8px;font-size:12px;color:var(--mut);display:flex;flex-direction:column;gap:4px}
.card .cap b{color:var(--fg);font-weight:600;word-break:break-all}
.tags{display:flex;flex-wrap:wrap;gap:4px}.tag{border:1px solid var(--line);border-radius:4px;padding:0 5px;font-size:11px}
.tag.issue{cursor:pointer;color:var(--acc)}
.sev{display:inline-block;min-width:26px;text-align:center;border-radius:4px;color:#fff;font-size:11px;font-weight:700;padding:0 4px}
.sev.P0{background:var(--p0)}.sev.P1{background:var(--p1)}.sev.P2{background:var(--p2);color:#111}.sev.P3{background:var(--p3)}
table{border-collapse:collapse;width:100%;font-size:13px}th,td{border-bottom:1px solid var(--line);padding:6px 8px;text-align:left;vertical-align:top}th{color:var(--mut);font-weight:500;position:sticky;top:52px;background:var(--bg)}
.issue-row td:first-child{white-space:nowrap}.thumbs{display:flex;gap:6px;flex-wrap:wrap}.thumbs img{height:64px;border:1px solid var(--line);border-radius:4px;cursor:zoom-in}
#lb{position:fixed;inset:0;background:rgba(0,0,0,.92);display:none;z-index:20;overflow:auto}
#lb.open{display:block}#lb .bar{position:sticky;top:0;display:flex;gap:12px;align-items:center;padding:8px 12px;background:rgba(0,0,0,.7);color:#e2e8f0;font-size:12px}
#lb .bar button{background:#1e293b;color:#e2e8f0;border:1px solid #334155;border-radius:6px;padding:4px 10px;cursor:pointer}
#lb img{display:block;margin:0 auto;max-width:100%;cursor:zoom-in}#lb.zoom img{max-width:none;cursor:zoom-out}
.nv{color:var(--p1)}.muted{color:var(--mut)}.kpi{display:flex;gap:16px;flex-wrap:wrap;margin:0 0 12px}.kpi div{background:var(--bg2);border:1px solid var(--line);border-radius:8px;padding:8px 12px}.kpi b{display:block;font-size:20px}
@media (max-width:760px){.layout{flex-direction:column}nav{width:auto;height:auto;position:static;display:flex;overflow-x:auto;gap:4px;padding:8px}nav button{white-space:nowrap;width:auto}nav hr{display:none}.grid{grid-template-columns:1fr}th{top:0}}
</style>
</head>
<body>
<header><h1>Monitor V2 · RC.3 视觉基线</h1><span class="meta" id="meta"></span><button id="theme" class="tag" style="margin-left:auto;background:none;color:var(--fg);cursor:pointer">主题</button></header>
<div class="layout"><nav id="nav" aria-label="页面分类"></nav><main id="main"></main></div>
<div id="lb" role="dialog" aria-modal="true"><div class="bar"><button id="lbclose">关闭 Esc</button><button id="lbzoom">原始尺寸</button><span id="lbcap"></span></div><img id="lbimg" alt=""></div>
<script id="data" type="application/json">${data}</script>
<script>
const D = JSON.parse(document.getElementById("data").textContent);
const E = D.manifest.entries || [];
const byFile = Object.fromEntries(E.map(e => [e.file, e]));
const issuesOf = f => D.issues.filter(i => (i.screenshots || []).some(s => f.endsWith(s) || s === f));
const esc = s => String(s ?? "").replace(/[&<>"]/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[c]));
let cur = location.hash.slice(1) || "overview";
const state = { scale: "", size: "", lang: "", q: "" };
document.getElementById("meta").textContent = "产品 " + D.env.product_commit.slice(0, 12) + " · 工具 " + D.env.commit.slice(0, 12) + " · 生成 " + D.env.generated.slice(0, 16).replace("T", " ") + " UTC · " + E.length + " 张截图";
document.getElementById("theme").onclick = () => { const r = document.documentElement; r.dataset.theme = r.dataset.theme === "light" ? "dark" : "light"; };
function nav() {
  const items = [["overview", "总览与覆盖矩阵", ""], ["issues", "UI/UX 问题清单", D.issues.length], ["pages", "页面与路由清单", D.pages.length], ["nv", "NOT VERIFIED", (D.manifest.not_verified || []).length], null,
    ...D.sections.map(([id, label]) => [id, label, E.filter(e => e.section === id).length])];
  document.getElementById("nav").innerHTML = items.map(x => x ? '<button data-id="' + x[0] + '" aria-current="' + (cur === x[0]) + '"><span>' + esc(x[1]) + '</span><span class="cnt">' + x[2] + '</span></button>' : "<hr>").join("");
  document.querySelectorAll("nav button").forEach(b => b.onclick = () => { cur = b.dataset.id; location.hash = cur; render(); });
}
function filters() {
  const opts = (k, label) => '<select data-k="' + k + '"><option value="">' + label + '：全部</option>' + [...new Set(E.map(e => e[k]))].sort().map(v => '<option' + (state[k] === v ? " selected" : "") + '>' + esc(v) + '</option>').join("") + '</select>';
  return '<div class="filters">' + opts("scale", "赛事规模") + opts("size", "分辨率") + opts("lang", "语言") + '<input data-k="q" placeholder="搜索页面 / 场景" value="' + esc(state.q) + '"></div>';
}
function card(e) {
  const iss = issuesOf(e.file);
  const m = e.metrics ? "横向溢出 " + e.metrics.overflowX + "px · 页面高 " + e.metrics.scrollH + "px · 截断 " + e.metrics.clipped + " · <11px 文字 " + e.metrics.tinyText : "";
  return '<div class="card"><img loading="lazy" src="' + esc(e.file) + '" alt="' + esc(e.page) + '" data-file="' + esc(e.file) + '"><div class="cap"><b>' + esc(e.page) + '</b><span>' + esc(e.scenario) + ' · ' + esc(e.size) + ' · ' + esc(e.lang) + ' · ' + esc(e.user) + '</span>' + (e.note ? '<span>' + esc(e.note) + '</span>' : "") + '<span class="muted">' + m + '</span><span class="muted">' + esc(e.route) + '</span><div class="tags">' + iss.map(i => '<span class="tag issue" data-issue="' + esc(i.id) + '"><span class="sev ' + esc(i.priority) + '">' + esc(i.priority) + '</span> ' + esc(i.id) + '</span>').join("") + '</div></div></div>';
}
function section(id) {
  let list = E.filter(e => e.section === id && (!state.scale || e.scale === state.scale) && (!state.size || e.size === state.size) && (!state.lang || e.lang === state.lang) && (!state.q || (e.page + " " + e.scenario + " " + (e.note || "")).toLowerCase().includes(state.q.toLowerCase())));
  const groups = {};
  for (const e of list) (groups[e.page] ||= []).push(e);
  const nv = (D.manifest.not_verified || []).filter(n => n.section === id);
  return filters() + Object.entries(groups).map(([p, es]) => '<div class="group"><h3>' + esc(p) + ' <small>' + es.length + ' 个场景 / 分辨率（同页对比）</small></h3><div class="grid">' + es.map(card).join("") + '</div></div>').join("") +
    (nv.length ? '<h3 class="nv">NOT VERIFIED</h3><ul>' + nv.map(n => '<li><b>' + esc(n.item) + '</b> — ' + esc(n.reason) + '</li>').join("") + '</ul>' : "") || '<p class="muted">无截图</p>';
}
function issuesView() {
  const by = p => D.issues.filter(i => i.priority === p).length;
  return '<div class="kpi">' + ["P0", "P1", "P2", "P3"].map(p => '<div><span class="sev ' + p + '">' + p + '</span><b>' + by(p) + '</b></div>').join("") + '</div><table><thead><tr><th>编号</th><th>页面</th><th>问题与影响</th><th>建议方向</th><th>源码</th><th>类别 / 后端</th><th>截图</th></tr></thead><tbody>' +
    D.issues.map(i => '<tr class="issue-row" id="issue-' + esc(i.id) + '"><td><span class="sev ' + esc(i.priority) + '">' + esc(i.priority) + '</span><br><b>' + esc(i.id) + '</b></td><td>' + esc(i.page) + '</td><td><b>' + esc(i.title) + '</b><br>' + esc(i.description) + '<br><span class="muted">影响：' + esc(i.impact) + '</span></td><td>' + esc(i.suggestion) + '</td><td><code>' + esc((i.source || []).join(" ")) + '</code></td><td>' + esc(i.category) + '<br>' + esc(i.backend) + '</td><td><div class="thumbs">' + (i.screenshots || []).map(s => byFile[s] ? '<img loading="lazy" src="' + esc(s) + '" data-file="' + esc(s) + '" alt="">' : '<span class="nv">' + esc(s) + '（缺图）</span>').join("") + '</div></td></tr>').join("") + '</tbody></table>';
}
function pagesView() {
  return '<table><thead><tr><th>页面</th><th>路由</th><th>角色</th><th>职责</th><th>数据来源</th><th>截图</th><th>未覆盖 / 原因</th></tr></thead><tbody>' +
    D.pages.map(p => '<tr><td><b>' + esc(p.name) + '</b></td><td><code>' + esc(p.route) + '</code></td><td>' + esc(p.roles) + '</td><td>' + esc(p.purpose) + '</td><td>' + esc(p.data) + '</td><td>' + E.filter(e => e.section === p.section && (p.match ? new RegExp(p.match).test(e.page) : true)).length + '</td><td>' + esc(p.gaps || "") + '</td></tr>').join("") + '</tbody></table>';
}
function overview() {
  const sizes = [...new Set(E.map(e => e.size))].sort();
  const rows = D.sections.map(([id, label]) => '<tr><td>' + esc(label) + '</td>' + sizes.map(s => '<td>' + (E.filter(e => e.section === id && e.size === s && e.lang === "zh-CN").length || "–") + ' / ' + (E.filter(e => e.section === id && e.size === s && e.lang === "en-US").length || "–") + '</td>').join("") + '</tr>').join("");
  const scen = [...new Set(E.map(e => e.scenario))].sort();
  return '<p>' + esc(D.env.note) + '</p><p class="muted">工具提交 ' + esc(D.env.commit) + ' · 产品提交 ' + esc(D.env.product_commit) + ' · ' + esc(D.env.browser) + ' · 截图时间 ' + esc(D.manifest.started) + ' – ' + esc(D.manifest.finished) + '</p>' +
    '<h3>覆盖矩阵（中文 / 英文 截图数）</h3><table><thead><tr><th>分类</th>' + sizes.map(s => '<th>' + esc(s) + '</th>').join("") + '</tr></thead><tbody>' + rows + '</tbody></table>' +
    '<h3>场景</h3><div class="tags">' + scen.map(s => '<span class="tag">' + esc(s) + ' · ' + E.filter(e => e.scenario === s).length + '</span>').join("") + '</div>';
}
function nvView() {
  return '<table><thead><tr><th>分类</th><th>项目</th><th>原因</th></tr></thead><tbody>' + (D.manifest.not_verified || []).map(n => '<tr><td>' + esc(n.section) + '</td><td>' + esc(n.item) + '</td><td>' + esc(n.reason) + '</td></tr>').join("") + '</tbody></table>';
}
function render() {
  nav();
  const m = document.getElementById("main");
  m.innerHTML = cur === "overview" ? overview() : cur === "issues" ? issuesView() : cur === "pages" ? pagesView() : cur === "nv" ? nvView() : section(cur);
  m.querySelectorAll(".filters [data-k]").forEach(el => el.oninput = () => { state[el.dataset.k] = el.value; const pos = el.selectionStart; render(); const again = document.querySelector('.filters [data-k="' + el.dataset.k + '"]'); again.focus(); if (pos != null && again.setSelectionRange) again.setSelectionRange(pos, pos); });
  m.querySelectorAll("img[data-file]").forEach(img => img.onclick = () => openLb(img.dataset.file));
  m.querySelectorAll("[data-issue]").forEach(t => t.onclick = () => { cur = "issues"; location.hash = "issues"; render(); document.getElementById("issue-" + t.dataset.issue)?.scrollIntoView(); });
}
window.addEventListener("hashchange", () => { const h = location.hash.slice(1) || "overview"; if (h !== cur) { cur = h; render(); } });
const lb = document.getElementById("lb");
function openLb(f) { const e = byFile[f] || {}; document.getElementById("lbimg").src = f; document.getElementById("lbcap").textContent = f + (e.note ? " — " + e.note : ""); lb.classList.add("open"); lb.classList.remove("zoom"); }
document.getElementById("lbclose").onclick = () => lb.classList.remove("open");
document.getElementById("lbzoom").onclick = () => lb.classList.toggle("zoom");
document.getElementById("lbimg").onclick = () => lb.classList.toggle("zoom");
addEventListener("keydown", e => { if (e.key === "Escape") lb.classList.remove("open"); });
render();
</script>
</body>
</html>
`;
writeFileSync(join(out, "index.html"), html);
console.log(`review book: ${join(out, "index.html")} (${manifest.entries?.length ?? 0} screenshots, ${issues.length} issues)`);
