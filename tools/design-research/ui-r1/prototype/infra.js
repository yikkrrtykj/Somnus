/* Infra overview: A dense ops overview / B modular workbench. Same simulated snapshot for both. */
"use strict";
(function () {
  var S = P.S, L = P.L;
  function snap() {
    var an = S.scenario === "anom", src = S.scenario === "src", ha = S.fwMode !== "single";
    var isps = P.ISPS.slice(0, Math.max(1, S.isp)).map(function (d, i) {
      var st = src ? "unk" : an && i === 1 ? "crit" : "ok";
      return { d: d, st: st, rx: st === "ok" ? d.rx : st === "crit" ? 0 : null, tx: st === "ok" ? d.tx : st === "crit" ? 0 : null, rtt: st === "ok" ? 3.1 + i * 1.7 : null, loss: st === "crit" ? 100 : st === "ok" ? 0 : null, i: i };
    });
    var core = [
      { n: "CORE-SW-1", m: "C9500-24Y4C", st: "ok", cpu: 9, mem: 31, up: "41d", pu: 46, pt: 48 },
      { n: "CORE-SW-2", m: "C9500-24Y4C", st: an ? "crit" : "ok", cpu: an ? null : 7, mem: an ? null : 29, up: an ? "—" : "41d", pu: an ? 0 : 44, pt: 48 }
    ];
    var acc = [
      ["DIST-SW-1", "C9300-48P", "dist"], ["DIST-SW-2", "C9300-48P", "dist"], ["STAGE-SW-1", "C9300-48T", "stage"], ["STAGE-SW-2", "C9300-48T", "stage"],
      ["PLAYER-SW-1", "WS-C3850-48T", "player"], ["PLAYER-SW-2", "WS-C3850-48T", "player"], ["PLAYER-SW-3", "WS-C3850-48T", "player"], ["PLAYER-SW-4", "WS-C3850-48T", "player"],
      ["PROD-SW-1", "C9300-24T", "prod"], ["PROD-SW-2", "C9300-24T", "prod"], ["OB-SW-1", "C9200L-24T", "prod"], ["MGMT-SW-1", "C9200L-24T", "mgmt"]
    ].map(function (a, i) { var r = P.rng(i + 40); return { n: a[0], m: a[1], role: a[2], st: an && a[0] === "PLAYER-SW-3" ? "warn" : "ok", rtt: 0.8 + r() * 1.5, loss: an && a[0] === "PLAYER-SW-3" ? 4 : 0, up: an && a[0] === "STAGE-SW-2" ? "6 min" : Math.floor(10 + r() * 30) + "d", restart: an && a[0] === "STAGE-SW-2" }; });
    if (src) { core.forEach(function (c) { c.st = "unk"; }); acc.forEach(function (c) { c.st = "unk"; c.rtt = null; }); }
    var fw = ha ? [{ n: "FW-A", role: "m", st: "ok", cpu: 22, mem: 48, reach: "ok" }, { n: "FW-B", role: "b", st: an ? "warn" : "ok", cpu: 4, mem: 41, reach: "ok", sync: an ? "warn" : "ok" }] : [{ n: "FW-1", role: "s", st: "ok", cpu: 25, mem: 51, reach: "ok" }];
    if (src) fw.forEach(function (f) { f.st = "unk"; f.reach = "unk"; f.cpu = null; f.mem = null; });
    var gws = [
      { g: "Core", n: "CORE VIP 10.0.0.1", rtt: 0.6, sd: 0.1, loss: 0 }, { g: "FW VIP", n: "FW VIP 10.0.255.1", rtt: 0.9, sd: 0.2, loss: 0 },
      { g: "FW Units", n: ha ? "FW-A 10.0.255.2" : "FW-1 10.0.255.2", rtt: 1.0, sd: 0.2, loss: 0 }
    ].concat(ha ? [{ g: "FW Units", n: "FW-B 10.0.255.3", rtt: 1.1, sd: 0.3, loss: 0 }] : []).concat(isps.map(function (x) { return { g: "ISP", n: x.d.n + " GW", rtt: x.rtt, sd: x.rtt ? 0.4 : null, loss: x.loss, st: x.st }; }));
    if (src) gws.forEach(function (g) { g.rtt = null; g.sd = null; g.loss = null; g.st = "unk"; });
    var issues = [];
    if (an) { issues.push({ s: "crit", t: "CORE-SW-2 " + L("离线（ICMP 与 SNMP 均无响应 2 分钟）", "offline (no ICMP or SNMP for 2 min)"), a: "core" }); issues.push({ s: "crit", t: "ISP-B " + L("线路中断（网关 100% 丢包）", "line down (gateway 100% loss)"), a: "wan" }); if (ha) issues.push({ s: "warn", t: "FW-B " + L("配置同步滞后", "config sync lagging"), a: "fw" }); issues.push({ s: "warn", t: "PLAYER-SW-3 " + L("丢包 4%", "4% loss"), a: "acc" }); }
    return { isps: isps, core: core, acc: acc, fw: fw, gws: gws, issues: issues, ha: ha, src: src, an: an };
  }
  P.infraSnap = snap;
  function wanRows(x, compact) {
    return x.isps.map(function (w) {
      var d = w.d, util = w.rx == null ? null : w.rx / d.cap * 100, t = P.times(120, 5);
      var rx = P.series(100 + w.i, 120, d.rx / 1e6, d.rx / 1e7, w.st === "crit" ? { offFrom: 96 } : w.st === "unk" ? { offFrom: 90 } : {}), tx = P.series(200 + w.i, 120, d.tx / 1e6, d.tx / 1e7, w.st === "crit" ? { offFrom: 96 } : w.st === "unk" ? { offFrom: 90 } : {});
      return '<div class="wanrow" data-act="wan" data-i="' + w.i + '" data-key="wan">' +
        '<div><div style="display:flex;gap:6px;align-items:center"><span class="dot ' + P.stateCls[w.st] + '"></span><b>' + d.n + '</b><span class="muted small">' + L(d.c[0], d.c[1]) + '</span></div><div class="small muted">' + L(d.role[0], d.role[1]) + " · " + P.t("probe") + " " + (w.st === "ok" ? '<span class="c-ok">✓ ' + P.fmtMs(w.rtt) + " ms</span>" : w.st === "crit" ? '<span class="c-crit">× 100% ' + P.t("loss") + "</span>" : '<span class="c-unk">? ' + P.t("st_unk") + "</span>") + "</div></div>" +
        '<div class="num"><div class="xs muted">↓ ' + P.t("rx") + "</div>" + P.fmtBps(w.rx) + "</div>" +
        '<div class="num"><div class="xs muted">↑ ' + P.t("tx") + "</div>" + P.fmtBps(w.tx) + "</div>" +
        '<div class="ub"><div class="xs muted num" style="display:flex;justify-content:space-between"><span>' + P.t("util") + '</span><span>' + (util == null ? "—" : util.toFixed(1) + "%") + " / " + P.fmtBps(d.cap) + '</span></div><div class="bar' + (util > 80 ? " crit" : util > 60 ? " warn" : "") + '"><i style="width:' + (util || 0) + '%"></i></div></div>' +
        '<div class="c">' + P.chart({ t: t, unit: "Mbps", fmtV: function (v) { return v.toFixed(0) + " Mbps"; }, title: d.n + " · " + L("实时 10 分钟", "live 10 min"), axes: !compact, xaxis: false, yMax: P.niceMax(d.cap / 1e6 * .5), ticks: [0, P.niceMax(d.cap / 1e6 * .5)], series: [{ label: "↓ RX", color: "#5AA9F8", values: rx, area: true }, { label: "↑ TX", color: "#E4DFCB", values: tx }] }, "", "height:100%") + "</div></div>";
    }).join("");
  }
  function fwCard(x) {
    var u = x.fw.map(function (f) {
      var role = f.role === "m" ? P.t("role_m") : f.role === "b" ? P.t("role_b") : P.t("single");
      return '<div class="unit"><div style="display:flex;gap:6px;align-items:center"><span class="dot ' + P.stateCls[f.st] + '"></span><b>' + f.n + '</b><span class="tag">' + role + "</span>" + (f.sync === "warn" ? '<span class="pill warn" style="margin-left:auto">▲ ' + L("同步滞后 3 分钟", "sync lag 3 min") + "</span>" : "") + "</div>" +
        '<div class="small num t2">' + P.t("cpu") + " " + (f.cpu == null ? "—" : f.cpu + "%") + " · " + P.t("mem") + " " + (f.mem == null ? "—" : f.mem + "%") + " · " + P.t("reach") + " " + (f.reach === "ok" ? '<span class="c-ok">✓</span>' : '<span class="c-unk">?</span>') + "</div></div>";
    }).join("");
    return '<section class="card" data-sec="fw"><h2>' + P.t("fw") + ' <span class="tag">' + (x.ha ? P.t("ha") : P.t("single")) + '</span><span class="meta">' + (x.ha ? "VIP 10.0.255.1 · " + L("主备未切换", "no failover") : L("单机部署，无 VIP", "single unit, no VIP")) + "</span></h2>" +
      '<div class="ha" style="' + (x.ha ? "" : "grid-template-columns:minmax(0,1fr)") + '">' + u + "</div></section>";
  }
  function coreCard(x) {
    return '<section class="card" data-sec="core"><h2>' + P.t("core") + '<span class="meta">' + x.core.length + "</span></h2>" +
      '<table class="tbl dense"><thead><tr><th>' + L("设备", "Device") + "</th><th>" + P.t("status") + '</th><th class="r">CPU</th><th class="r">' + P.t("mem") + '</th><th class="r">' + P.t("ports") + '</th><th class="r">' + P.t("uptime") + "</th></tr></thead><tbody>" +
      x.core.map(function (c) { return '<tr class="' + (c.st === "crit" ? "bad" : "") + '"><td><b>' + c.n + '</b> <span class="muted xs">' + c.m + "</span></td><td>" + P.pill(c.st, c.st === "crit" ? P.t("st_off") : null) + '</td><td class="r">' + (c.cpu == null ? "—" : c.cpu + "%") + '</td><td class="r">' + (c.mem == null ? "—" : c.mem + "%") + '</td><td class="r">' + c.pu + "/" + c.pt + '</td><td class="r">' + c.up + "</td></tr>"; }).join("") + "</tbody></table></section>";
  }
  var ROLE = { dist: ["汇聚", "Distribution"], stage: ["舞台", "Stage"], player: ["选手", "Player"], prod: ["制作 / OB", "Production / OB"], mgmt: ["管理", "Management"] };
  function accCard(x, mode) {
    var groups = {}; x.acc.forEach(function (a) { (groups[a.role] = groups[a.role] || []).push(a); });
    var body = '<div class="devflow">' + Object.keys(groups).map(function (g) {
      return '<div class="dgrp" style="--n:' + groups[g].length + '"><div class="xs muted">' + L(ROLE[g][0], ROLE[g][1]) + "</div>" + '<div class="devgrid2">' + groups[g].map(function (a) {
        return '<div class="dev ' + (a.st === "warn" ? "warn" : a.st === "crit" ? "crit" : "") + '"><span class="dot ' + P.stateCls[a.st] + '"></span><span class="nm">' + a.n + '</span><span class="num t2">' + (a.rtt == null ? "—" : a.rtt.toFixed(1) + " ms") + '</span><span class="sub">' + (a.loss ? '<span class="c-warn">' + P.t("loss") + " " + a.loss + "%</span> · " : "") + P.t("uptime") + " " + a.up + (a.restart ? ' · <span class="c-warn">' + P.t("restarted") + "</span>" : "") + "</span></div>";
      }).join("") + "</div></div>";
    }).join("") + "</div>";
    return '<section class="card" data-sec="acc"><h2>' + P.t("access") + '<span class="meta">' + x.acc.length + " · " + L("设备 Ping 与运行时长", "device ping & uptime") + "</span></h2>" + body + "</section>";
  }
  function gwCard(x) {
    return '<section class="card"><h2>' + P.t("gw") + '<span class="meta">' + L("窗口 60 秒", "60 s window") + "</span></h2>" +
      '<table class="tbl dense"><thead><tr><th>' + P.t("group") + "</th><th>" + P.t("target") + '</th><th class="r">RTT</th><th class="r">σ</th><th class="r">' + P.t("loss") + "</th></tr></thead><tbody>" +
      x.gws.slice().sort(function (a, b) { return (b.st === "crit") - (a.st === "crit"); }).map(function (g) { return '<tr class="' + (g.st === "crit" ? "bad" : "") + '"><td class="muted">' + g.g + '</td><td class="mono">' + g.n + '</td><td class="r">' + (g.rtt == null ? "—" : P.fmtMs(g.rtt) + " ms") + '</td><td class="r">' + (g.sd == null ? "—" : g.sd.toFixed(1)) + '</td><td class="r ' + (g.loss ? "c-crit" : "") + '">' + (g.loss == null ? "—" : g.loss + "%") + "</td></tr>"; }).join("") + "</tbody></table></section>";
  }
  function misc(x) {
    var ap = '<section class="card"><h2>' + P.t("wireless") + '<span class="meta">' + L("独立统计，不计入基础设施健康", "separate; not part of infra health") + "</span></h2><div class=\"cb small\">" +
      (x.src ? '<span class="c-unk">? ' + P.t("st_unk") + "</span>" : x.an ? '<div><b>AP 23/25</b> ' + L("在线", "online") + '</div><div class="t2">AP-STAGE-L2 · ' + L("离线 4 分钟", "offline 4 min") + '</div><div class="t2">AP-PRESS-1 · ' + L("ICMP 丢包 12%", "ICMP loss 12%") + "</div>" : "<b>AP 25/25</b> " + L("在线", "online")) +
      '<div class="xs" style="margin-top:6px"><a href="#infra">UniFi ↗</a> · <a href="#infra">Grafana ↗</a></div></div></section>';
    var ob = '<section class="card"><h2>' + P.t("remote_ob") + '</h2><div class="cb small"><span class="pill uncfg">— ' + P.t("st_uncfg") + '</span> <span class="muted">' + L("已启用但未指定隧道接口 · 在 管理 → Remote OB 补齐", "Enabled, no tunnel interface · complete it in Admin → Remote OB") + "</span></div></section>";
    var vl = '<section class="card"><h2>' + P.t("vlan") + '<span class="meta">SVI RX/TX</span></h2><div class="devgrid">' + [["10", "PLAYER"], ["20", "STAGE"], ["30", "PROD"], ["40", "OB"], ["50", "PRESS"], ["99", "MGMT"]].map(function (v, i) {
      return '<div class="dev"><span class="dot ok"></span><span class="nm">VLAN ' + v[0] + " · " + v[1] + '</span><span class="num t2">' + (40 + i * 23) + " M</span>" + '<span class="sub" style="height:22px">' + P.chart({ t: P.times(60, 10), axes: false, unit: "Mbps", title: "VLAN " + v[0], fmtV: function (q) { return q.toFixed(0) + " Mbps"; }, series: [{ label: "RX", color: "#5AA9F8", values: P.series(300 + i, 60, 40 + i * 23, 8) }] }, "", "height:22px") + "</span></div>";
    }).join("") + "</div></section>";
    return { ap: ap, ob: ob, vl: vl };
  }
  function histCard() {
    var t = P.times(144, 600);
    return '<section class="card" data-sec="hist"><h2>' + P.t("wan_hist") + ' <span class="meta">' + L("跟随全局时间范围 · 24 小时 · 步长 10 分钟 · 断点不插值", "follows global range · 24 h · 10 min step · gaps not interpolated") + "</span></h2>" +
      '<div class="cb" style="display:grid;gap:8px">' + P.chart({ t: t, unit: "Mbps", title: L("WAN 合计", "WAN total"), fmtV: function (v) { return v.toFixed(0) + " Mbps"; }, yMax: 1500, ticks: [0, 750, 1500], series: P.ISPS.slice(0, Math.max(1, S.isp)).map(function (d, i) { return { label: d.n + " ↓", color: ["#5AA9F8", "#EE7AB6", "#E4DFCB", "#4FD1C5"][i], values: P.series(500 + i, 144, d.rx / 1e6 * .8, d.rx / 1e7 * 3) }; }) }, "", "height:180px") + "</div></section>";
  }
  function healthBar(x) {
    var bad = x.issues.filter(function (i) { return i.s === "crit"; }).length;
    return '<div class="hsum" data-key="health"><span class="big">' + (x.src ? '<span class="c-stale">◷ ' + L("监控盲区：Prometheus 断开", "Monitoring blind: Prometheus disconnected") + "</span>" : !x.issues.length ? '<span class="c-ok">✓ ' + P.t("all_good") + "</span>" : '<span class="c-crit">× ' + P.t("n_issues", { n: x.issues.length }) + "</span>") + "</span>" +
      '<div class="reasons">' + x.issues.map(function (i) { return '<button data-act="jump" data-a="' + i.a + '"><span class="c-' + i.s + '">' + P.stateGlyph[i.s] + "</span> " + P.esc(i.t) + "</button>"; }).join("") + "</div>" +
      '<span class="sp"></span><span class="small muted">' + L("网络设备 ", "Network devices ") + '<b class="t2">' + (x.src ? "?" : (16 - bad + (bad ? 0 : 0))) + "/16</b> · " + P.t("players_sep") + " · " + P.t("sys_bar") + ' <b class="' + (x.src ? "c-stale" : "c-ok") + '">' + (x.src ? L("过期 3 分钟", "stale 3 min") : P.ago(4)) + "</b></span></div>";
  }
  P.pages.infra = function () {
    var x = snap(), m = misc(x), A = S.v.infra !== "B";
    var head = '<div class="ph"><h1>' + P.t("infra_title") + '</h1><span class="sub">' + L("实时状态优先；历史曲线按需展开", "Live state first; history on demand") + "</span><span class=\"sp\"></span><button class=\"btn sm\" data-act=\"tog\" data-k=\"infraHist\">" + (S.infraHist ? P.t("hide_hist") : P.t("show_hist")) + '</button><button class="btn sm" data-set="screen" data-val="' + (!S.screen) + '">' + (S.screen ? "⤡ " + P.t("exit_fs") : "⤢ " + L("基础设施大屏", "Infra screen")) + "</button></div>";
    if (A) {
      return '<main data-page="infra" data-variant="A">' + head + healthBar(x) +
        '<div class="grid" style="grid-template-columns:minmax(0,1.9fr) minmax(0,1fr);align-items:start">' +
        '<div class="grid"><section class="card" data-sec="wan"><h2>' + P.t("wan") + '<span class="meta">' + L("实时 10 分钟 · 点击查看详情", "live 10 min · click for detail") + '</span></h2><div class="wanl">' + wanRows(x) + "</div></section>" + accCard(x) + m.vl + (S.infraHist ? histCard() : "") + "</div>" +
        '<div class="grid">' + fwCard(x) + coreCard(x) + gwCard(x) + m.ap + m.ob + "</div></div></main>";
    }
    var tab = S.infraTab || "wan";
    var charts = tab === "wan" ? wanRows(x) + '<div class="cb">' + histCard() + "</div>" : tab === "vlan" ? m.vl : m.ob;
    return '<main data-page="infra" data-variant="B">' + head + healthBar(x) +
      '<div class="grid" style="grid-template-columns:minmax(0,1fr) minmax(0,1.4fr);align-items:start">' +
      '<div class="grid">' + fwCard(x) + coreCard(x) + accCard(x) + gwCard(x) + m.ap + "</div>" +
      '<section class="card" style="position:sticky;top:56px"><div class="tabs" style="margin:0;padding:0 6px">' + [["wan", P.t("wan")], ["vlan", P.t("vlan")], ["ob", P.t("remote_ob")]].map(function (t) { return '<button data-set="infraTab" data-val="' + t[0] + '" aria-selected="' + (tab === t[0]) + '">' + t[1] + "</button>"; }).join("") + "</div>" + charts + "</section></div></main>";
  };
  P.pbarExtra.infra = function () { return "<label>" + P.t("fw_mode") + " " + P.seg("fwMode", [["ha", P.t("ha")], ["single", P.t("single")]], S.fwMode) + "</label><label>" + P.t("isp_n") + " " + P.seg("isp", [[1, "1"], [2, "2"], [3, "3"], [4, "4"]], S.isp) + "</label>"; };
  P.acts.tog = function (a) { S[a.dataset.k] = !S[a.dataset.k]; P.render(); };
  P.acts.jump = function (a) { var el = document.querySelector('[data-sec="' + a.dataset.a + '"]'); if (el) { el.scrollIntoView({ block: "center" }); el.classList.remove("flash"); void el.offsetWidth; el.classList.add("flash"); } };
  P.acts.wan = function (a) {
    var x = snap(), w = x.isps[+a.dataset.i]; if (!w) return;
    var t = P.times(120, 5), d = w.d;
    P.openDrawer(d.n + " · " + L(d.c[0], d.c[1]), '<dl class="kv"><dt>' + P.t("status") + "</dt><dd>" + P.pill(w.st) + "</dd><dt>" + P.t("cap") + "</dt><dd>" + P.fmtBps(d.cap) + "</dd><dt>" + P.t("rx") + "</dt><dd>" + P.fmtBps(w.rx) + "</dd><dt>" + P.t("tx") + "</dt><dd>" + P.fmtBps(w.tx) + "</dd><dt>" + P.t("probe") + '</dt><dd class="mono">' + d.n + " GW · " + (w.rtt ? P.fmtMs(w.rtt) + " ms" : "—") + "</dd><dt>" + L("接口", "Interface") + '</dt><dd class="mono">FW-A port' + (w.i + 1) + "</dd></dl>" +
      '<h4 style="margin:14px 0 6px">' + L("流量（实时 10 分钟）", "Traffic (live 10 min)") + "</h4>" + P.chart({ t: t, unit: "Mbps", fmtV: function (v) { return v.toFixed(0) + " Mbps"; }, title: d.n, yMax: P.niceMax(d.cap / 1e6 * .5), series: [{ label: "↓ RX", color: "#5AA9F8", values: P.series(100 + w.i, 120, d.rx / 1e6, d.rx / 1e7), area: true }, { label: "↑ TX", color: "#E4DFCB", values: P.series(200 + w.i, 120, d.tx / 1e6, d.tx / 1e7) }] }, "", "height:200px") +
      '<table class="tbl dense" style="margin-top:10px"><thead><tr><th></th><th class="r">Min</th><th class="r">Avg</th><th class="r">P95</th><th class="r">Max</th></tr></thead><tbody><tr><td>↓ RX</td><td class="r">540</td><td class="r">618</td><td class="r">672</td><td class="r">701</td></tr><tr><td>↑ TX</td><td class="r">160</td><td class="r">188</td><td class="r">210</td><td class="r">233</td></tr></tbody></table><p class="xs muted">' + L("统计基于原始样本；单位 Mbps", "Statistics from raw samples; Mbps") + "</p>");
  };
  /* shared drawer (Inspector) */
  P.openDrawer = function (title, body) {
    var d = document.getElementById("drawer"); if (d) d.remove();
    d = document.createElement("aside"); d.id = "drawer"; d.className = "drawer"; d.setAttribute("aria-label", title);
    d.innerHTML = "<header><b>" + P.esc(title) + '</b><span class="sp"></span><button class="btn sm ghost" data-act="closeDrawer">✕ ' + P.t("close") + '</button></header><div class="body">' + body + "</div>";
    document.body.appendChild(d); d.querySelectorAll("[data-chart]").forEach(P.drawChart);
  };
  P.acts.closeDrawer = function () { var d = document.getElementById("drawer"); if (d) d.remove(); };
  P.acts.esc = P.acts.closeDrawer;
})();
