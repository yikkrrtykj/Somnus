#!/usr/bin/env node
// RC.3 visual baseline (Issue #191), extended for RC.4 (Issue #201):
// builds the offline review book from a baseline run. Usage:
//   node tools/v2/visual-baseline/build-report.mts <VB_OUT> [<baseline-sha> <screenshot-sha>]
// Reads <VB_OUT>/manifest.jsonl and the shots, plus inventory.json,
// coverage.json and findings.json next to this script; writes
// <VB_OUT>/index.html (self-contained, images by relative path),
// <VB_OUT>/coverage.json and <VB_OUT>/REPORT.md. No dependencies.
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = process.argv[2];
if (!out) {
  console.error("usage: build-report.mts <VB_OUT> [baseline-sha screenshot-sha]");
  process.exit(2);
}
const baseline = process.argv[3] ?? "60547d8";
const head = process.argv[4] ?? "unknown";
const read = (f: string) => JSON.parse(readFileSync(join(here, f), "utf8"));
const inventory = read("inventory.json");
const coverage = read("coverage.json");
const findings = read("findings.json");
const shots = readFileSync(join(out, "manifest.jsonl"), "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l));
const ok = shots.filter((s) => s.ok);

const matches = (s, m) => Object.entries(m).every(([k, v]) => (Array.isArray(v) ? v.includes(s[k]) : s[k] === v));
const cov = coverage.items.map((it) => {
  if (it.not_verified) return { ...it, status: "NOT VERIFIED", reason: it.not_verified, evidence: [] };
  let ev = ok.filter((s) => matches(s, it.match));
  let status = ev.length ? "VERIFIED" : "NOT VERIFIED";
  if (it.all_scenarios && Array.isArray(it.match.scenario)) {
    const missing = it.match.scenario.filter((sc) => !ev.some((s) => s.scenario === sc));
    if (missing.length) status = "NOT VERIFIED";
    return { ...it, status, reason: missing.length ? `缺少：${missing.join(", ")}` : "", evidence: ev.slice(0, 6).map((s) => s.file) };
  }
  return { ...it, status, reason: ev.length ? "" : "没有成功的截图", evidence: ev.slice(0, 6).map((s) => s.file) };
});
const failed = shots.filter((s) => !s.ok);
for (const f of failed) cov.push({ id: `capture-${f.seq}`, label: `截图失败：${f.file}`, status: "NOT VERIFIED", reason: f.error, evidence: [] });
for (const f of findings.issues) for (const e of f.evidence) if (!existsSync(join(out, "shots", e))) console.warn(`finding ${f.id}: evidence missing: ${e}`);

// Matrix: view × scenario → count.
const scenarios = [...new Set(shots.map((s) => s.scenario))];
const views = [...new Set(shots.map((s) => s.view))];
const matrix = views.map((v) => ({ view: v, cells: scenarios.map((sc) => ok.filter((s) => s.view === v && s.scenario === sc)) }));

writeFileSync(join(out, "coverage.json"), JSON.stringify({ baseline, head, generated_at: new Date().toISOString(), total: shots.length, ok: ok.length, failed: failed.length, items: cov }, null, 2));

const esc = (s: unknown): string => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c);
const sev = { P0: "#ef4444", P1: "#f97316", P2: "#eab308", P3: "#64748b" };
const verifiedN = cov.filter((c) => c.status === "VERIFIED").length;

