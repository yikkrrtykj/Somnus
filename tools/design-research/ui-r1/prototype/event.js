/* Event / tournament screen. Layout ids and team rows mirror web/src/live/layouts.ts (stage order is physical). */
"use strict";
(function () {
  var S = P.S, L = P.L;
  var LAYOUTS = {
    "match-5v5": { size: 5, rows: [[1, 2]] },
    "tournament-6": { size: 3, rows: [[1, 2, 3], [4, 5, 6]] },
    "tournament-64-2layer": { size: 4, rows: [[9, 10, 11, 12, 13, 14, 15, 16], [1, 2, 3, 4, 5, 6, 7, 8]] },
    "tournament-64-233": { size: 4, rows: [[11, 12, 13, 14, 15, 16], [5, 6, 7, 8, 9, 10], [1, 2, 3, 4]] },
    "tournament-64-332": { size: 4, rows: [[13, 14, 15, 16], [7, 8, 9, 10, 11, 12], [1, 2, 3, 4, 5, 6]] }
  };
  P.LAYOUTS = LAYOUTS;
  var LNAME = { "match-5v5": ["5v5 对战", "5v5 match"], "tournament-6": ["6 队赛（每队 3 人）", "6 teams × 3"], "tournament-64-2layer": ["64 人 · 两层", "64 players · 2 rows"], "tournament-64-233": ["64 人 · 233", "64 players · 2-3-3"], "tournament-64-332": ["64 人 · 332", "64 players · 3-3-2"] };
  P.layoutName = function (id) { var n = LNAME[id]; return L(n[0], n[1]); };
  var SER = ["var(--s1)", "var(--s2)", "var(--s3)", "var(--s4)", "var(--s5)"];
  var SERHEX = ["#5AA9F8", "#EE7AB6", "#E4DFCB", "#4FD1C5", "#F6A96B"];
  var ISPS = [
    { n: "ISP-A", c: ["电信 2G", "Telecom 2G"], cap: 2e9, rx: 6.2e8, tx: 1.9e8, role: ["主", "primary"] },
    { n: "ISP-B", c: ["联通 1G", "Unicom 1G"], cap: 1e9, rx: 2.4e8, tx: 0.8e8, role: ["主", "primary"] },
    { n: "ISP-C", c: ["移动 1G", "Mobile 1G"], cap: 1e9, rx: 0.9e8, tx: 0.3e8, role: ["备", "backup"] },
    { n: "ISP-D", c: ["专线 500M", "Leased 500M"], cap: 5e8, rx: 0.4e8, tx: 0.2e8, role: ["备", "backup"] }
  ];
  P.ISPS = ISPS;

  function ispState(i) { if (S.scenario === "src") return "unk"; if (S.scenario === "anom" && i === 1) return "crit"; return "ok"; }
  function ispStrip() {
    var n = Math.max(1, Math.min(4, S.isp)), cells = "", trx = 0, ttx = 0;
    for (var i = 0; i < n; i++) {
      var d = ISPS[i], st = ispState(i), down = st === "crit";
      var rx = st === "unk" ? null : down ? 0 : d.rx, tx = st === "unk" ? null : down ? 0 : d.tx;
      if (rx != null) { trx += rx; ttx += tx; }
      var t = P.times(120, 5);
      var rxs = P.series(100 + i, 120, d.rx / 1e6, d.rx / 1e7, down ? { offFrom: 96 } : st === "unk" ? { offFrom: 90 } : {}).map(function (v) { return v; });
      var txs = P.series(200 + i, 120, d.tx / 1e6, d.tx / 1e7, down ? { offFrom: 96 } : st === "unk" ? { offFrom: 90 } : {});
      var util = rx == null ? null : rx / d.cap * 100;
      cells += '<div class="isp-c' + (down ? " bad" : "") + '" data-key="isp">' +
        '<div class="nm"><b>' + d.n + ' <span class="muted" style="font-weight:400">' + L(d.c[0], d.c[1]) + "</span></b>" +
        '<span class="small">' + (down ? '<span class="c-crit">× ' + P.t("isp_down") + "</span>" : st === "unk" ? '<span class="c-unk">? ' + P.t("st_unk") + "</span>" : '<span class="c-ok">✓</span> <span class="muted">' + L(d.role[0], d.role[1]) + (util != null ? " · " + util.toFixed(0) + "%" : "") + "</span>") + "</span></div>" +
        '<div class="ch2"><div class="rd"><span><small>↓</small>' + P.fmtBps(rx) + '</span><span><small>↑</small>' + P.fmtBps(tx) + "</span></div>" +
        P.chart({ t: t, unit: "Mbps", axes: false, sw: 1.2, title: d.n, fmtV: function (v) { return v.toFixed(0) + " Mbps"; }, yMax: P.niceMax(d.cap / 1e6 * 0.5), series: [{ label: P.t("rx"), color: "#5AA9F8", values: rxs, area: true }, { label: P.t("tx"), color: "#E4DFCB", values: txs }] }, "", "height:100%") +
        "</div></div>";
    }
    return '<div class="isp" style="--n:' + n + '">' + cells + "</div>";
  }

  function yMaxFor(all) {
    if (S.ymode === "fixed") return 100;
    var vals = []; all.forEach(function (p) { p.values.forEach(function (v) { if (v != null) vals.push(v); }); });
    vals.sort(function (a, b) { return a - b; });
    var p99 = vals.length ? vals[Math.floor(vals.length * 0.99)] : 0;
    return P.niceMax(Math.max(60, p99 * 1.2));
  }
  function teamState(ps) { ps = ps.filter(function (p) { return p.state !== "uncfg"; }); if (!ps.length) return "uncfg"; if (ps.some(function (p) { return p.state === "crit" || p.state === "off"; })) return "crit"; if (ps.some(function (p) { return p.state === "warn" || p.state === "loss"; })) return "warn"; if (ps.every(function (p) { return p.state === "ok"; })) return "ok"; return "unk"; }
  function seatAttrs(p) { return ' data-key="seat" data-state="' + p.state + '"'; }
  function rttCell(p) { var c = P.stateCls[p.state]; if (p.state === "uncfg") return '<span class="rtt c-uncfg">' + P.t("unbound") + "</span>"; if (p.state === "off") return '<span class="rtt c-crit">' + P.t("offline") + "</span>"; return '<span class="rtt ' + (p.state === "warn" || p.state === "crit" ? "c-" + c : p.state === "unk" ? "c-unk" : "") + '" data-reading>' + P.fmtMs(p.rtt) + '<small class="u"> ms</small></span>'; }
  function lossCell(p) { return '<span class="loss' + (p.loss >= 5 ? " c-warn" : "") + '">' + (p.loss == null ? "—" : p.loss.toFixed(0) + "%") + "</span>"; }
  function ipCell(p) { if (S.kiosk) return ""; return '<span class="ip">' + (p.ip || "—") + "</span>"; }
  function hit(p) { return S.kiosk ? "" : '<a class="hit" href="#diag" data-act="seat" data-team="' + p.team + '" data-seat="' + p.seat + '" aria-label="' + p.name + '"></a>'; }
  function pcls(p) { return p.state === "crit" || p.state === "off" ? " crit" : p.state === "warn" || p.state === "loss" ? " warn" : ""; }
  function chartSpec(ps, ymax, opt) {
    opt = opt || {};
    return { t: P.times(120, 5), unit: "ms", yMax: ymax, thr: [50, 100], ticks: [0, ymax / 2, ymax], xaxis: opt.xaxis, axes: opt.axes, lossTicks: !ps.some(function (p) { return p.state === "uncfg" || p.state === "unk"; }), fs: opt.fs, title: opt.title,
      series: ps.map(function (p, i) { return { label: "#" + p.seat + " " + p.name, color: opt.mono ? "#7FB2F0" : SERHEX[i], values: p.values }; }) };
  }
  function teamHead(tm, ps) {
    var st = teamState(ps), got = ps.filter(function (p) { return p.rtt != null; });
    var avg = got.length ? got.reduce(function (a, p) { return a + p.rtt; }, 0) / got.length : null;
    return '<header><h3>TEAM ' + String(tm).padStart(2, "0") + "</h3>" + (st === "ok" ? '<span class="st c-ok">✓</span>' : '<span class="st c-' + P.stateCls[st] + '">' + P.stateGlyph[st] + " " + (st === "crit" ? L("异常", "Fault") : st === "warn" ? L("需关注", "Attention") : P.t("st_unk")) + "</span>") + '<span class="tsum">' + L("均值 ", "avg ") + P.fmtMs(avg) + " ms</span></header>";
  }

  function stats(p) {
    var v = p.values.filter(function (x) { return x != null; }); if (!v.length) return '<span class="pst muted">—</span>';
    var s2 = v.slice().sort(function (a, b) { return a - b; }), avg = v.reduce(function (a, b) { return a + b; }, 0) / v.length;
    return '<span class="pst">' + L("10 分钟 ", "10 min ") + L("均值 ", "avg ") + "<b>" + P.fmtMs(avg) + "</b> · P95 <b>" + P.fmtMs(s2[Math.floor(s2.length * 0.95)]) + "</b> · " + L("最大 ", "max ") + "<b>" + P.fmtMs(s2[s2.length - 1]) + "</b></span>";
  }
  function events(ps) {
    var ev = [];
    ps.forEach(function (p) {
      var run = -1;
      p.values.forEach(function (v, i) {
        var bad = v == null || v >= 50;
        if (bad && run < 0) run = i;
        if ((!bad || i === p.values.length - 1) && run >= 0) { var j = bad ? i : i - 1, seg = p.values.slice(run, j + 1), mx = Math.max.apply(null, seg.map(function (x) { return x == null ? 0 : x; })), lost = seg.filter(function (x) { return x == null; }).length; ev.push({ p: p, at: P.times(120, 5)[run], dur: (j - run + 1) * 5, mx: mx, lost: lost }); run = -1; }
      });
    });
    ev.sort(function (a, b) { return b.at - a.at; });
    var body = ev.length ? ev.slice(0, 3).map(function (e) { return '<span class="evi"><span class="muted">' + P.fmtClock(e.at).slice(0, 5) + "</span> #" + e.p.seat + " " + P.esc(e.p.name) + " · " + (e.lost === e.dur / 5 ? '<span class="c-crit">' + L("丢包 ", "lost ") + e.dur + "s</span>" : '<span class="c-warn">' + (e.mx ? P.fmtMs(e.mx) + " ms" : "") + (e.lost ? " · " + L("丢 ", "lost ") + e.lost : "") + "</span> " + e.dur + "s") + "</span>"; }).join("") + (ev.length > 3 ? '<span class="muted">+' + (ev.length - 3) + "</span>" : "")
      : '<span class="muted">' + L("最近 10 分钟无延迟或丢包事件", "No latency or loss events in the last 10 min") + "</span>";
    return '<div class="tev"><span class="tev-h">' + L("最近事件", "Recent events") + "</span>" + body + "</div>";
  }
  function tstat(ps) {
    var v = []; ps.forEach(function (p) { p.values.forEach(function (x) { if (x != null) v.push(x); }); });
    var ev = 0; ps.forEach(function (p) { p.values.forEach(function (x, i) { if ((x == null || x >= 50) && (i === 0 || !(p.values[i - 1] == null || p.values[i - 1] >= 50))) ev++; }); });
    if (ps.every(function (p) { return p.state === "uncfg"; }) || !v.length) return "";
    v.sort(function (a, b) { return a - b; });
    return '<div class="tstat">P95 <b>' + P.fmtMs(v[Math.floor(v.length * .95)]) + "</b> · " + L("最大 ", "max ") + "<b>" + P.fmtMs(v[v.length - 1]) + "</b> · " + L("事件 ", "events ") + "<b" + (ev ? ' class="c-warn"' : "") + ">" + ev + "</b></div>";
  }
  /* ---- 5v5 ---- */
  function m5(data, ymax) {
    var B = S.v.event === "B";
    return '<div class="stage m5 ' + (B ? "m5b" : "m5a") + '">' + [1, 2].map(function (tm) {
      var ps = data[tm];
      var rows = ps.map(function (p) {
        if (!B) return '<div class="player' + pcls(p) + '"' + seatAttrs(p) + ">" + hit(p) +
          '<div class="prow"><span class="seatno">' + p.seat + '</span><span class="pname">' + P.esc(p.name) + "</span>" + rttCell(p) + lossCell(p) + P.stPill(p.state, true) + ipCell(p) + '<span></span>' + stats(p) + "</div>" +
          P.chart(chartSpec([p], ymax, { mono: true, xaxis: p.seat === ps.length, title: p.name }), "", "") + "</div>";
        return '<div class="player' + pcls(p) + '"' + seatAttrs(p) + ">" + hit(p) +
          '<div class="pread"><span class="seatno muted">' + p.seat + '</span><span class="pname">' + P.esc(p.name) + "</span>" + P.stPill(p.state, true) + rttCell(p) + lossCell(p) + ipCell(p) + "</div>" +
          P.chart(chartSpec([p], ymax, { mono: true, xaxis: false, title: p.name }), "", "height:100%") + "</div>";
      }).join("");
      return '<section class="team ' + teamState(ps) + '">' + teamHead(tm, ps) + '<div class="pl">' + rows + "</div>" + (B ? "" : events(ps)) + "</section>";
    }).join("") + "</div>";
  }
  /* ---- 6 teams × 3 ---- */
  function t6(data, ymax) {
    var B = S.v.event === "B";
    return '<div class="stage t6" style="grid-template-rows:repeat(2,minmax(0,1fr))">' + LAYOUTS["tournament-6"].rows.map(function (r) {
      return '<div class="stage-row" style="grid-template-columns:repeat(3,minmax(0,1fr))">' + r.map(function (tm) {
        var ps = data[tm];
        var rows = ps.map(function (p, i) {
          if (!B) return '<div class="player t6p' + pcls(p) + '"' + seatAttrs(p) + ">" + hit(p) +
            '<div class="prow"><span class="seatno">' + p.seat + '</span><span class="pname">' + P.esc(p.name) + "</span>" + rttCell(p) + lossCell(p) + P.stPill(p.state, true) + ipCell(p) + "<span></span>" + "</div>" +
            P.chart(chartSpec([p], ymax, { mono: true, xaxis: false, title: p.name }), "t6c", "") + "</div>";
          return '<div class="player' + pcls(p) + '"' + seatAttrs(p) + ">" + hit(p) + '<div class="prow"><span class="seat-sw" style="background:' + SER[i] + '"></span><span class="pname">' + P.esc(p.name) + "</span>" + rttCell(p) + lossCell(p) + P.stPill(p.state, true) + ipCell(p) + "<span></span></div></div>";
        }).join("");
        var chart = B ? '<div class="tchart" style="flex:1">' + P.chart(chartSpec(ps, ymax, { title: "TEAM " + tm }), "", "height:100%") + "</div>" : "";
        return '<section class="team ' + teamState(ps) + '">' + teamHead(tm, ps) + '<div class="rows ' + (B ? "t6m" : "t6rows") + '">' + rows + "</div>" + chart + "</section>";
      }).join("") + "</div>";
    }).join("") + "</div>";
  }
  /* ---- 64 players (16 × 4) ---- */
  function t64(data, ymax, id) {
    var B = S.v.event === "B", rows = LAYOUTS[id].rows;
    return '<div class="stage t64" style="grid-template-rows:repeat(' + rows.length + ',minmax(0,1fr))">' + rows.map(function (r) {
      return '<div class="stage-row" style="grid-template-columns:repeat(' + r.length + ',minmax(0,1fr))">' + r.map(function (tm) {
        var ps = data[tm];
        var rws = ps.map(function (p, i) {
          var sw = '<span class="seat-sw" style="background:' + (B ? "#7FB2F0" : SER[i]) + '"></span>';
          var line = '<div class="prow2">' + sw + '<span class="pname">' + P.esc(p.name) + "</span>" + rttCell(p) + lossCell(p) + "</div>" + (S.kiosk ? "" : '<div class="ipl"><span class="ip">' + (p.ip || "—") + "</span>" + P.stPill(p.state, true) + "</div>");
          if (B) return '<div class="player' + pcls(p) + '"' + seatAttrs(p) + ">" + hit(p) + line + P.chart(chartSpec([p], ymax, { mono: true, axes: false, title: p.name }), "spark", "") + "</div>";
          return '<div class="player' + pcls(p) + '"' + seatAttrs(p) + ">" + hit(p) + line + "</div>";
        }).join("");
        var chart = B ? "" : '<div class="tchart">' + P.chart(chartSpec(ps, ymax, { xaxis: false, title: "TEAM " + tm }), "", "height:100%") + "</div>";
        return '<section class="team ' + teamState(ps) + '">' + teamHead(tm, ps) + '<div class="rows' + (B ? " t64m" : "") + '">' + rws + "</div>" + chart + (B ? "" : tstat(ps)) + "</section>";
      }).join("") + "</div>";
    }).join("") + "</div>";
  }

  function precheck(data, lay) {
    var all = [], probs = [];
    Object.keys(data).forEach(function (tm) { data[tm].forEach(function (p) { all.push(p); }); });
    var rs = ["r_link", "r_addr", "r_ping"], as = ["a_link", "a_addr", "a_ping"];
    var bad = S.scenario === "normal" ? [] : all.filter(function (p, i) { return i % 7 === 3; }).slice(0, 5);
    bad.forEach(function (p, i) { probs.push({ p: p, r: i % 3 }); });
    var ok = all.length - bad.length;
    var seats = lay.rows.map(function (r) {
      return '<div style="display:grid;grid-template-columns:repeat(' + r.length + ',minmax(0,1fr));gap:6px">' + r.map(function (tm) {
        return '<div class="card" style="padding:4px 6px"><div class="small" style="font-weight:600">TEAM ' + String(tm).padStart(2, "0") + '</div><div style="display:flex;gap:3px;flex-wrap:wrap">' + data[tm].map(function (p) { var b = bad.indexOf(p) >= 0; return '<span class="pill ' + (b ? "crit" : "ok") + '" title="' + p.name + '">' + (b ? "×" : "✓") + " " + p.seat + "</span>"; }).join("") + "</div></div>";
      }).join("") + "</div>";
    }).join("");
    return '<div style="display:grid;gap:10px;overflow:auto;flex:1;min-height:0">' +
      '<div class="banner ' + (bad.length ? "warn" : "info") + '" style="font-size:1em"><b>' + P.t("connected", { n: ok, t: all.length }) + "</b> · " + (bad.length ? P.t("not_ready", { n: bad.length }) : P.t("ready")) + "</div>" +
      '<div style="display:grid;gap:6px">' + seats + "</div>" +
      (probs.length ? '<div class="card"><table class="tbl"><thead><tr><th>' + P.t("pre_seat") + "</th><th>" + P.t("pre_reason") + "</th><th>" + P.t("pre_port") + "</th><th>" + P.t("pre_action") + "</th></tr></thead><tbody>" +
        probs.map(function (x) { return "<tr class=\"bad\"><td>TEAM " + String(x.p.team).padStart(2, "0") + " · " + x.p.seat + '</td><td class="c-crit">' + P.t(rs[x.r]) + '</td><td class="mono">STAGE-SW-' + (x.p.team > 8 ? 2 : 1) + " Gi1/0/" + (x.p.team * 4 + x.p.seat) + ' <span class="muted">(team ' + x.p.team + "-" + x.p.seat + ')</span></td><td class="t2">' + P.t(as[x.r]) + "</td></tr>"; }).join("") + "</tbody></table></div>" : "") + "</div>";
  }

  P.pages.event = function () {
    var w = P.wsObj(), id = S.layout, lay = LAYOUTS[id] || LAYOUTS["match-5v5"];
    var teams = []; lay.rows.forEach(function (r) { teams = teams.concat(r); });
    var data = P.players(teams, lay.size, S.scenario);
    var all = []; teams.forEach(function (tm) { all = all.concat(data[tm]); });
    var ymax = yMaxFor(all);
    var bad = all.filter(function (p) { return p.state === "crit" || p.state === "off"; }).length, warn = all.filter(function (p) { return p.state === "warn" || p.state === "loss"; }).length;
    var okN = all.filter(function (p) { return p.state === "ok"; }).length;
    var src = S.scenario === "src";
    var infraBad = S.scenario === "anom";
    var head = '<div class="ev-head"><h1>' + P.esc(L(w.zh, w.en)) + ' <span class="muted" style="font-weight:400">· ' + P.layoutName(id) + "</span></h1>" +
      '<div class="badges">' +
      '<span class="hb" data-key="badge">' + P.t("infra_h") + " " + (src ? '<b class="c-unk">? ' + P.t("st_unk") + "</b>" : infraBad ? '<b class="c-crit">× 1</b><span class="muted">/ 24</span>' : '<b class="c-ok">✓ 24/24</b>') + "</span>" +
      '<span class="hb" data-key="badge">' + P.t("player_h") + " " + (src ? '<b class="c-unk">? ' + all.length + "</b>" : '<b class="c-ok">✓ ' + okN + "</b>" + (warn ? ' <b class="c-warn">▲ ' + warn + "</b>" : "") + (bad ? ' <b class="c-crit">× ' + bad + "</b>" : "")) + '<span class="muted">/ ' + all.length + "</span></span>" +
      (src ? '<span class="hb" style="border-color:rgba(139,92,246,.6)"><b class="c-stale">◷ ' + P.t("src_down") + '</b><span class="muted">' + P.t("src_note") + "</span></span>" : "") +
      "</div>" + '<span class="sp"></span>' +
      (S.kiosk ? '<span class="tag">Kiosk · ' + L("只读", "read-only") + "</span>" : P.seg("mode", [["live", P.t("mode_live")], ["pre", P.t("mode_pre")]], S.mode)) +
      '<span class="clock">' + P.fmtClock(P.NOW) + "</span>" +
      (S.kiosk ? "" : '<button class="btn sm" data-set="screen" data-val="' + (!S.screen) + '">' + (S.screen ? "⤡ " + P.t("exit_fs") : "⤢ " + P.t("fullscreen")) + "</button>") + "</div>";
    var body = S.mode === "pre" && !S.kiosk ? precheck(data, lay) : (id === "match-5v5" ? m5(data, ymax) : id === "tournament-6" ? t6(data, ymax) : t64(data, ymax, id));
    var foot = '<div class="ev-foot"><span>' + P.t("trend_note", { max: ymax }) + "</span>" + (S.kiosk ? "<span>" + P.t("ip_hidden") + "</span>" : "") + "</div>";
    return '<main class="ev" data-layout="' + id + '" data-variant="' + S.v.event + '">' + head + ispStrip() + body + foot + "</main>";
  };
  P.pbarExtra.event = function () {
    return "<label>" + P.t("layout") + ' <select class="sel" data-chg="layout">' + Object.keys(LAYOUTS).map(function (k) { return '<option value="' + k + '"' + (S.layout === k ? " selected" : "") + ">" + k + "</option>"; }).join("") + "</select></label>" +
      "<label>" + P.t("isp_n") + " " + P.seg("isp", [[1, "1"], [2, "2"], [3, "3"], [4, "4"]], S.isp) + "</label>" +
      "<label>" + L("坐标", "Y scale") + " " + P.seg("ymode", [["shared", L("统一自适应", "Shared")], ["fixed", L("固定 0–100", "Fixed 0–100")]], S.ymode || "shared") + "</label>" +
      "<label>" + P.seg("kiosk", [[false, L("运维", "Operator")], [true, P.t("kiosk")]], S.kiosk) + "</label>" +
      '<span class="note">' + P.t("layout_note") + "</span>";
  };
  P.acts.layout = function (el) { S.layout = el.value; P.render(); };
  P.acts.seat = function (a, e) { e.preventDefault(); S.diagSel = { team: +a.dataset.team, seat: +a.dataset.seat }; S.diagTab = "lat"; S.screen = false; location.hash = "diag"; };
  P.after.event = function () { if (S.kiosk && !S.screen) { } };
})();
