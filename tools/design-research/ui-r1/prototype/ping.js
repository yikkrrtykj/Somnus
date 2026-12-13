/* Ping: A card wall / B status table with inline trend. Groups keep V1 business order; anomalies stay in place. */
"use strict";
(function () {
  var S = P.S, L = P.L;
  var GROUPS = [["Core", "核心", "Core"], ["FW", "FW VIP", "FW VIP"], ["FWUnit", "FW 单元", "FW units"], ["ISP", "ISP 网关", "ISP gateways"], ["Stage", "舞台", "Stage"], ["Dist", "汇聚", "Distribution"], ["Server", "服务器", "Servers"], ["AP", "AP ICMP", "AP ICMP"], ["Custom", "自定义", "Custom"]];
  function targets(n) {
    // distribution of n targets over groups (scaled, keeps singleton groups)
    var base = { 10: [1, 1, 2, 2, 2, 1, 1, 0, 0], 30: [2, 1, 2, 2, 6, 4, 5, 6, 2], 60: [2, 1, 2, 4, 12, 8, 9, 18, 4] }[n] || [2, 1, 2, 2, 6, 4, 5, 6, 2];
    var out = [], k = 0;
    GROUPS.forEach(function (g, gi) {
      for (var i = 0; i < base[gi]; i++) {
        var r = P.rng(gi * 100 + i + 7), nm = { Core: "CORE-SW-" + (i + 1), FW: "FW-VIP", FWUnit: "FW-" + "AB"[i % 2], ISP: P.ISPS[i % 4].n + " GW", Stage: "STAGE-SW-" + (i + 1), Dist: "DIST-SW-" + (i + 1), Server: ["NTP", "DNS-1", "DNS-2", "GAME-SRV-1", "GAME-SRV-2", "OBS-1", "OBS-2", "REPLAY", "LOG"][i % 9] + (i >= 9 ? "-" + i : ""), AP: "AP-" + ["STAGE", "HALL", "PRESS", "BACK"][i % 4] + "-" + (Math.floor(i / 4) + 1), Custom: ["www.qq.com", "steam CDN", "game-auth.example", "8.8.8.8"][i % 4] }[g[0]];
        var t = { id: g[0] + i, g: g[0], n: nm, ip: "10." + (gi + 1) + "." + (i + 1) + ".1", base: g[0] === "ISP" ? 3 + r() * 4 : g[0] === "Custom" ? 18 + r() * 30 : 0.6 + r() * 2, st: "ok", k: k++ };
        var an = S.scenario === "anom";
        if (an && g[0] === "AP" && i === 1) t.st = "crit";
        if (an && g[0] === "Stage" && i === 1) t.st = "warn";
        if (an && g[0] === "ISP" && i === 1) t.st = "crit";
        if (an && g[0] === "Server" && i === 3) t.st = "warn";
        if (S.scenario === "src") t.st = "unk";
        var tr = P.trend(900 + t.k, 120, t.base, t.base * .15, t.st === "crit" ? { offFrom: .84 } : t.st === "warn" ? { lossRate: .08, lossBurst: [.95, 3] } : t.st === "unk" ? { srcFrom: .75 } : (t.k % 9 === 4 ? { missRun: [.4, 6] } : {}));
        t.values = tr.values; t.lossv = tr.loss; t.srcFrom = t.st === "unk" ? 90 : null;
        t.rtt = t.values[119]; t.loss = t.st === "unk" ? null : P.lossNow(tr.loss);
        t.jit = t.st === "unk" ? null : t.base * .12;
        out.push(t);
      }
    });
    return out;
  }
  P.pingTargets = targets;
  function cols() { var w = innerWidth; return w >= 1600 ? 5 : w >= 1051 ? 4 : w >= 721 ? 3 : w >= 481 ? 2 : 1; }
  function abar(ts) {
    var bad = ts.filter(function (t) { return t.st !== "ok"; });
    if (S.scenario === "src") return '<div class="abar"><span class="c-stale">◷ ' + L("数据源断开：全部读数未知（不是目标离线）", "Source disconnected: all readings unknown (targets are not offline)") + "</span></div>";
    return '<div class="abar" data-key="abar"><b>' + (bad.length ? '<span class="c-crit">' + P.t("abn") + " " + bad.length + "</span>" : '<span class="c-ok">✓ ' + P.t("all_good") + "</span>") + "</b>" + bad.map(function (t) { return '<button class="' + (t.st === "warn" ? "w" : "") + '" data-act="locate" data-id="' + t.id + '">' + P.stateGlyph[t.st] + " " + P.esc(t.n) + " · " + (t.rtt == null ? P.t("lost") : P.fmtMs(t.rtt) + " ms") + (t.loss ? " · " + t.loss.toFixed(0) + "%" : "") + "</button>"; }).join("") +
      '<span class="sp"></span><span class="muted">' + ts.length + " " + L("个目标 · 固定分组顺序 · 异常原地高亮", "targets · fixed group order · anomalies highlighted in place") + "</span></div>";
  }
  function spec(t, axes) { return { t: P.times(120, 2), unit: "ms", title: t.n, axes: axes, xaxis: false, srcFrom: t.srcFrom, yFloor: Math.max(2, t.base * 2), series: [{ label: t.n, color: "#7FB2F0", values: t.values, loss: t.lossv }] }; }
  function card(t) {
    var sel = S.cmp.indexOf(t.id) >= 0;
    return '<div class="pc ' + (t.st === "crit" ? "crit" : t.st === "warn" ? "warn" : "") + (sel ? " picked" : "") + '" id="t-' + t.id + '" data-act="pick" data-id="' + t.id + '" data-key="target" data-state="' + t.st + '">' +
      '<div class="n"><span class="dot ' + P.stateCls[t.st] + '"></span><span>' + P.esc(t.n) + '</span><span class="sp"></span><span class="mono xs muted">' + t.ip + "</span></div>" +
      '<div class="v"><b class="' + (t.st === "crit" ? "c-crit" : t.st === "warn" ? "c-warn" : "") + '">' + (t.rtt == null ? (t.st === "unk" ? "?" : P.t("lost")) : P.fmtMs(t.rtt)) + "</b><span>" + (t.rtt == null ? "" : "ms") + "</span><span>" + P.t("loss") + " " + (t.loss == null ? "—" : t.loss.toFixed(0) + "%") + "</span><span>" + P.t("jitter") + " " + (t.jit == null ? "—" : t.jit.toFixed(1)) + "</span></div>" +
      P.chart(spec(t, false), "", "height:40px") + "</div>";
  }
  function wall(ts) {
    var c = cols(), by = {};
    ts.forEach(function (t) { (by[t.g] = by[t.g] || []).push(t); });
    return '<div class="pwall" style="--cols:' + c + '">' + GROUPS.filter(function (g) { return by[g[0]]; }).map(function (g) {
      var list = by[g[0]], span = Math.min(list.length, c);
      return '<div class="pgrp" style="--span:' + span + '"><h3>' + L(g[1], g[2]) + ' <span class="muted">' + list.length + '</span></h3><div class="pgrid">' + list.map(card).join("") + "</div></div>";
    }).join("") + "</div>";
  }
  function table(ts) {
    var by = {}; ts.forEach(function (t) { (by[t.g] = by[t.g] || []).push(t); });
    return '<section class="card"><div class="scroll"><table class="tbl dense"><thead><tr><th style="width:28px"></th><th>' + P.t("target") + "</th><th>" + L("地址", "Address") + '</th><th class="r">RTT</th><th class="r">' + P.t("loss") + '</th><th class="r">' + P.t("jitter") + '</th><th style="width:40%">' + P.t("trend") + " · 10 min</th></tr></thead><tbody>" +
      GROUPS.filter(function (g) { return by[g[0]]; }).map(function (g) {
        return '<tr><td colspan="7" style="height:24px;background:var(--bg0);color:var(--t2);font-size:12px;font-weight:600">' + L(g[1], g[2]) + ' <span class="muted" style="font-weight:400">' + by[g[0]].length + "</span></td></tr>" + by[g[0]].map(function (t) {
          return '<tr id="t-' + t.id + '" class="' + (t.st === "crit" ? "bad" : t.st === "warn" ? "deg" : "") + (S.cmp.indexOf(t.id) >= 0 ? " sel" : "") + '" data-key="target" data-state="' + t.st + '"><td><input type="checkbox" data-act="pick" data-id="' + t.id + '"' + (S.cmp.indexOf(t.id) >= 0 ? " checked" : "") + ' aria-label="' + P.esc(t.n) + '"></td><td><span class="dot ' + P.stateCls[t.st] + '"></span> ' + P.esc(t.n) + '</td><td class="mono muted">' + t.ip + '</td><td class="r ' + (t.st === "crit" ? "c-crit" : t.st === "warn" ? "c-warn" : "") + '"><b>' + (t.rtt == null ? (t.st === "unk" ? "?" : P.t("lost")) : P.fmtMs(t.rtt) + " ms") + '</b></td><td class="r">' + (t.loss == null ? "—" : t.loss.toFixed(0) + "%") + '</td><td class="r">' + (t.jit == null ? "—" : t.jit.toFixed(1)) + "</td><td>" + P.chart(spec(t, false), "", "height:22px") + "</td></tr>";
        }).join("");
      }).join("") + "</tbody></table></div></section>";
  }
  function compare(ts) {
    var sel = ts.filter(function (t) { return S.cmp.indexOf(t.id) >= 0; });
    var cols = ["#5AA9F8", "#EE7AB6", "#E4DFCB", "#4FD1C5"];
    var stale = S.cmp.length - sel.length;
    return '<section class="card" style="margin-top:var(--sp3)" data-sec="cmp"><h2>' + P.t("compare") + ' <span class="muted small" style="font-weight:400">' + sel.length + "/4</span>" + (stale ? '<span class="pill warn">' + L(stale + " 个选择已失效", stale + " stale selections") + "</span>" : "") + '<span class="sp"></span><button class="btn sm" data-act="cmpclear">' + P.t("clear") + '</button><button class="btn sm" data-act="csv">' + P.t("csv") + "</button></h2>" +
      (sel.length ? '<div class="cb cmp">' + P.chart({ t: P.times(120, 2), unit: "ms", title: "RTT", series: sel.map(function (t, i) { return { label: t.n, color: cols[i], values: t.values, loss: t.lossv }; }) }, "", "height:170px") +
        P.chart({ t: P.times(120, 2), unit: "%", title: L("丢包", "Loss"), fmtV: function (v) { return v.toFixed(0) + "%"; }, yMax: 100, ticks: [0, 100], series: sel.map(function (t, i) { return { label: t.n, color: cols[i], values: t.lossv.map(function (l) { return l == null ? null : l * 100; }) }; }) }, "", "height:64px") +
        '<table class="tbl dense"><thead><tr><th>' + P.t("target") + '</th><th class="r">' + P.t("avg") + '</th><th class="r">P95</th><th class="r">' + P.t("max") + '</th><th class="r">' + L("样本", "Samples") + "</th></tr></thead><tbody>" + sel.map(function (t, i) { var v = t.values.filter(function (x) { return x != null; }).sort(function (a, b) { return a - b; }); return '<tr><td><i class="seat-sw" style="background:' + cols[i] + '"></i> ' + P.esc(t.n) + '</td><td class="r">' + (v.length ? P.fmtMs(v.reduce(function (a, b) { return a + b; }, 0) / v.length) : "—") + '</td><td class="r">' + (v.length ? P.fmtMs(v[Math.floor(v.length * .95)]) : "—") + '</td><td class="r">' + (v.length ? P.fmtMs(v[v.length - 1]) : "—") + '</td><td class="r">' + v.length + "/120</td></tr>"; }).join("") + "</tbody></table></div>"
        : '<div class="cb muted small">' + P.t("compare_hint") + "</div>") + "</section>";
  }
  P.pages.ping = function () {
    var ts = targets(S.pingN), view = S.v.ping === "B" ? "table" : "cards";
    var tabs = '<div class="tabs">' + [["mon", L("监控墙", "Wall")], ["custom", P.t("custom")]].map(function (t) { return '<button data-set="pingTab" data-val="' + t[0] + '" aria-selected="' + ((S.pingTab || "mon") === t[0]) + '">' + t[1] + "</button>"; }).join("") + "</div>";
    var head = '<div class="ph"><h1>' + P.t("ping_title") + '</h1><span class="sub">' + L("采样间隔按目标类别取自配置（不在界面写死）", "Sample step per target class comes from configuration (never hard-coded)") + '</span><span class="sp"></span><button class="btn sm" data-act="hist">' + P.t("hist") + '</button><button class="btn sm" data-act="csv">' + P.t("csv") + "</button></div>";
    if ((S.pingTab || "mon") === "custom") return "<main data-page=\"ping\">" + head + tabs + custom() + "</main>";
    return '<main data-page="ping" data-variant="' + S.v.ping + '">' + head + tabs + abar(ts) + (view === "table" ? table(ts) : wall(ts)) + compare(ts) + "</main>";
  };
  function custom() {
    return '<div class="grid" style="grid-template-columns:minmax(0,1fr) minmax(0,1.4fr);align-items:start"><section class="card"><h2>' + L("新增自定义目标", "Add custom target") + '</h2><div class="cb fgrid"><label class="field"><span>' + L("名称", "Name") + '</span><input class="in" value="steam CDN"></label><label class="field"><span>' + L("地址或域名", "Address or hostname") + '</span><input class="in" value="cdn.example.net"></label><label class="field"><span>' + L("协议", "Protocol") + '</span><select class="in"><option>ICMP</option><option disabled>TCP（V2.1）</option></select></label></div><div class="cb"><button class="btn pri" data-act="fakeSave">' + L("加入草稿", "Add to draft") + '</button> <span class="xs muted">' + L("自定义目标经配置草稿 → 预检 → 应用生效", "Takes effect via draft → pre-flight → apply") + '</span></div></section>' +
      '<section class="card"><h2>' + L("DNS 目标解析代次", "DNS target generations") + '</h2><table class="tbl dense"><thead><tr><th>' + P.t("target") + "</th><th>Generation</th><th>" + L("解析地址", "Resolved") + "</th><th>" + L("开始", "Since") + '</th></tr></thead><tbody><tr><td>cdn.example.net</td><td>3 <span class="pill info">' + L("当前", "current") + '</span></td><td class="mono">203.0.113.24</td><td>14:52</td></tr><tr><td></td><td>2</td><td class="mono">203.0.113.9</td><td>11:20</td></tr><tr><td></td><td>1</td><td class="mono">198.51.100.7</td><td>09:02</td></tr></tbody></table><div class="cb xs muted">' + L("解析地址变化即新代次；历史不跨代次拼接", "A new address starts a new generation; history is not joined across generations") + "</div></section></div>";
  }
  P.pbarExtra.ping = function () { return "<label>" + P.t("targets") + " " + P.seg("pingN", [[10, "10"], [30, "30"], [60, "60"]], S.pingN) + "</label>"; };
  P.acts.pick = function (a, e) {
    var id = a.dataset.id, i = S.cmp.indexOf(id);
    if (i >= 0) S.cmp.splice(i, 1); else if (S.cmp.length < 4) S.cmp.push(id); else { P.toast(L("最多对比 4 个目标", "Compare at most 4 targets")); if (e.target.type === "checkbox") e.target.checked = false; return; }
    var y = scrollY; P.render(); scrollTo(0, y);
  };
  P.acts.cmpclear = function () { S.cmp = []; P.render(); };
  P.acts.locate = function (a) { var el = document.getElementById("t-" + a.dataset.id); if (el) { el.scrollIntoView({ block: "center" }); el.classList.remove("flash"); void el.offsetWidth; el.classList.add("flash"); } };
  P.acts.csv = function () { P.toast(L("原型：已生成 CSV（模拟，不下载）", "Prototype: CSV generated (simulated, no download)")); };
  P.acts.hist = function () { S.tmode = "history"; S.twin = 3600; S.tsrc = ""; P.render(); P.toast(L("已切换到历史 1 小时：顶栏显示“回到实时”", "Switched to 1 h history: top bar shows Back to LIVE")); };
  P.acts.fakeSave = function () { P.toast(L("原型：已加入草稿（未连接任何服务）", "Prototype: added to draft (no service connected)")); };
})();