// UI-R3 qualification (ui-r3.spec.ts): measured facts of the event screens
// and, with VB_BEFORE (an earlier VB_OUT), before/after pairs of the same
// captures. Both are optional.
const r3File = join(out, "ui-r3.jsonl");
const r3 = existsSync(r3File) ? readFileSync(r3File, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)) : [];
const before = process.env.VB_BEFORE ?? "";
const beforeShots = before && existsSync(join(before, "manifest.jsonl")) ? readFileSync(join(before, "manifest.jsonl"), "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)) : [];
const beforeByFile = new Map(beforeShots.filter((b) => b.ok).map((b) => [b.file, b]));
const pairs = ok.filter((s) => beforeByFile.has(s.file));
const num = (v) => (typeof v === "number" ? v : v === undefined || v === null ? "" : String(v));
const r3Section = !r3.length
  ? ""
  : `<h2 id="uir3">UI-R3 赛事大屏资格（实测）</h2>
<p>${r3.length} 次截图；横向溢出 ${r3.filter((r) => r.overflowX > 0).length}，全屏纵向溢出（桌面）${r3.filter((r) => r.view === "screen" && r.size !== "mobile" && r.overflowY > 0).length}，截断 ${r3.filter((r) => (r.clipped ?? []).length).length}，图表重叠 ${r3.filter((r) => r.overlaps > 0).length}，登录后 IP 不完整 ${r3.filter((r) => r.user === "admin" && r.bound !== undefined && r.ipVisible !== r.bound).length}，Kiosk 出现 IP 或链接 ${r3.filter((r) => r.user === "kiosk" && (r.ips > 0 || r.links > 0)).length}，页面错误 ${r3.filter((r) => (r.errors ?? []).length).length}。</p>
<div style="overflow:auto"><table><tr><th>布局</th><th>视图</th><th>分辨率</th><th>语言</th><th>用户</th><th>绑定/可见 IP</th><th>图表高度 px</th><th>选手字号 px</th><th>内容底部 %</th><th>纵轴上限</th><th>步长 s</th><th>溢出 X/Y</th><th>截断</th><th>重叠</th><th>链接</th><th>截图</th></tr>
${r3.map((r) => `<tr><td>${esc(r.stage ?? "")}</td><td>${esc(r.view ?? "")}</td><td>${esc(r.size ?? "")}</td><td>${esc(r.lang ?? "")}</td><td>${esc(r.user ?? "")}</td><td>${num(r.bound)}/${num(r.ipVisible)}</td><td>${r.chartH ? `${r.chartH.n}× ${r.chartH.min}–${r.chartH.max}` : ""}</td><td>${r.seatFontPx ? Math.round(r.seatFontPx * 10) / 10 : ""}</td><td>${num(r.contentBottomPct)}</td><td>${esc(r.ymax ?? "")}</td><td>${esc(r.step ?? "")}</td><td>${num(r.overflowX)}/${num(r.overflowY)}</td><td>${(r.clipped ?? []).length}</td><td>${num(r.overlaps)}</td><td>${num(r.links)}</td><td>${r.file ? `<a href="ui-r3/${esc(r.file)}" target="_blank" style="color:#7dd3fc">查看</a>` : ""}</td></tr>`).join("\n")}
</table></div>
<div class="grid" style="margin-top:12px">${r3.filter((r) => r.file).map((r) => `<div class="card"><img loading="lazy" src="ui-r3/${esc(r.file)}" data-full="ui-r3/${esc(r.file)}"><div class="m"><b>${esc(r.stage)} / ${esc(r.view)}</b><br><span class="muted">${esc(r.size)} · ${esc(r.lang)} · ${esc(r.user ?? "")}</span></div></div>`).join("\n")}</div>`;
// RC.4 (Issue #201): the named K3 captures and their recorded facts.
const r4File = join(out, "rc4.jsonl");
const r4 = existsSync(r4File) ? readFileSync(r4File, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)) : [];
const r4Shots = r4.filter((r) => typeof r.file === "string" && r.file.endsWith(".png"));
const r4Facts = r4.filter((r) => !(typeof r.file === "string" && r.file.endsWith(".png")));
const factText = (r) => esc(JSON.stringify(Object.fromEntries(Object.entries(r).filter(([k]) => k !== "file"))));
const r4Section = !r4.length
  ? ""
  : `<h2 id="rc4">RC.4 命名截图（真实二进制，3840×2160 物理像素）</h2>
<p>${r4Shots.length} 张；横向溢出 ${r4Shots.filter((r) => r.overflowX > 0).length}，纵向溢出 ${r4Shots.filter((r) => r.overflowY > 0).length}，页面错误 ${r4Shots.filter((r) => (r.errors ?? []).length).length}。</p>
<table><tr><th>截图</th><th>记录的事实</th></tr>
${r4Shots.map((r) => `<tr><td><a href="rc4/${esc(r.file)}" target="_blank" style="color:#7dd3fc">${esc(r.file)}</a></td><td><code>${factText(r)}</code></td></tr>`).join("\n")}
${r4Facts.map((r) => `<tr><td>${esc(r.file ?? "")}</td><td><code>${factText(r)}</code></td></tr>`).join("\n")}
</table>
<div class="grid" style="margin-top:12px">${r4Shots.map((r) => `<div class="card"><img loading="lazy" src="rc4/${esc(r.file)}" data-full="rc4/${esc(r.file)}"><div class="m"><b>${esc(r.file)}</b></div></div>`).join("\n")}</div>`;
// RC.4 R04 (metrics.spec.ts): the same DOM measurement run against the
// earlier binary (label = its ref) and the current one.
const mFile = join(out, "metrics.jsonl");
const metrics = existsSync(mFile) ? readFileSync(mFile, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)) : [];
const mLabels = [...new Set(metrics.map((m) => m.label))];
const mKey = (m) => (m.page === "event" ? `event / ${m.stage}` : m.page);
const mRows = [...new Set(metrics.map(mKey))];
const mCols = [
  ["headerPx", "头部高度 px"],
  ["playerAreaPct", "选手区占屏 %"],
  ["visibleSeats", "完整可见座位"],
  ["seats", "座位总数"],
  ["contentPct", "有效内容 %"],
  ["overflowY", "纵向溢出 px"],
  ["leaseRowsVisible", "首屏表格行"],
  ["addressCellsVisible", "首屏地址格"],
];
const metricsSection = !metrics.length
  ? ""
  : `<h2 id="metrics">${mLabels.map(esc).join(" vs ")} 空间量化（同一测量，1920×1080，中文，登录）</h2>
<p class="muted">metrics.spec.ts 只使用两个版本都有的 test id；“有效内容”是 8 px 网格上落在文字、图表、表单或数据格上的点所占比例。合成数据，只用于布局比较。</p>
<table><tr><th>页面</th><th>指标</th>${mLabels.map((l) => `<th>${esc(l)}</th>`).join("")}</tr>
${mRows.flatMap((r) => mCols.filter(([k]) => metrics.some((m) => mKey(m) === r && m[k] !== undefined)).map(([k, name]) => `<tr><td>${esc(r)}</td><td>${esc(name)}</td>${mLabels.map((l) => `<td>${num(metrics.find((m) => mKey(m) === r && m.label === l)?.[k])}</td>`).join("")}</tr>`)).join("\n")}
</table>`;
const pairSection = !pairs.length
  ? ""
  : `<h2 id="pairs">修改前后对照（同一截图位置）</h2>
<p class="muted">左：修改前（${esc(before)}）；右：修改后。共 ${pairs.length} 对。</p>
${pairs.map((s) => `<div class="finding"><b>${esc(s.scenario)} / ${esc(s.view)}</b> <span class="muted">${esc(s.size)} · ${esc(s.lang)} · ${esc(s.user)}</span><div class="ev"><img loading="lazy" style="height:260px" src="before/${esc(s.file)}" data-full="before/${esc(s.file)}" title="修改前"><img loading="lazy" style="height:260px" src="shots/${esc(s.file)}" data-full="shots/${esc(s.file)}" title="修改后"></div></div>`).join("\n")}`;

