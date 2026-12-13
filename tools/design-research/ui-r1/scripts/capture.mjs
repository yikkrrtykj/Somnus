// UI-R1 prototype capture + quantitative checks (design research only; not product CI).
// usage: node capture.mjs <outDir>   -> <outDir>/proto/*.jpg and <outDir>/proto-metrics.json
import { createRequire } from "node:module";
import { fileURLToPath, pathToFileURL } from "node:url";
import path from "node:path";
import fs from "node:fs";
const { chromium } = createRequire(import.meta.url)("playwright");
const out = path.resolve(process.argv[2] || "ui-r1-out");
fs.mkdirSync(path.join(out, "proto"), { recursive: true });
const url = pathToFileURL(path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../prototype/index.html")).href;
const R = { fhd: [1920, 1080], wx: [1440, 900], qhd: [2560, 1440], uhd: [3840, 2160], mob: [390, 844] };
const L5 = ["match-5v5", "tournament-6", "tournament-64-2layer", "tournament-64-233", "tournament-64-332"];
const shots = [];
const add = (id, page, q, res = "fhd", o = {}) => shots.push({ id, page, q: "clean=1&" + q, res, ...o });
// Event: five layouts x options x scenarios, fullscreen
for (const l of L5) for (const v of ["A", "B"]) for (const sc of ["normal", "anom"]) add(`event-${l}-${v}-${sc}`, "event", `screen=1&layout=${l}&v.event=${v}&scenario=${sc}&isp=2`, "fhd", { group: "01 Event", screen: true });
for (const l of L5) add(`event-${l}-A-anom-en`, "event", `screen=1&layout=${l}&scenario=anom&lang=en-US&isp=2`, "fhd", { group: "01 Event", screen: true });
for (const l of L5) for (const r of ["wx", "qhd", "uhd"]) add(`event-${l}-A-anom-${r}`, "event", `screen=1&layout=${l}&scenario=anom&isp=2`, r, { group: "01 Event", screen: true });
for (const l of ["match-5v5", "tournament-6", "tournament-64-2layer"]) add(`event-${l}-A-anom-mob`, "event", `layout=${l}&scenario=anom&isp=2`, "mob", { group: "01 Event", full: true });
for (const l of ["match-5v5", "tournament-64-2layer"]) add(`event-${l}-A-anom-kiosk`, "event", `screen=1&kiosk=1&layout=${l}&scenario=anom&isp=2`, "fhd", { group: "01 Event", screen: true, kiosk: true });
add("event-match-5v5-A-src", "event", "screen=1&layout=match-5v5&scenario=src&isp=2", "fhd", { group: "01 Event", screen: true });
for (const n of [1, 3, 4]) add(`event-match-5v5-A-normal-isp${n}`, "event", `screen=1&layout=match-5v5&scenario=normal&isp=${n}`, "fhd", { group: "01 Event", screen: true });
add("event-match-5v5-A-anom-fixed100", "event", "screen=1&layout=match-5v5&scenario=anom&isp=2&ymode=fixed", "fhd", { group: "01 Event", screen: true });
add("event-tournament-64-2layer-precheck", "event", "layout=tournament-64-2layer&scenario=anom&mode=pre&isp=2", "fhd", { group: "01 Event" });
add("event-match-5v5-A-console", "event", "layout=match-5v5&scenario=anom&isp=2", "fhd", { group: "01 Event" });
// Infra
for (const v of ["A", "B"]) for (const sc of ["normal", "anom"]) add(`infra-${v}-${sc}`, "infra", `v.infra=${v}&scenario=${sc}&isp=2`, "fhd", { group: "02 Infra" });
add("infra-A-anom-single", "infra", "scenario=anom&fwMode=single&isp=2", "fhd", { group: "02 Infra" });
add("infra-A-anom-isp4-hist", "infra", "scenario=anom&isp=4&hist=1", "fhd", { group: "02 Infra", full: true });
add("infra-A-anom-en", "infra", "scenario=anom&isp=2&lang=en-US", "fhd", { group: "02 Infra" });
add("infra-A-src", "infra", "scenario=src&isp=2", "fhd", { group: "02 Infra" });
for (const r of ["wx", "qhd"]) add(`infra-A-anom-${r}`, "infra", "scenario=anom&isp=2", r, { group: "02 Infra" });
add("infra-A-anom-mob", "infra", "scenario=anom&isp=2", "mob", { group: "02 Infra", full: true });
// Ping
for (const v of ["A", "B"]) for (const n of [10, 30, 60]) add(`ping-${v}-${n}-anom`, "ping", `v.ping=${v}&pingN=${n}&scenario=anom`, "fhd", { group: "03 Ping" });
add("ping-A-30-compare", "ping", "pingN=30&scenario=anom&cmp=ISP1,Stage1,Core0,Server3", "fhd", { group: "03 Ping", full: true });
add("ping-A-30-en", "ping", "pingN=30&scenario=anom&lang=en-US", "fhd", { group: "03 Ping" });
add("ping-A-60-wx", "ping", "pingN=60&scenario=anom", "wx", { group: "03 Ping" });
add("ping-A-60-qhd", "ping", "pingN=60&scenario=anom", "qhd", { group: "03 Ping" });
add("ping-A-30-mob", "ping", "pingN=30&scenario=anom", "mob", { group: "03 Ping" });
add("ping-custom", "ping", "pingTab=custom", "fhd", { group: "03 Ping" });
// Admin
for (const m of ["isp", "fw", "sw", "dhcp", "cred", "ident", "rev", "layout"]) add(`admin-A-${m}`, "admin", `amod=${m}`, "fhd", { group: "04 Admin" });
for (const s of [0, 7, 8]) add(`admin-B-step${s}`, "admin", `v.admin=B&wstep=${s}`, "fhd", { group: "04 Admin" });
add("admin-C-json", "admin", "v.admin=C", "fhd", { group: "04 Admin" });
add("admin-A-isp-en", "admin", "amod=isp&lang=en-US", "fhd", { group: "04 Admin" });
add("admin-A-isp-mob", "admin", "amod=isp", "mob", { group: "04 Admin" });
// Diagnostics / DHCP
add("diag-A-dhcp-anom", "diag", "diagTab=dhcp&scenario=anom", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-dhcp-cooldown", "diag", "diagTab=dhcp&scenario=anom&cool=1", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-dhcp-telnet", "diag", "diagTab=dhcp&dhcpSw=1", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-lat", "diag", "diagTab=lat&scenario=anom", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-iperf", "diag", "diagTab=iperf&iperfDone=1", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-alert-anom", "diag", "diagTab=alert&scenario=anom", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-B-overview", "diag", "v.diag=B&scenario=anom", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-dhcp-en", "diag", "diagTab=dhcp&scenario=anom&lang=en-US", "fhd", { group: "05 Diagnostics / DHCP" });
add("diag-A-dhcp-mob", "diag", "diagTab=dhcp&scenario=anom", "mob", { group: "05 Diagnostics / DHCP" });
// Topology
for (const v of ["A", "B"]) add(`topo-${v}-anom`, "topo", `v.topo=${v}&scenario=anom`, "fhd", { group: "06 Topology" });
add("topo-A-node", "topo", "scenario=anom&tsel=CORE-SW-1&tport=Te1/0/2", "fhd", { group: "06 Topology" });
add("topo-A-en", "topo", "scenario=anom&tsel=DIST-SW-2&lang=en-US", "fhd", { group: "06 Topology" });
add("topo-A-wx", "topo", "scenario=anom", "wx", { group: "06 Topology" });
// Health
for (const sc of ["normal", "anom", "src"]) add(`health-${sc}`, "health", `scenario=${sc}`, "fhd", { group: "07 System Health" });
add("health-src-en", "health", "scenario=src&lang=en-US", "fhd", { group: "07 System Health" });
add("health-src-mob", "health", "scenario=src", "mob", { group: "07 System Health" });

const only = process.env.ONLY ? new RegExp(process.env.ONLY) : null;
const b = await chromium.launch();
const results = [];
for (const s of shots) {
  if (only && !only.test(s.id)) continue;
  const [w, h] = R[s.res];
  const ctx = await b.newContext({ viewport: { width: w, height: h }, deviceScaleFactor: 1 });
  const p = await ctx.newPage();
  const errs = [];
  p.on("pageerror", (e) => errs.push(String(e)));
  p.on("console", (m) => { if (m.type() === "error") errs.push(m.text()); });
  await p.goto(`${url}?${s.q}#${s.page}`);
  await p.waitForTimeout(250);
  const m = await p.evaluate(measure, { screen: !!s.screen, kiosk: !!s.kiosk });
  const file = `proto/${s.id}.jpg`;
  await p.screenshot({ path: path.join(out, file), type: "jpeg", quality: 82, fullPage: !!s.full });
  results.push({ ...s, w, h, file, errs, ...m });
  await ctx.close();
  process.stdout.write(".");
}
await b.close();
fs.writeFileSync(path.join(out, "proto-metrics.json"), JSON.stringify(results, null, 1));
const bad = results.filter((r) => r.errs.length || r.hOverflow || (r.screen && r.vOverflow) || r.unexpectedTrunc.length || r.overlaps || (r.kiosk && (r.ipTexts || r.links)));
console.log(`\n${results.length} shots; flagged ${bad.length}`);
for (const r of bad) console.log(r.id, JSON.stringify({ errs: r.errs, h: r.hOverflow, v: r.vOverflow, trunc: r.unexpectedTrunc.slice(0, 4), ov: r.overlaps, ip: r.ipTexts, links: r.links }));

// Runs in the page.
function measure(opt) {
  const vw = innerWidth, vh = innerHeight, de = document.documentElement;
  const vis = (r) => { const x = Math.max(0, Math.min(r.right, vw) - Math.max(r.left, 0)), y = Math.max(0, Math.min(r.bottom, vh) - Math.max(r.top, 0)); return x * y; };
  const charts = [...document.querySelectorAll("[data-chart]")].map((e) => e.getBoundingClientRect()).filter((r) => r.width > 4 && r.height > 4);
  const chartArea = charts.reduce((a, r) => a + vis(r), 0);
  const readSel = ".prow,.prow2,.pread,.ipl,.isp-c .nm,.isp-c .rd,.pc .n,.pc .v,.tbl td,.dev,.unit,.hsum,.wanrow>div:not(.c),.team>header,.tev,.tstat";
  const reads = [...document.querySelectorAll(readSel)].map((e) => e.getBoundingClientRect());
  const readArea = reads.reduce((a, r) => a + vis(r), 0);
  const panels = [...document.querySelectorAll(".card,.team,.isp-c,.pc,.abar,.hsum,.chbar,.lnav,.topo")].filter((e) => !e.parentElement.closest(".card,.team,.pc,.topo")).map((e) => e.getBoundingClientRect());
  const panelArea = panels.reduce((a, r) => a + vis(r), 0);
  // truncation: elements that clip text horizontally
  const allowed = ".pname,.trunc,.ws-btn b,.nm,.pc .n span,.dev .sub,.tstat";
  const unexpectedTrunc = [], allowedTrunc = [];
  for (const e of document.querySelectorAll("body *")) {
    if (e.closest("svg") || !e.childNodes.length) continue;
    const cs = getComputedStyle(e);
    if (cs.display === "none" || cs.visibility === "hidden") continue;
    if ((cs.overflowX === "hidden" || cs.textOverflow === "ellipsis") && e.scrollWidth > e.clientWidth + 1 && [...e.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim())) {
      const r = e.getBoundingClientRect(); if (r.width === 0) continue;
      (e.matches(allowed) ? allowedTrunc : unexpectedTrunc).push((e.textContent || "").trim().slice(0, 40));
    }
  }
  // text overlapping a chart that does not contain it
  let overlaps = 0; const samples = [];
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  const crs = [...document.querySelectorAll("[data-chart]")].map((e) => [e, e.getBoundingClientRect()]);
  let n; while ((n = walker.nextNode())) {
    if (!n.textContent.trim() || n.parentElement.closest("svg,.tip,.pbar")) continue;
    const rg = document.createRange(); rg.selectNodeContents(n); const r = rg.getBoundingClientRect(); if (!r.width) continue;
    for (const [ce, c] of crs) { if (ce.contains(n)) continue; const ix = Math.min(r.right, c.right) - Math.max(r.left, c.left), iy = Math.min(r.bottom, c.bottom) - Math.max(r.top, c.top); if (ix > 2 && iy > 2) { overlaps++; if (samples.length < 3) samples.push(n.textContent.trim().slice(0, 30)); break; } }
  }
  // minimum font size among visible text, and RTT reading size
  let minFont = 99; const fonts = {};
  for (const e of document.querySelectorAll("body *")) { if (e.closest("svg,.pbar,.tip")) continue; if (![...e.childNodes].some((c) => c.nodeType === 3 && c.textContent.trim())) continue; const r = e.getBoundingClientRect(); if (!vis(r)) continue; const f = parseFloat(getComputedStyle(e).fontSize); minFont = Math.min(minFont, f); }
  const rtt = document.querySelector(".rtt"); const rttPx = rtt ? parseFloat(getComputedStyle(rtt).fontSize) : null;
  const seats = [...document.querySelectorAll('[data-key="seat"]')];
  const seatsVisible = seats.filter((e) => { const r = e.getBoundingClientRect(); return r.top >= 0 && r.bottom <= vh + 1 && r.left >= 0 && r.right <= vw + 1; }).length;
  const targets = [...document.querySelectorAll('[data-key="target"]')];
  const targetsVisible = targets.filter((e) => { const r = e.getBoundingClientRect(); return r.top >= 0 && r.bottom <= vh + 1; }).length;
  const txt = document.body.innerText;
  const ipTexts = opt.kiosk ? (txt.match(/\b10\.20\.\d+\.\d+\b/g) || []).length : 0;
  const links = opt.kiosk ? document.querySelectorAll("a.hit").length : 0;
  const A = vw * vh;
  return {
    hOverflow: de.scrollWidth > vw + 1, vOverflow: de.scrollHeight > vh + 1, docH: de.scrollHeight,
    chartPct: +(chartArea / A * 100).toFixed(1), readPct: +(readArea / A * 100).toFixed(1), panelPct: +(panelArea / A * 100).toFixed(1),
    chartToRead: readArea ? +(chartArea / readArea).toFixed(2) : null,
    unexpectedTrunc, allowedTrunc: allowedTrunc.length, overlaps, overlapSamples: samples, minFont, rttPx,
    seats: seats.length, seatsVisible, targets: targets.length, targetsVisible, ipTexts, links
  };
}
