/* Topology: role tiers place nodes; only discovered links (LLDP/CDP evidence) are drawn. */
"use strict";
(function () {
  var S = P.S, L = P.L;
  var TIERS = [["isp", "ISP", "ISP"], ["fw", "防火墙", "Firewall"], ["core", "核心", "Core"], ["dist", "汇聚", "Distribution"], ["acc", "接入（舞台 / 选手 / 制作）", "Access (stage / player / production)"]];
  function model() {
    var an = S.scenario === "anom";
    var N = [
      ["ISP-A", "isp", "ISP"], ["ISP-B", "isp", "ISP"],
      ["FW-A", "fw", "FortiGate 600F · " + L("主", "master")], ["FW-B", "fw", "FortiGate 600F · " + L("备", "backup")],
      ["CORE-SW-1", "core", "C9500-24Y4C"], ["CORE-SW-2", "core", "C9500-24Y4C"],
      ["DIST-SW-1", "dist", "C9300-48P"], ["DIST-SW-2", "dist", "C9300-48P"],
      ["STAGE-SW-1", "acc", "C9300-48T"], ["STAGE-SW-2", "acc", "C9300-48T"], ["PLAYER-SW-1", "acc", "WS-C3850-48T"], ["PLAYER-SW-2", "acc", "WS-C3850-48T"], ["PLAYER-SW-3", "acc", "WS-C3850-48T"], ["PROD-SW-1", "acc", "C9300-24T"],
      ["OB-SW-1", "none", "C9200L-24T"], ["MGMT-SW-1", "none", "C9200L-24T"]
    ].map(function (a) { return { id: a[0], tier: a[1], model: a[2], st: an && a[0] === "CORE-SW-2" ? "crit" : an && a[0] === "PLAYER-SW-3" ? "warn" : "ok", ip: "10.0." + (a[0].length) + "." + (a[0].charCodeAt(a[0].length - 1) % 50 + 2) }; });
    // links: [a, aPort, b, bPort, n(parallel), speed]
    var E = [
      ["ISP-A", "—", "FW-A", "port1", 1, "2G"], ["ISP-B", "—", "FW-A", "port2", 1, "1G"],
      ["FW-A", "port9", "CORE-SW-1", "Te1/1/1", 1, "10G"], ["FW-B", "port9", "CORE-SW-2", "Te1/1/1", 1, "10G"], ["FW-A", "ha1", "FW-B", "ha1", 2, "HA"],
      ["CORE-SW-1", "Hu1/0/49", "CORE-SW-2", "Hu1/0/49", 2, "100G"],
      ["CORE-SW-1", "Te1/0/1", "DIST-SW-1", "Te1/1/1", 1, "10G"], ["CORE-SW-2", "Te1/0/1", "DIST-SW-2", "Te1/1/1", 1, "10G"], ["CORE-SW-1", "Te1/0/2", "DIST-SW-2", "Te1/1/2", 1, "10G"], ["CORE-SW-2", "Te1/0/2", "DIST-SW-1", "Te1/1/2", 1, "10G"],
      ["DIST-SW-1", "Te1/1/3", "STAGE-SW-1", "Te1/1/1", 2, "10G"], ["DIST-SW-1", "Te1/1/4", "STAGE-SW-2", "Te1/1/1", 1, "10G"],
      ["DIST-SW-2", "Gi1/0/48", "PLAYER-SW-1", "Gi1/0/48", 1, "1G"], ["DIST-SW-2", "Gi1/0/47", "PLAYER-SW-2", "Gi1/0/48", 1, "1G"], ["DIST-SW-2", "Gi1/0/46", "PLAYER-SW-3", "Gi1/0/48", 1, "1G"],
      ["CORE-SW-1", "Te1/0/10", "PROD-SW-1", "Te1/1/1", 1, "10G"]
    ].map(function (e, i) { return { id: "e" + i, a: e[0], ap: e[1], b: e[2], bp: e[3], n: e[4], sp: e[5], st: an && (e[0] === "CORE-SW-2" || e[2] === "CORE-SW-2") ? "crit" : "ok" }; });
    return { N: N, E: E };
  }
  function layout(m, W, H, horiz) {
    var pos = {}, tiers = TIERS.map(function (t) { return m.N.filter(function (n) { return n.tier === t[0]; }); });
    var nt = tiers.length, rank = {};
    tiers.forEach(function (list, ti) {
      if (ti > 0) list.sort(function (p, q) { return bary(p) - bary(q); });
      list.forEach(function (n, i) { rank[n.id] = (i + 0.5) / list.length; });
      function bary(n) { var xs = []; m.E.forEach(function (e) { if (e.a === n.id && rank[e.b] != null && e.b !== n.id) xs.push(rank[e.b]); if (e.b === n.id && rank[e.a] != null) xs.push(rank[e.a]); }); return xs.length ? xs.reduce(function (a, b) { return a + b; }, 0) / xs.length : 0.5; }
    });
    tiers.forEach(function (list, ti) {
      list.forEach(function (n, i) {
        var a = (ti + 0.5) / nt, b = (i + 0.5) / list.length;
        pos[n.id] = horiz ? { x: 70 + a * (W - 140), y: 30 + b * (H - 90) } : { x: 40 + b * (W - 80), y: 34 + a * (H - 110) };
      });
    });
    return pos;
  }
  P.pages.topo = function () {
    return '<main data-page="topo" data-variant="' + S.v.topo + '"><div class="ph"><h1>' + P.L("网络拓扑", "Topology") + '</h1><span class="sub">' + L("角色分层仅决定位置；连线只来自 LLDP/CDP 链路证据", "Roles only place nodes; links come only from LLDP/CDP evidence") + '</span><span class="sp"></span><input class="in" style="width:220px" placeholder="' + P.t("search") + '" data-inp="tsearch" value="' + P.esc(S.tq || "") + '" aria-label="' + P.t("search") + '"></div>' +
      '<div class="topo" style="--iw:' + (S.tsel ? "400px" : "0px") + '"><div class="cv" id="cv"><div class="tools"><button class="btn sm" data-act="tz" data-z="1.2">＋</button><button class="btn sm" data-act="tz" data-z="0.83">－</button><button class="btn sm" data-act="tz" data-z="0">' + P.t("fit") + '</button><span class="tag" style="align-self:center">' + L("端口标签：选中或放大时显示", "Port labels: on select or zoom") + "</span></div>" +
      '<svg id="tsvg" role="img" aria-label="topology"></svg><div class="tray" data-key="tray"><b>' + P.t("nolink") + '</b> <span class="muted">' + P.t("nolink_note") + "</span>" + model().N.filter(function (n) { return n.tier === "none"; }).map(function (n) { return '<button class="btn sm" data-act="tnode" data-id="' + n.id + '"><span class="dot ok"></span>' + n.id + "</button>"; }).join("") + "</div></div>" +
      '<div class="insp" id="insp">' + inspector() + "</div></div></main>";
  };
  function ifaces(id) {
    var m = model(), out = [];
    m.E.forEach(function (e) { if (e.a === id && e.ap !== "—") out.push({ p: e.ap, peer: e.b + " " + e.bp, sp: e.sp, st: e.st, n: e.n, e: e.id }); if (e.b === id) out.push({ p: e.bp, peer: e.a + " " + e.ap, sp: e.sp, st: e.st, n: e.n, e: e.id }); });
    ["Gi1/0/2", "Gi1/0/10", "Gi1/0/1", "Gi1/0/24", "Te1/1/4"].forEach(function (p, i) { if (!out.some(function (o) { return o.p === p; })) out.push({ p: p, peer: "", sp: i < 4 ? "1G" : "10G", st: i === 3 ? "unk" : "ok", desc: i === 0 ? "team 3-2" : i === 2 ? "team 3-1" : "" }); });
    return out.sort(function (a, b) { return P.natCmp(a.p, b.p); });
  }
  function inspector() {
    if (!S.tsel) return "";
    var m = model();
    if (S.tsel.indexOf("e") === 0 && S.tsel.length < 4) {
      var e = m.E.filter(function (x) { return x.id === S.tsel; })[0]; if (!e) return "";
      return '<div style="padding:12px"><div style="display:flex;gap:8px;align-items:center"><b>' + L("链路", "Link") + '</b><span class="sp"></span><button class="btn sm ghost" data-act="tclose">✕</button></div><dl class="kv" style="margin-top:8px"><dt>A</dt><dd class="mono">' + e.a + " " + e.ap + '</dd><dt>B</dt><dd class="mono">' + e.b + " " + e.bp + "</dd><dt>" + P.t("speed") + "</dt><dd>" + e.sp + (e.n > 1 ? " × " + e.n + " (Port-channel)" : "") + "</dd><dt>" + P.t("status") + "</dt><dd>" + P.pill(e.st) + "</dd><dt>" + P.t("evidence") + "</dt><dd>LLDP · " + L("双向一致", "both ends agree") + " · " + P.ago(42) + "</dd></dl></div>";
    }
    var n = m.N.filter(function (x) { return x.id === S.tsel; })[0]; if (!n) return "";
    var ifs = ifaces(n.id);
    return '<div style="padding:12px;display:grid;gap:10px"><div style="display:flex;gap:8px;align-items:center"><span class="dot ' + P.stateCls[n.st] + '"></span><b>' + n.id + '</b><span class="sp"></span><button class="btn sm ghost" data-act="tclose">✕</button></div>' +
      '<dl class="kv"><dt>' + L("型号", "Model") + "</dt><dd>" + n.model + "</dd><dt>" + L("地址", "Address") + '</dt><dd class="mono">' + n.ip + "</dd><dt>" + P.t("status") + "</dt><dd>" + P.pill(n.st) + "</dd><dt>" + L("角色", "Role") + "</dt><dd>" + (TIERS.filter(function (t) { return t[0] === n.tier; }).map(function (t) { return L(t[1], t[2]); })[0] || L("未分层", "Untiered")) + "</dd><dt>" + L("运行时长", "Uptime") + "</dt><dd>41d 3h</dd><dt>" + L("身份", "Identity") + "</dt><dd>" + L("已确认 · 序列号 FOC2631X0AB", "Confirmed · S/N FOC2631X0AB") + "</dd></dl>" +
      "<div><b class=\"small\">" + P.t("ifaces") + ' <span class="muted" style="font-weight:400">' + L("自然排序", "natural order") + '</span></b><table class="tbl dense" style="margin-top:4px"><thead><tr><th>' + L("端口", "Port") + "</th><th>" + P.t("peer") + " / " + P.t("desc") + "</th><th>" + P.t("speed") + "</th><th>" + P.t("status") + "</th></tr></thead><tbody>" +
      ifs.map(function (f) { return '<tr data-act="tport" data-p="' + f.p + '" style="cursor:pointer"><td class="mono">' + f.p + '</td><td class="trunc">' + (f.peer ? '<span class="mono">' + f.peer + "</span>" : '<span class="muted">' + (f.desc || "—") + "</span>") + "</td><td>" + f.sp + (f.n > 1 ? "×" + f.n : "") + "</td><td>" + (f.st === "ok" ? '<span class="c-ok">✓ up</span>' : f.st === "crit" ? '<span class="c-crit">× down</span>' : '<span class="c-unk">? ' + P.t("st_unk") + "</span>") + "</td></tr>"; }).join("") + "</tbody></table></div>" +
      (S.tport ? '<div class="card"><h2 class="small">' + L("端口 ", "Port ") + '<span class="mono">' + S.tport + "</span></h2><div class=\"cb\">" + P.chart({ t: P.times(120, 30), unit: "Mbps", title: S.tport, fmtV: function (v) { return v.toFixed(0) + " Mbps"; }, series: [{ label: "RX", color: "#5AA9F8", values: P.series(77, 120, 300, 60), area: true }, { label: "TX", color: "#E4DFCB", values: P.series(78, 120, 120, 30) }] }, "", "height:120px") + '<dl class="kv" style="margin-top:6px"><dt>' + P.t("errors") + "</dt><dd>0</dd><dt>" + L("丢弃", "Discards") + "</dt><dd>12</dd><dt>" + L("样本", "Sample") + "</dt><dd>" + P.ago(18) + "</dd></dl></div></div>" : "") + "</div>";
  }
  function draw() {
    var svg = document.getElementById("tsvg"); if (!svg) return;
    var W = svg.clientWidth, H = svg.clientHeight, m = model(), horiz = S.v.topo === "B", pos = layout(m, W, H, horiz);
    var q = (S.tq || "").toLowerCase(), z = S.tz || 1, showPorts = z >= 1.15 || !!S.tsel;
    var o = '<g id="tg" transform="' + (S.tt || "") + '">';
    TIERS.forEach(function (t, i) { var a = (i + 0.5) / TIERS.length; o += horiz ? '<text class="layer-l" x="' + (70 + a * (W - 140)) + '" y="14" text-anchor="middle">' + L(t[1], t[2]) + "</text>" : '<text class="layer-l" x="8" y="' + (34 + a * (H - 110) - 24) + '">' + L(t[1], t[2]) + "</text>"; });
    m.E.forEach(function (e) {
      var A = pos[e.a], B = pos[e.b]; if (!A || !B) return;
      var sel = S.tsel === e.id || S.tsel === e.a || S.tsel === e.b;
      for (var k = 0; k < e.n; k++) {
        var off = (k - (e.n - 1) / 2) * 5, dx = B.x - A.x, dy = B.y - A.y, len = Math.hypot(dx, dy) || 1, nx = -dy / len * off, ny = dx / len * off;
        o += '<path class="edge ' + (e.st === "crit" ? "crit " : "") + (S.tsel === e.id ? "sel" : "") + '" d="M' + (A.x + nx) + " " + (A.y + ny) + "L" + (B.x + nx) + " " + (B.y + ny) + '" data-act="tedge" data-id="' + e.id + '" style="cursor:pointer;stroke-width:' + (S.tsel === e.id ? 2.5 : 1.5) + '"/>';
      }
      o += '<path d="M' + A.x + " " + A.y + "L" + B.x + " " + B.y + '" stroke="transparent" stroke-width="10" data-act="tedge" data-id="' + e.id + '" style="cursor:pointer"/>';
      if (showPorts && (sel || z >= 1.15)) {
        var t1 = 0.22, t2 = 0.78;
        if (e.ap !== "—") o += '<text class="plabel" x="' + (A.x + (B.x - A.x) * t1 + 4) + '" y="' + (A.y + (B.y - A.y) * t1) + '">' + e.ap + "</text>";
        o += '<text class="plabel" x="' + (A.x + (B.x - A.x) * t2 + 4) + '" y="' + (A.y + (B.y - A.y) * t2) + '">' + e.bp + "</text>";
        if (e.n > 1) o += '<text class="plabel" x="' + ((A.x + B.x) / 2 + 6) + '" y="' + ((A.y + B.y) / 2 - 4) + '">' + e.sp + "×" + e.n + "</text>";
      }
    });
    var ICON = { isp: "☁", fw: "⛨", core: "◆", dist: "◇", acc: "▭" };
    m.N.filter(function (n) { return n.tier !== "none"; }).forEach(function (n) {
      var p = pos[n.id], w = 118, h = 34, dim = q && n.id.toLowerCase().indexOf(q) < 0 && n.ip.indexOf(q) < 0;
      o += '<g class="node ' + (S.tsel === n.id ? "sel " : "") + (n.st === "crit" ? "crit " : "") + (dim ? "dim" : "") + '" transform="translate(' + (p.x - w / 2) + "," + (p.y - h / 2) + ')" data-act="tnode" data-id="' + n.id + '" style="cursor:pointer" data-key="node">' +
        '<rect width="' + w + '" height="' + h + '" rx="4"/><circle cx="10" cy="11" r="3.5" fill="' + (n.st === "ok" ? "#10B981" : n.st === "warn" ? "#F59E0B" : "#EF4444") + '"/><text x="18" y="15" style="font-weight:600">' + n.id + '</text><text class="sub" x="8" y="28">' + ICON[n.tier] + " " + n.model.split(" · ")[0] + "</text></g>";
    });
    svg.innerHTML = o + "</g>";
  }
  P.after.topo = draw;
  P.acts.tnode = function (a) { S.tsel = a.dataset.id; S.tport = null; P.render(); };
  P.acts.tedge = function (a) { S.tsel = a.dataset.id; S.tport = null; P.render(); };
  P.acts.tport = function (a) { S.tport = a.dataset.p; P.render(); };
  P.acts.tclose = function () { S.tsel = null; S.tport = null; P.render(); };
  P.acts.tz = function (a) {
    var z = +a.dataset.z; S.tz = z === 0 ? 1 : Math.max(.5, Math.min(3, (S.tz || 1) * z));
    var svg = document.getElementById("tsvg"), W = svg.clientWidth, H = svg.clientHeight;
    S.tt = z === 0 ? "" : "translate(" + (W / 2 * (1 - S.tz)) + "," + (H / 2 * (1 - S.tz)) + ") scale(" + S.tz + ")"; draw();
  };
  P.acts.tsearch = function (el) { S.tq = el.value; var hit = model().N.filter(function (n) { return S.tq && (n.id.toLowerCase().indexOf(S.tq.toLowerCase()) >= 0 || n.ip.indexOf(S.tq) >= 0); }); draw(); if (hit.length === 1 && hit[0].tier === "none") P.toast(hit[0].id + ": " + P.t("nolink")); };
})();