const html = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Monitor V2.0 RC.4 视觉审查册</title>
<style>
:root{color-scheme:dark}*{box-sizing:border-box}body{margin:0;font:14px/1.55 system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;background:#0b0f17;color:#cbd5e1}
header{position:sticky;top:0;z-index:5;background:#0b0f17ee;border-bottom:1px solid #1e293b;padding:10px 20px;display:flex;gap:16px;align-items:center;flex-wrap:wrap}
header b{color:#f1f5f9}nav a{color:#7dd3fc;margin-right:12px;text-decoration:none}main{padding:16px 20px;max-width:1800px;margin:auto}
h2{color:#f1f5f9;border-bottom:1px solid #1e293b;padding-bottom:4px;margin-top:32px}h3{color:#e2e8f0;margin:20px 0 8px}
table{border-collapse:collapse;width:100%;font-size:13px}td,th{border:1px solid #1e293b;padding:4px 8px;text-align:left;vertical-align:top}th{background:#111827;color:#94a3b8;position:sticky;top:52px}
.ok{color:#34d399}.nv{color:#f87171;font-weight:600}.muted{color:#64748b}.pill{display:inline-block;border-radius:4px;padding:0 6px;font-size:12px;font-weight:600;color:#0b0f17}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(280px,1fr));gap:12px}.card{background:#111827;border:1px solid #1e293b;border-radius:6px;overflow:hidden}
.card img{width:100%;height:170px;object-fit:cover;object-position:top;display:block;cursor:zoom-in;background:#000}.card .m{padding:6px 8px;font-size:12px}.warn{color:#fbbf24}
.finding{background:#111827;border:1px solid #1e293b;border-radius:6px;padding:10px 14px;margin:10px 0}.finding .ev{display:flex;gap:8px;flex-wrap:wrap;margin-top:6px}.finding .ev img{height:120px;border:1px solid #334155;cursor:zoom-in}
select{background:#111827;color:#e2e8f0;border:1px solid #334155;border-radius:4px;padding:2px 6px}
#lb{position:fixed;inset:0;background:#000d;display:none;z-index:20;overflow:auto;cursor:zoom-out}#lb img{max-width:none;display:block;margin:20px auto}#lb p{text-align:center;color:#e2e8f0}
code{color:#fda4af}
</style></head><body>
<header><b>Monitor V2.0 RC.4 视觉审查册</b><span class="muted">对照基线 ${esc(baseline)} · 截图提交 ${esc(head)} · 生成于 ${esc(new Date().toISOString())}</span>
<nav><a href="#summary">概要</a><a href="#findings">问题报告</a><a href="#coverage">覆盖与 NOT VERIFIED</a><a href="#matrix">覆盖矩阵</a><a href="#inventory">页面清单</a><a href="#gallery">截图</a>${r3.length ? `<a href="#uir3">UI-R3</a>` : ""}${r4.length ? `<a href="#rc4">RC.4</a>` : ""}${metrics.length ? `<a href="#metrics">量化</a>` : ""}${pairs.length ? `<a href="#pairs">修改前后</a>` : ""}</nav></header>
<main>
<h2 id="summary">概要</h2>
<p>真实 Go 二进制 + SQLite + 内嵌 React 构建，确定性模拟 Prometheus（Blackbox ICMP 与 SNMP 原始样本）、模拟 Cisco IOS（Telnet / SSH）。共 <b>${shots.length}</b> 次截图，成功 <b class="ok">${ok.length}</b>，失败 <b class="${failed.length ? "nv" : "ok"}">${failed.length}</b>；验收项 VERIFIED ${verifiedN} / ${cov.length}。问题 ${findings.issues.length} 条：${["P0", "P1", "P2", "P3"].map((p) => `${p} ${findings.issues.filter((f) => f.severity === p).length}`).join(" · ")}。</p>
<h2 id="findings">RC.3 视觉基线问题（历史记录；关闭账本见 Issue #201）</h2>
<p class="muted">RC.3 研究阶段原说明（历史，提交号指当时的基线，不是本册对照基线）：${esc(findings.preface ?? "")}</p>
${findings.issues.map((f) => `<div class="finding" id="${esc(f.id)}"><span class="pill" style="background:${sev[f.severity]}">${esc(f.severity)}</span> <b>${esc(f.id)} ${esc(f.title)}</b> <span class="muted">· ${esc(f.area)} · ${f.backend ? "涉及后端" : "仅前端"} · ${esc(f.confidence)}</span>
<p><b>现象</b>：${esc(f.observation)}<br><b>影响</b>：${esc(f.impact)}<br><b>建议</b>：${esc(f.suggestion)}<br><b>源码</b>：${f.source.map((s) => `<code>${esc(s)}</code>`).join("，")}</p>
<div class="ev">${f.evidence.map((e) => `<img loading="lazy" src="shots/${esc(e)}" title="${esc(e)}" data-full="shots/${esc(e)}">`).join("")}</div></div>`).join("\n")}
<h2 id="coverage">验收覆盖（GOAL §11）与 NOT VERIFIED 清单</h2>
<table><tr><th>项</th><th>状态</th><th>说明 / 证据</th></tr>
${cov.map((c) => `<tr><td>${esc(c.label)}</td><td class="${c.status === "VERIFIED" ? "ok" : "nv"}">${c.status}</td><td>${esc(c.reason)} ${c.evidence.map((e) => `<a href="shots/${esc(e)}" target="_blank" style="color:#7dd3fc">${esc(e.split("/").pop())}</a>`).join(" ")}</td></tr>`).join("\n")}
</table>
<h2 id="matrix">覆盖矩阵（视图 × 场景，成功截图数）</h2>
<div style="overflow:auto"><table><tr><th>视图</th>${scenarios.map((s) => `<th>${esc(s)}</th>`).join("")}</tr>
${matrix.map((r) => `<tr><td>${esc(r.view)}</td>${r.cells.map((c) => `<td class="${c.length ? "ok" : "muted"}" title="${esc(c.map((s) => `${s.size}/${s.lang}/${s.user}`).join(", "))}">${c.length || "·"}</td>`).join("")}</tr>`).join("\n")}
</table></div>
<h2 id="inventory">页面 / 路由 / 数据源清单</h2>
<table><tr><th>页面</th><th>路由</th><th>源码</th><th>数据源</th><th>角色</th></tr>
${inventory.pages.map((p) => `<tr><td>${esc(p.id)}</td><td><code>${esc(p.route)}</code></td><td>${esc(p.source)}</td><td>${p.data.map(esc).join("<br>")}</td><td>${esc(p.roles)}</td></tr>`).join("\n")}
</table>
<h2 id="gallery">截图</h2>
<p>场景 <select id="fs"><option value="">全部</option>${scenarios.map((s) => `<option>${esc(s)}</option>`).join("")}</select>
分辨率 <select id="fz"><option value="">全部</option>${["1080p", "1440p", "4k", "mobile"].map((s) => `<option>${s}</option>`).join("")}</select>
语言 <select id="fl"><option value="">全部</option><option>zh-CN</option><option>en-US</option></select>
<label><input type="checkbox" id="fw"> 只看有布局告警的</label></p>
<div class="grid" id="g">${shots.map((s) => `<div class="card" data-s="${esc(s.scenario)}" data-z="${esc(s.size)}" data-l="${esc(s.lang)}" data-w="${s.overflowX > 0 || (s.console ?? []).length ? 1 : 0}">${s.ok ? `<img loading="lazy" src="shots/${esc(s.file)}" data-full="shots/${esc(s.file)}">` : `<div class="m nv" style="height:170px">截图失败<br>${esc(s.error)}</div>`}
<div class="m"><b>${esc(s.scenario)} / ${esc(s.view)}</b><br><span class="muted">${esc(s.size)} · ${esc(s.lang)} · ${esc(s.user)} · <code>${esc(s.url ?? s.route ?? "")}</code></span>${s.overflowX > 0 ? `<br><span class="warn">横向溢出 ${s.overflowX}px</span>` : ""}${(s.console ?? []).length ? `<br><span class="warn">控制台 ${s.console.length} 条：${esc(s.console[0])}</span>` : ""}${s.note ? `<br>${esc(s.note)}` : ""}</div></div>`).join("\n")}</div>
${r3Section}
${r4Section}
${metricsSection}
${pairSection}
</main>
<div id="lb"><p></p><img></div>
<script>
const lb=document.getElementById('lb');document.addEventListener('click',e=>{const t=e.target;if(t.dataset&&t.dataset.full){lb.querySelector('img').src=t.dataset.full;lb.querySelector('p').textContent=t.dataset.full;lb.style.display='block';}else if(lb.contains(t)){lb.style.display='none';}});
const f=()=>{const s=fs.value,z=fz.value,l=fl.value,w=fw.checked;for(const c of document.querySelectorAll('#g .card')){c.style.display=(!s||c.dataset.s===s)&&(!z||c.dataset.z===z)&&(!l||c.dataset.l===l)&&(!w||c.dataset.w==='1')?'':'none';}};
for(const id of ['fs','fz','fl','fw'])document.getElementById(id).addEventListener('change',f);
</script></body></html>`;
writeFileSync(join(out, "index.html"), html);

const notVerified = cov.filter((c) => c.status !== "VERIFIED");
const r4Png = r4Shots;
const md = [
  `# Monitor V2.0 RC.4 视觉审查报告`,
  ``,
  `- 截图提交：${head}；对照基线：${baseline}；生成于 ${new Date().toISOString()}`,
  `- 全部截图来自真实 Go 二进制 + SQLite + 内嵌 React 构建，数据为合成数据（确定性模拟 Prometheus、模拟 Cisco IOS、回环 SNMP 合成交换机）。不是现场验收证据。`,
  `- 基线截图 ${shots.length} 次，成功 ${ok.length}，失败 ${failed.length}；验收项 VERIFIED ${verifiedN} / ${cov.length}。`,
  `- RC.4 命名截图 ${r4Png.length} 张：横向溢出 ${r4Png.filter((r) => r.overflowX > 0).length}，页面错误 ${r4Png.filter((r) => (r.errors ?? []).length).length}。`,
  ``,
  `## RC.4 命名截图与记录的事实`,
  ``,
  ...r4Png.map((r) => `- \`rc4/${r.file}\`${r.note ? `：${r.note}` : ""}`),
  ``,
  ...(metrics.length
    ? [
        `## 空间量化（${mLabels.join(" vs ")}）`,
        ``,
        `同一测量（metrics.spec.ts）分别跑在两个版本的二进制上，1920×1080，中文，登录。合成数据，只用于布局比较。`,
        ``,
        `| 页面 | 指标 | ${mLabels.join(" | ")} |`,
        `|---|---|${mLabels.map(() => "---").join("|")}|`,
        ...mRows.flatMap((r) => mCols.filter(([k]) => metrics.some((m) => mKey(m) === r && m[k] !== undefined)).map(([k, name]) => `| ${r} | ${name} | ${mLabels.map((l) => num(metrics.find((m) => mKey(m) === r && m.label === l)?.[k])).join(" | ")} |`)),
        ``,
      ]
    : [`## 空间量化`, ``, `本次运行没有 metrics.jsonl（未运行 metrics.spec.ts）。`, ``]),
  `## 未验证（NOT VERIFIED）`,
  ``,
  ...notVerified.map((c) => `- ${c.label}：${c.reason}`),
  `- 真实 Cisco 9300/3850、真实交换机 ARP/FDB、真实赛事现场、72 小时影子运行：PENDING，合成数据不能代替。`,
  `- 自然留白不视为必须填满的区域；少量设备时的页面留白如实保留。`,
  ``,
  `## 附录：RC.3 视觉基线问题（历史记录）`,
  ``,
  `RC.3 研究阶段（Issue #191）的 ${findings.issues.length} 条问题保留为历史记录；处理与关闭状态见 Issue #201 的关闭账本，不在此重复。`,
  ``,
  ...findings.issues.map((f) => `- ${f.severity} ${f.id} ${f.title}`),
  ``,
].join("\n");
writeFileSync(join(out, "REPORT.md"), md);
console.log(`review book: ${join(out, "index.html")} (${ok.length}/${shots.length} captures, ${verifiedN}/${cov.length} items verified)`);
