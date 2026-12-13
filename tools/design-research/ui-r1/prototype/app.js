/* UI-R1 prototype shell. State lives in the page; only the page name is in the hash (#event, #infra ...).
   Query parameters (used by the screenshot script) may preset state: ?lang=en-US&scenario=anom&layout=... */
"use strict";
(function () {
  var PAGES = ["event", "infra", "ping", "topo", "diag", "admin", "health"];
  var WS = [
    { id: "pmgc", zh: "PMGC 2026 总决赛", en: "PMGC 2026 Finals", st: "ws_active", layout: "tournament-64-2layer" },
    { id: "spring", zh: "春季杯 5v5", en: "Spring Cup 5v5", st: "ws_active", layout: "match-5v5" },
    { id: "squad", zh: "三人小队邀请赛", en: "Squad Invitational", st: "ws_active", layout: "tournament-6" },
    { id: "arch", zh: "2026 夏季赛（归档）", en: "Summer 2026 (archive)", st: "ws_ro", layout: "tournament-64-332" }
  ];
  P.WS = WS;
  var S = P.S = {
    page: "event", lang: "zh-CN", ws: "spring", scenario: "normal", layout: "match-5v5", isp: 2, kiosk: false, screen: false, mode: "live",
    v: { event: "A", infra: "A", ping: "A", topo: "A", diag: "A", admin: "A", health: "A" },
    pingN: 30, pingView: "cards", fwMode: "ha", cmp: [], clean: false, menu: false, wsMenu: false,
    ewin: 15, step: 2, ch5: 64, ipw: false, tmode: "live", twin: 900, tsrc: "", zoom: null, custom: false
  };
  try { var saved = JSON.parse(localStorage.getItem("uir1-proto") || "{}"); ["lang", "ws", "layout", "isp", "pingN", "pingView", "fwMode"].forEach(function (k) { if (saved[k] != null) S[k] = saved[k]; }); if (saved.v) Object.assign(S.v, saved.v); } catch (e) { }
  var q = new URLSearchParams(location.search);
  q.forEach(function (val, k) {
    if (k.indexOf("v.") === 0) S.v[k.slice(2)] = val;
    else if (k in S) S[k] = typeof S[k] === "boolean" ? (val === "1" || val === "true") : (/^\d+$/.test(val) ? +val : val);
  });
  if (q.get("cmp")) S.cmp = q.get("cmp").split(",");
  if (q.get("cool")) S.dhcpAt = Date.now() - 12000;
  if (q.get("ymode")) S.ymode = q.get("ymode");
  ["tsel", "tport", "amod", "diagTab", "infraTab", "pingTab"].forEach(function (k) { if (q.get(k)) S[k] = q.get(k); });
  if (q.get("wstep")) S.wstep = +q.get("wstep");
  if (q.get("ajbad")) S.ajson = '{\n  "fw.vip": "10.0.255.1",\n  "fw.snmp": { "$secret": { "set": true } },\n  "dhcp.0.user": "monitor",\n  "dhcp.0.pass": { "$secret": { "value": "example-plaintext" } }\n}';
  if (q.get("hist")) S.infraHist = true;
  if (q.get("zoom")) { var zz = q.get("zoom").split(",").map(Number); S.zoom = [P.NOW - zz[0], P.NOW - zz[1]]; S.tmode = "history"; S.tsrc = "zoom"; }
  function persist() { try { localStorage.setItem("uir1-proto", JSON.stringify({ lang: S.lang, ws: S.ws, layout: S.layout, isp: S.isp, pingN: S.pingN, pingView: S.pingView, fwMode: S.fwMode, v: S.v })); } catch (e) { } }
  function readHash() { var h = location.hash.replace("#", ""); if (PAGES.indexOf(h) >= 0) S.page = h; }
  readHash();

  P.pages = {}; P.acts = {}; P.after = {};
  var VARIANTS = {
    event: [["A", "A · " + "读数在上 / 趋势在下"], ["B", "B · 读数在左 / 趋势在右"]],
    infra: [["A", "A · 高密度运维总览"], ["B", "B · 模块化工作台"]],
    ping: [["A", "A · 卡片墙"], ["B", "B · 状态表 + 行内趋势"]],
    topo: [["A", "A · 自上而下分层"], ["B", "B · 自左向右分层"]],
    diag: [["A", "A · 二级页签"], ["B", "B · 总览 + 工具页"]],
    admin: [["A", "A · 按模块表单"], ["B", "B · 首次部署向导"], ["C", "C · 高级 JSON"]],
    health: [["A", "A · 推荐"]]
  };
  var VAR_EN = {
    event: ["A · readings above / trend below", "B · readings left / trend right"], infra: ["A · dense ops overview", "B · modular workbench"],
    ping: ["A · card wall", "B · status table + inline trend"], topo: ["A · top-down tiers", "B · left-to-right tiers"],
    diag: ["A · secondary tabs", "B · overview + tool pages"], admin: ["A · forms by module", "B · first-deploy wizard", "C · advanced JSON"], health: ["A · recommended"]
  };
  function varOpts(p) { return VARIANTS[p].map(function (o, i) { return [o[0], S.lang === "en-US" ? VAR_EN[p][i] : o[1]]; }); }

  function wsObj() { return WS.filter(function (w) { return w.id === S.ws; })[0] || WS[0]; }
  P.wsObj = wsObj;

  function top() {
    var w = wsObj();
    var nav = PAGES.map(function (p) { return '<a href="#' + p + '" ' + (S.page === p ? 'aria-current="page"' : "") + ">" + P.t("nav_" + p) + "</a>"; }).join("");
    var wsm = S.wsMenu ? '<div class="ws-menu" role="menu">' + WS.map(function (x) { return '<button data-act="ws" data-id="' + x.id + '"><span>' + P.esc(S.lang === "en-US" ? x.en : x.zh) + '</span><span class="pill ' + (x.st === "ws_ro" ? "stale" : "ok") + '">' + P.t(x.st) + "</span></button>"; }).join("") + "</div>" : "";
    var menu = S.menu ? '<div class="ws-menu" style="left:auto;right:0">' + PAGES.map(function (p) { return '<button data-act="go" data-p="' + p + '">' + P.t("nav_" + p) + "</button>"; }).join("") + "</div>" : "";
    return '<header class="top">' +
      '<div class="brand"><i></i>Monitor</div><span class="proto-tag">' + P.t("proto") + "</span>" +
      '<div class="ws"><button class="ws-btn" data-act="wsmenu" aria-haspopup="menu"><b>' + P.esc(S.lang === "en-US" ? w.en : w.zh) + '</b><span class="muted">▾</span></button>' + wsm + "</div>" +
      (w.st === "ws_ro" ? '<span class="pill stale">◷ ' + P.t("ws_ro") + "</span>" : "") +
      '<nav class="nav" aria-label="main">' + nav + "</nav>" +
      '<div class="top-r">' +
      (S.page === "event" ? '<span class="live" title="' + P.L("赛事大屏固定为实时", "Big screens are locked to LIVE") + '"><i></i>' + P.t("live") + P.L(" · 锁定", " · locked") + "</span>" : timePicker()) +
      P.seg("lang", [["zh-CN", "中"], ["en-US", "EN"]], S.lang) +
      '<div class="ws nav-menu"><button class="btn sm" data-act="menu">☰ ' + P.t("menu") + "</button>" + menu + "</div>" +
      "</div></header>";
  }
  /* Global time picker: same contract as web/src/proto/ui.tsx + time.tsx — LIVE with a trailing window, HISTORY
     presets, custom range (≤ 7 days), box zoom on any chart → HISTORY, back to LIVE. */
  var WINS = [[300, "5m"], [900, "15m"], [1800, "30m"], [3600, "1h"], [21600, "6h"], [86400, "24h"]];
  function timePicker() {
    var live = S.tmode !== "history";
    var b = function (on, attrs, txt) { return '<button type="button" ' + attrs + ' aria-pressed="' + on + '">' + txt + "</button>"; };
    return '<span class="seg tpick hide-s" role="group">' +
      b(live, 'data-act="tlive"', '<i class="ldot"></i>' + P.t("live")) +
      WINS.map(function (w) { return b(!S.tsrc && S.twin === w[0], 'data-act="twin" data-w="' + w[0] + '"', w[1]); }).join("") +
      b(!live && S.tsrc !== "custom" && S.tsrc !== "zoom", 'data-act="thist"', P.L("历史", "History")) +
      b(S.tsrc === "custom", 'data-act="tcustom"', P.L("自定义", "Custom")) + "</span>";
  }
  function fmtDT(ts) { var d = new Date((ts + 8 * 3600) * 1000); return d.toISOString().slice(5, 16).replace("T", " "); }
  P.acts.tlive = function () { S.tmode = "live"; S.tsrc = ""; S.zoom = null; P.render(); };
  P.acts.twin = function (a) { S.twin = +a.dataset.w; S.tsrc = ""; S.zoom = null; P.render(); };
  P.acts.thist = function () { S.tmode = "history"; S.tsrc = ""; S.zoom = null; P.render(); };
  P.acts.tcustom = function () {
    var to = P.NOW, from = to - 3600;
    P.modal(P.L("自定义历史范围", "Custom history range"), '<div style="display:grid;gap:8px"><label class="field"><span>' + P.L("开始", "From") + '</span><input class="in" id="cf" value="' + fmtDT(from) + '"></label><label class="field"><span>' + P.L("结束", "To") + '</span><input class="in" id="ct" value="' + fmtDT(to) + '"></label><p class="small muted">' + P.L("最长 7 天；超过 1 小时按桶聚合（产品现有规则）。", "At most 7 days; ranges over 1 h are bucketed (existing product rule).") + "</p></div>",
      [[P.t("cancel"), ""], [P.t("ok"), "pri", function () { S.tmode = "history"; S.tsrc = "custom"; S.zoom = [from, to]; P.render(); }]]);
  };
  function histBanner() {
    if (S.tmode !== "history" || S.page === "event" || S.screen) return "";
    var what = S.tsrc === "zoom" && S.zoom ? P.L("框选缩放 ", "Box zoom ") + P.fmtClock(S.zoom[0]) + "–" + P.fmtClock(S.zoom[1])
      : S.tsrc === "custom" && S.zoom ? P.L("自定义 ", "Custom ") + fmtDT(S.zoom[0]) + " – " + fmtDT(S.zoom[1])
      : P.L("最近 ", "last ") + (WINS.filter(function (w) { return w[0] === S.twin; })[0] || [0, "15m"])[1];
    return '<div class="banner stale" style="border-radius:0;justify-content:center">◷ ' + P.L("历史模式：", "History: ") + what + P.L("（实时健康状态不在此视图推导）", " (live health is not derived from history)") + ' <button class="btn sm" data-act="tlive">' + P.L("回到实时", "Back to LIVE") + "</button></div>";
  }
  function pbar() {
    if (S.clean) return "";
    var extra = (P.pbarExtra[S.page] || function () { return ""; })();
    return '<div class="pbar" id="pbar"><span class="note">' + P.L("原型控制（不属于产品界面）", "Prototype controls (not product UI)") + "</span>" +
      "<label>" + P.t("variant") + " " + P.seg("v." + S.page, varOpts(S.page), S.v[S.page]) + "</label>" +
      "<label>" + P.t("scenario") + " " + P.seg("scenario", [["normal", P.t("s_normal")], ["anom", P.t("s_anom")], ["src", P.t("s_src")]], S.scenario) + "</label>" + extra + "</div>";
  }
  P.pbarExtra = {};

  P.render = function () {
    persist();
    P.charts = {}; P._cid = 0;
    document.documentElement.lang = S.lang;
    document.body.classList.toggle("screen", !!S.screen);
    var hist = histBanner();
    var html = (S.screen ? "" : top()) + hist + pbar() + (P.pages[S.page] ? P.pages[S.page]() : "");
    document.getElementById("app").innerHTML = html;
    var pb = document.getElementById("pbar");
    document.documentElement.style.setProperty("--pbar-h", pb ? pb.offsetHeight + "px" : "0px");
    P.drawAll();
    if (P.after[S.page]) P.after[S.page]();
  };

  document.addEventListener("click", function (e) {
    var b = e.target.closest("[data-set]");
    if (b) {
      var k = b.dataset.set, v = b.dataset.val; v = v === "true" ? true : v === "false" ? false : /^\d+$/.test(v) ? +v : v;
      if (k.indexOf("v.") === 0) S.v[k.slice(2)] = v; else S[k] = v;
      if (k === "layout") { }
      P.render(); return;
    }
    var a = e.target.closest("[data-act]");
    if (a) {
      var n = a.dataset.act;
      if (n === "ws") { S.ws = a.dataset.id; S.wsMenu = false; var w = wsObj(); S.layout = w.layout; S.cmp = []; P.render(); return; }
      if (n === "wsmenu") { S.wsMenu = !S.wsMenu; P.render(); return; }
      if (n === "menu") { S.menu = !S.menu; P.render(); return; }
      if (n === "go") { S.menu = false; location.hash = a.dataset.p; return; }
      if (P.acts[n]) { P.acts[n](a, e); return; }
    }
    if (S.wsMenu || S.menu) { if (!e.target.closest(".ws")) { S.wsMenu = false; S.menu = false; P.render(); } }
  });
  document.addEventListener("change", function (e) { var a = e.target.closest("[data-chg]"); if (a && P.acts[a.dataset.chg]) P.acts[a.dataset.chg](a, e); });
  document.addEventListener("input", function (e) { var a = e.target.closest("[data-inp]"); if (a && P.acts[a.dataset.inp]) P.acts[a.dataset.inp](a, e); });
  document.addEventListener("mousemove", P.chartHover);
  document.addEventListener("keydown", function (e) { if (e.key === "Escape") { if (S.screen) { S.screen = false; P.render(); } else if (P.acts.esc) P.acts.esc(); } });
  window.addEventListener("hashchange", function () { readHash(); S.menu = false; if (P.acts.closeDrawer) P.acts.closeDrawer(); P.render(); window.scrollTo(0, 0); });
  var rt; var ro = new ResizeObserver(function () { clearTimeout(rt); rt = setTimeout(function () { P.drawAll(); if (S.page === "topo" && P.after.topo) P.after.topo(); }, 60); }); ro.observe(document.documentElement);
  window.addEventListener("DOMContentLoaded", P.render);
})();
