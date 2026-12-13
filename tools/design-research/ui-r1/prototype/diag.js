/* Diagnostics workbench. Only existing tools are designed; Ping/Traceroute are listed as later candidates. */
"use strict";
(function () {
  var S = P.S, L = P.L;
  var TABS = [["lat", "d_lat"], ["dhcp", "d_dhcp"], ["iperf", "d_iperf"], ["alert", "d_alert"], ["rec", "d_rec"]];
  var SW = [{ id: "STAGE-CORE", m: "C9300-48P", ip: "10.0.0.11", proto: "SSH", key: "SHA256:q2V…7mXc", trusted: true }, { id: "PLAYER-DIST", m: "WS-C3850-48T", ip: "10.0.0.21", proto: "Telnet", trusted: null }];
  function pools() {
    var an = S.scenario === "anom";
    return [["PLAYER", "10.20.0.0/22", 1016, an ? 931 : 642, 12], ["STAGE", "10.30.0.0/24", 250, 71, 8], ["PROD", "10.40.0.0/24", 250, 118, 4], ["PRESS", "10.50.0.0/24", 250, an ? 244 : 96, 2], ["GUEST", "10.60.0.0/23", 506, 211, 0]]
      .map(function (p) { return { n: p[0], net: p[1], tot: p[2], used: p[3], exc: p[4], conf: an && p[0] === "PLAYER" ? 2 : 0 }; });
  }
  function leases() {
    var r = P.rng(5), out = [], an = S.scenario === "anom";
    for (var i = 0; i < 40; i++) {
      var pool = i < 24 ? "PLAYER" : i < 32 ? "STAGE" : "PROD", ip = (pool === "PLAYER" ? "10.20.0." : pool === "STAGE" ? "10.30.0." : "10.40.0.") + (20 + i);
      var mac = ["00", "1a", "2b", "3c", "4d", "5e"].map(function (x, k) { return ((r() * 255) | 0).toString(16).padStart(2, "0"); }).join(":");
      var arp = r() < 0.9 ? "match" : "none";
      if (an && i === 5) arp = "conflict";
      if (an && i === 9) arp = "conflict";
      out.push({ ip: ip, mac: mac, pool: pool, exp: Math.floor(r() * 23) + "h " + Math.floor(r() * 59) + "m", arp: arp, port: pool === "PLAYER" ? "Gi1/0/" + (i + 1) : "Gi2/0/" + (i - 20) });
    }
    return out;
  }
  function cooldown() { if (!S.dhcpAt) return 0; return Math.max(0, 30 - Math.floor((Date.now() - S.dhcpAt) / 1000)); }
  function dhcp() {
    var sw = SW[S.dhcpSw || 0], ps = pools(), cd = cooldown(), q = (S.dq || "").toLowerCase(), fp = S.dpool || "";
    var ls = leases().filter(function (l) { return (!fp || l.pool === fp) && (!q || l.ip.indexOf(q) >= 0 || l.mac.indexOf(q) >= 0 || l.port.toLowerCase().indexOf(q) >= 0) && (!S.dconf || l.arp === "conflict"); });
    var tot = ps.reduce(function (a, p) { return a + p.tot; }, 0), used = ps.reduce(function (a, p) { return a + p.used; }, 0), conf = ps.reduce(function (a, p) { return a + p.conf; }, 0);
    var swSel = '<div class="seg">' + SW.map(function (s, i) { return '<button data-set="dhcpSw" data-val="' + i + '" aria-pressed="' + ((S.dhcpSw || 0) === i) + '">' + s.id + ' <span class="muted xs">' + s.m + "</span></button>"; }).join("") + "</div>";
    var conn = sw.proto === "SSH" ? '<span class="pill ok">✓ SSH · ' + P.t("hostkey") + " " + P.t("trusted") + '</span> <span class="mono xs muted">' + sw.key + "</span>" : '<span class="pill warn">▲ Telnet · ' + L("明文传输", "cleartext") + '</span> <button class="btn sm" data-act="probeKey">' + L("改用 SSH 并探测公钥", "Switch to SSH and probe key") + "</button>";
    var status = '<div class="banner ' + (cd ? "info" : "info") + '" style="gap:12px"><span>' + P.t("last_upd") + " <b>" + P.fmtClock(P.NOW - 41).slice(0, 8) + "</b> (" + P.ago(41) + ")</span><span>" + L("查询结果：成功 · 5 个地址池 · 40 条租约 · ARP 已对照", "Result: OK · 5 pools · 40 leases · ARP cross-checked") + '</span><span class="sp"></span>' +
      (cd ? '<span class="pill info">◷ ' + P.t("cooldown", { s: cd }) + "</span><span class=\"xs\">" + P.t("kept") + "</span>" : "") +
      '<button class="btn sm pri" data-act="dq" ' + (cd ? "disabled" : "") + ">" + (cd ? P.t("cooldown", { s: cd }) : "↻ " + P.t("query")) + "</button></div>";
    return '<div class="grid">' +
      '<div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap">' + swSel + conn + '<span class="sp"></span><span class="xs muted">' + L("每台设备 30 秒内最多直连一次", "At most one device session per 30 s") + "</span></div>" + status +
      '<div class="grid" style="grid-template-columns:repeat(auto-fit,minmax(170px,1fr))">' + [[L("地址池", "Pools"), ps.length, ""], [L("已分配 / 总数", "Leased / total"), used + " / " + tot, ""], [L("可用", "Available"), tot - used, ""], [L("整体使用率", "Utilisation"), (used / tot * 100).toFixed(1) + "%", used / tot > .8 ? "warn" : ""], [P.t("conflicts"), conf, conf ? "crit" : ""]].map(function (k) { return '<div class="card cb"><div class="xs muted">' + k[0] + '</div><div class="num" style="font-size:18px;font-weight:650"><span class="' + (k[2] ? "c-" + k[2] : "") + '">' + k[1] + "</span></div></div>"; }).join("") + "</div>" +
      '<section class="card"><h2>' + P.t("pools") + '<span class="meta">show ip dhcp pool · ' + L("已解析", "parsed") + "</span></h2><table class=\"tbl dense\"><thead><tr><th>" + L("地址池", "Pool") + "</th><th>" + L("子网", "Subnet") + '</th><th class="r">' + L("总数", "Total") + '</th><th class="r">' + L("已分配", "Leased") + '</th><th class="r">' + L("排除", "Excluded") + '</th><th class="r">' + L("可用", "Available") + '</th><th style="width:22%">' + P.t("util") + '</th><th class="r">' + P.t("conflicts") + "</th></tr></thead><tbody>" +
      ps.map(function (p) { var u = p.used / p.tot * 100; return '<tr class="' + (u > 90 ? "bad" : u > 80 ? "deg" : "") + '" data-act="dpool" data-p="' + p.n + '" style="cursor:pointer"><td><b>' + p.n + '</b></td><td class="mono">' + p.net + '</td><td class="r">' + p.tot + '</td><td class="r">' + p.used + '</td><td class="r">' + p.exc + '</td><td class="r">' + (p.tot - p.used - p.exc) + '</td><td><div style="display:flex;gap:6px;align-items:center"><div class="bar ' + (u > 90 ? "crit" : u > 80 ? "warn" : "") + '" style="flex:1"><i style="width:' + u + '%"></i></div><span class="num xs" style="width:3.2em;text-align:right">' + u.toFixed(0) + '%</span></div></td><td class="r ' + (p.conf ? "c-crit" : "") + '">' + p.conf + "</td></tr>"; }).join("") + "</tbody></table></section>" +
      '<section class="card"><h2>' + P.t("leases") + " · IP / MAC / " + P.t("arp") + '<span class="meta">' + ls.length + L(" 条", " rows") + "</span></h2>" +
      '<div class="cb" style="display:flex;gap:8px;flex-wrap:wrap;align-items:center"><input class="in" style="width:260px" placeholder="' + L("筛选 IP / MAC / 端口", "Filter IP / MAC / port") + '" data-inp="dqf" value="' + P.esc(S.dq || "") + '"><select class="in" style="width:140px" data-chg="dpoolSel"><option value="">' + L("全部地址池", "All pools") + "</option>" + ps.map(function (p) { return "<option" + (fp === p.n ? " selected" : "") + ">" + p.n + "</option>"; }).join("") + '</select><label class="small"><input type="checkbox" data-act="dconf"' + (S.dconf ? " checked" : "") + "> " + L("仅冲突", "Conflicts only") + '</label><span class="sp"></span><span class="tag dep">' + L("ARP 对照与交换机端口列需后端解析字段", "ARP match & switch port need new parsed fields") + "</span></div>" +
      '<div class="scroll" style="max-height:420px"><table class="tbl dense"><thead><tr><th>IP</th><th>MAC</th><th>' + L("地址池", "Pool") + "</th><th>" + L("剩余租期", "Lease left") + "</th><th>ARP</th><th>" + L("交换机端口", "Switch port") + "</th></tr></thead><tbody>" +
      ls.map(function (l) { return '<tr class="' + (l.arp === "conflict" ? "bad" : "") + '"><td class="mono">' + l.ip + '</td><td class="mono">' + l.mac + "</td><td>" + l.pool + "</td><td class=\"num\">" + l.exp + "</td><td>" + (l.arp === "match" ? '<span class="c-ok">✓ ' + L("一致", "match") + "</span>" : l.arp === "conflict" ? '<span class="c-crit">× ' + L("MAC 不一致", "MAC differs") + "</span>" : '<span class="muted">— ' + L("无 ARP", "no ARP") + "</span>") + '</td><td class="mono">' + l.port + "</td></tr>"; }).join("") + "</tbody></table></div></section>" +
      '<details class="card"><summary class="cb small" style="cursor:pointer">' + L("查看原始命令输出（只读，折叠）", "Raw command output (read-only, collapsed)") + '</summary><pre class="cb mono xs" style="margin:0;color:var(--t2)">Pool PLAYER :\n Utilization mark (high/low)    : 100 / 0\n Subnet size (first/next)       : 0 / 0\n Total addresses                : 1016\n Leased addresses               : ' + ps[0].used + "\n Excluded addresses             : 12\n ...</pre></details></div>";
  }
  /* Moved here from the 5v5 big screen (review rev2): window statistics and the per-seat event list. */
  function seatStats(p) {
    var v = p.values.filter(function (x) { return x != null; }).sort(function (a, b) { return a - b; });
    var lv = p.lossv.filter(function (x) { return x != null; }), miss = p.values.filter(function (x, i) { return x == null && p.lossv[i] == null; }).length;
    var loss = lv.length ? lv.reduce(function (a, b) { return a + b; }, 0) / lv.length * 100 : null;
    var k = function (t, val) { return "<span>" + t + " <b>" + val + "</b></span>"; };
    return '<div class="kstats">' + k(L("窗口", "Window"), (S.ewin || 15) + " min · " + (S.step || 2) + " s") + k(L("均值", "Avg"), v.length ? P.fmtMs(v.reduce(function (a, b) { return a + b; }, 0) / v.length) + " ms" : "—") + k("P95", v.length ? P.fmtMs(v[Math.floor(v.length * .95)]) + " ms" : "—") + k(L("最大", "Max"), v.length ? P.fmtMs(v[v.length - 1]) + " ms" : "—") + k(L("丢包", "Loss"), loss == null ? "—" : loss.toFixed(1) + "%") + k(L("缺样本", "Missing"), miss + " / " + p.values.length) + "</div>";
  }
  function seatEvents(p) {
    var step = S.step || 2, t = P.times(P.stepN(), step), ev = [], cur = null;
    p.values.forEach(function (v, i) {
      var l = p.lossv[i], kind = l != null && l > 0 ? "loss" : v != null && v >= P.LAT_BAD ? "lat" : v == null && l == null ? "miss" : null;
      if (cur && cur.kind === kind) { cur.n++; if (v != null) cur.mx = Math.max(cur.mx, v); return; }
      cur = kind ? { kind: kind, at: t[i], n: 1, mx: v || 0 } : null; if (cur) ev.push(cur);
    });
    ev = ev.filter(function (e) { return e.kind !== "lat" || e.n * step >= 10; }).reverse().slice(0, 8);
    var name = { loss: L("丢包", "Loss"), lat: L("高延迟 ≥ ", "High latency ≥ ") + P.LAT_BAD + " ms", miss: L("缺样本（不是丢包）", "Missing samples (not loss)") };
    return '<table class="tbl dense"><thead><tr><th>' + L("事件（按产品等级阈值，从趋势点计算 · 定义待后端统一）", "Events (product level thresholds, from trend points · definition pending backend)") + "</th><th>" + L("开始", "Start") + "</th><th>" + L("持续", "Duration") + '</th><th class="r">' + P.t("max") + "</th></tr></thead><tbody>" +
      (ev.length ? ev.map(function (e) { return '<tr class="' + (e.kind === "loss" ? "bad" : e.kind === "lat" ? "deg" : "") + '"><td>' + name[e.kind] + "</td><td>" + P.fmtClock(e.at) + "</td><td>" + e.n * step + ' s</td><td class="r">' + (e.mx ? P.fmtMs(e.mx) + " ms" : "—") + "</td></tr>"; }).join("") : '<tr><td colspan="4" class="muted">' + L("所选窗口内无事件", "No events in the window") + "</td></tr>") + "</tbody></table>";
  }
  function lat() {
    var sel = S.diagSel || { team: 2, seat: 3 }, p = P.players([sel.team], 5, S.scenario === "normal" ? "anom" : S.scenario)[sel.team][sel.seat - 1];
    return '<div class="grid" style="grid-template-columns:260px minmax(0,1fr);align-items:start"><section class="card"><h2>' + L("查询", "Query") + '</h2><div class="cb" style="display:grid;gap:10px"><label class="field"><span>' + L("队伍", "Team") + '</span><select class="in"><option>TEAM ' + String(sel.team).padStart(2, "0") + '</option></select></label><label class="field"><span>' + L("座位", "Seat") + '</span><select class="in"><option>' + sel.seat + " · " + p.name + '</option></select></label><label class="field"><span>' + L("时间范围", "Range") + '</span><select class="in"><option>' + L("最近 1 小时", "Last 1 h") + "</option><option>" + L("最近 6 小时", "Last 6 h") + "</option><option>" + L("本场比赛", "This match") + '</option></select></label><p class="xs muted" style="margin:0">' + L("从赛事监控点击座位直接进入本页并带入选择", "Clicking a seat in Event opens this page with the selection") + "</p></div></section>" +
      '<section class="card"><h2>TEAM ' + String(sel.team).padStart(2, "0") + " · #" + sel.seat + " " + P.esc(p.name) + ' <span class="mono xs muted">' + (p.ip || "") + '</span><span class="meta"><span class="tag" title="' + L("部分时间无法证明归属于本 Workspace，未读取（不是 0 值）", "Some periods cannot be attributed to this workspace and were not read (not zero)") + '">ⓘ ' + L("2 段未归属时间未读取", "2 unattributed periods skipped") + "</span></span></h2>" +
      '<div class="cb">' + seatStats(p) + P.chart({ t: P.times(P.stepN(), S.step || 2), unit: "ms", thr: [P.LAT_WARN, P.LAT_BAD], title: p.name, series: [{ label: p.name, color: "#7FB2F0", values: p.values, loss: p.lossv }] }, "", "height:240px") + "</div>" + seatEvents(p) +
      "</section></div>";
  }
  function iperf() {
    var done = S.iperfDone;
    return '<div class="grid" style="grid-template-columns:300px minmax(0,1fr);align-items:start"><section class="card"><h2>' + L("测速", "Test") + '</h2><div class="cb" style="display:grid;gap:10px"><label class="field"><span>' + L("服务器", "Server") + '</span><select class="in"><option>IPERF-1 (10.0.9.10)</option></select></label><label class="field"><span>' + L("方向", "Direction") + '</span><select class="in"><option>' + L("上行 + 下行", "Up + down") + '</option></select></label><label class="field"><span>' + L("时长", "Duration") + '</span><select class="in"><option>10 s</option><option>30 s</option></select></label><button class="btn pri" data-act="iperf">' + L("开始测速（模拟）", "Start (simulated)") + "</button></div></section>" +
      '<section class="card"><h2>' + L("结果", "Result") + '<span class="meta">' + (done ? L("已完成 · 15:29:40", "complete · 15:29:40") : L("尚无结果", "no result yet")) + "</span></h2>" + (done ? '<div class="cb">' + P.chart({ t: P.times(20, 1), unit: "Mbps", fmtV: function (v) { return v.toFixed(0) + " Mbps"; }, title: "iPerf3", series: [{ label: L("上行", "Up"), color: "#E4DFCB", values: P.series(41, 20, 880, 30) }, { label: L("下行", "Down"), color: "#5AA9F8", values: P.series(42, 20, 910, 25) }] }, "", "height:200px") + '<dl class="kv" style="margin-top:8px"><dt>' + L("上行均值", "Up avg") + "</dt><dd>879 Mbps · " + L("重传 3", "3 retransmits") + "</dd><dt>" + L("下行均值", "Down avg") + "</dt><dd>912 Mbps</dd></dl></div>" : '<div class="cb muted small">' + L("选择服务器后开始；同一时间只允许一个测速任务", "One test at a time") + "</div>") + "</section></div>";
  }
  function alerts() {
    var an = S.scenario === "anom";
    return '<div class="grid" style="grid-template-columns:minmax(0,1.5fr) minmax(0,1fr);align-items:start"><section class="card"><h2>' + L("活动告警", "Active alerts") + '</h2><table class="tbl dense"><thead><tr><th>' + L("对象", "Subject") + "</th><th>" + L("类别", "Category") + "</th><th>" + L("异常开始", "Since") + "</th><th>" + P.t("status") + "</th></tr></thead><tbody>" +
      (an ? '<tr class="bad"><td>CORE-SW-2</td><td>' + L("基础设施", "Infrastructure") + "</td><td>12/13 15:28:02</td><td>" + P.pill("crit", L("告警中", "Firing")) + '</td></tr><tr class="bad"><td>ISP-B GW</td><td>' + L("基础设施", "Infrastructure") + "</td><td>12/13 15:22:10</td><td>" + P.pill("crit", L("告警中", "Firing")) + '</td></tr><tr class="deg"><td>TEAM 02 #3 Wren</td><td>' + L("选手 Ping", "Player ping") + "</td><td>12/13 15:23:05</td><td>" + P.pill("warn", L("待确认", "Pending")) + "</td></tr>" : '<tr><td colspan="4" class="muted">' + L("无活动告警", "No active alerts") + "</td></tr>") + "</tbody></table></section>" +
      '<section class="card"><h2>' + L("飞书通知", "Feishu notifications") + '</h2><div class="cb small" style="display:grid;gap:6px"><div><span class="pill uncfg">— ' + L("生产通知关闭", "Production notifications off") + '</span></div><div class="muted">' + L("投递记录仅在启用后产生；测试发送需在 管理 → 飞书通知 中操作，原型不发送任何消息。", "Deliveries exist only once enabled; test sends live in Admin → Feishu. The prototype sends nothing.") + "</div></div></section></div>";
  }
  function rec() {
    return '<section class="card"><h2>' + P.t("d_rec") + '</h2><table class="tbl dense"><thead><tr><th>' + L("时间", "Time") + "</th><th>" + L("工具", "Tool") + "</th><th>" + L("对象", "Target") + "</th><th>" + L("结果", "Result") + "</th><th>" + L("操作人", "By") + "</th></tr></thead><tbody>" +
      [["15:29:40", "iPerf3", "IPERF-1", "✓ 912 / 879 Mbps", "operator"], ["15:21:03", "DHCP", "STAGE-CORE", "✓ 5 " + L("个地址池", "pools"), "operator"], ["14:02:51", "DHCP", "PLAYER-DIST", "× " + L("登录被拒绝", "login rejected"), "admin"]].map(function (r) { return "<tr><td class=\"num\">" + r[0] + "</td><td>" + r[1] + '</td><td class="mono">' + r[2] + "</td><td>" + r[3] + '</td><td class="muted">' + r[4] + "</td></tr>"; }).join("") + "</tbody></table></section>";
  }
  function future() { return '<div class="card cb small" style="margin-top:var(--sp3);border-style:dashed"><b class="t2">' + P.t("d_future") + '</b> <span class="tag ni">Ping</span> <span class="tag ni">Traceroute</span> <span class="muted">' + L("独立主动诊断仅记录为后续候选，不纳入 RC.3 实施授权", "Standalone active diagnostics are later candidates only; not authorised for RC.3") + "</span></div>"; }
  var BODY = { lat: lat, dhcp: dhcp, iperf: iperf, alert: alerts, rec: rec };
  P.pages.diag = function () {
    var tab = S.diagTab || "dhcp", head = '<div class="ph"><h1>' + P.t("diag_title") + "</h1></div>";
    if (S.v.diag === "B" && !S.diagOpen) {
      var cards = [["lat", L("2 名选手出现高延迟（10 分钟内）", "2 players had high latency (10 min)"), S.scenario === "anom" ? "warn" : "ok"], ["dhcp", L("PLAYER 池使用率 63% · 41 秒前", "PLAYER pool 63% · 41 s ago"), "ok"], ["iperf", L("上次 15:29 · 912/879 Mbps", "Last 15:29 · 912/879 Mbps"), "ok"], ["alert", S.scenario === "anom" ? L("2 条告警中 · 通知关闭", "2 firing · notifications off") : L("无活动告警 · 通知关闭", "No active alerts · notifications off"), S.scenario === "anom" ? "crit" : "ok"], ["rec", L("今日 3 条记录", "3 records today"), "ok"]];
      return '<main data-page="diag" data-variant="B">' + head + '<div class="grid" style="grid-template-columns:repeat(auto-fill,minmax(280px,1fr))">' + cards.map(function (c) { return '<button class="card cb" style="text-align:left;cursor:pointer;display:grid;gap:6px" data-act="dopen" data-t="' + c[0] + '"><b>' + P.t(TABS.filter(function (t) { return t[0] === c[0]; })[0][1]) + '</b><span class="small">' + P.pill(c[2], c[1]) + '</span><span class="xs muted">' + L("打开工具 →", "Open tool →") + "</span></button>"; }).join("") + "</div>" + future() + "</main>";
    }
    var tabs = S.v.diag === "B" ? '<div class="ph"><button class="btn sm" data-act="dback">← ' + L("诊断总览", "Overview") + "</button><b>" + P.t(TABS.filter(function (t) { return t[0] === tab; })[0][1]) + "</b></div>" : '<div class="tabs" role="tablist">' + TABS.map(function (t) { return '<button role="tab" data-set="diagTab" data-val="' + t[0] + '" aria-selected="' + (tab === t[0]) + '">' + P.t(t[1]) + "</button>"; }).join("") + "</div>";
    return '<main data-page="diag" data-variant="' + S.v.diag + '">' + head + tabs + BODY[tab]() + (S.v.diag === "A" ? future() : "") + "</main>";
  };
  P.acts.dopen = function (a) { S.diagTab = a.dataset.t; S.diagOpen = true; P.render(); };
  P.acts.dback = function () { S.diagOpen = false; P.render(); };
  P.acts.dq = function () { S.dhcpAt = Date.now(); P.render(); P.toast(L("原型：已模拟查询（未连接设备）", "Prototype: simulated query (no device contacted)")); tick(); };
  function tick() { clearTimeout(P._dt); if (cooldown() > 0 && S.page === "diag") P._dt = setTimeout(function () { var y = scrollY, f = document.activeElement && document.activeElement.dataset ? document.activeElement.dataset.inp : null; P.render(); scrollTo(0, y); tick(); }, 1000); }
  P.acts.dpool = function (a) { S.dpool = a.dataset.p; P.render(); };
  P.acts.dpoolSel = function (el) { S.dpool = el.value; P.render(); };
  P.acts.dconf = function () { S.dconf = !S.dconf; P.render(); };
  P.acts.iperf = function () { S.iperfDone = true; P.render(); };
  P.acts.probeKey = function () {
    P.modal(L("SSH 主机公钥确认", "Confirm SSH host key"), '<p class="small">' + L("探测到设备 PLAYER-DIST (10.0.0.21) 的主机公钥：", "Host key probed from PLAYER-DIST (10.0.0.21):") + '</p><dl class="kv"><dt>' + L("类型", "Type") + "</dt><dd>ecdsa-sha2-nistp256</dd><dt>" + L("指纹", "Fingerprint") + '</dt><dd class="mono">SHA256:Hq3d…Z8pA</dd><dt>' + P.t("status") + "</dt><dd>" + P.pill("warn", L("尚未信任（首次探测）", "Not trusted (first probe)")) + '</dd></dl><p class="xs muted">' + L("请与设备控制台 `show ip ssh` 的指纹核对。确认后写入配置草稿，需预检并应用后生效。", "Compare with `show ip ssh` on the console. Confirming writes to the draft; it takes effect after pre-flight and apply.") + "</p>",
      [[P.t("cancel"), ""], [P.t("confirm_key"), "pri", function () { P.toast(L("原型：指纹已写入草稿（模拟）", "Prototype: fingerprint written to draft (simulated)")); }]]);
  };
  document.addEventListener("input", function (e) { if (e.target.dataset && e.target.dataset.inp === "dqf") { S.dq = e.target.value; var pos = e.target.selectionStart; P.render(); var el = document.querySelector('[data-inp="dqf"]'); if (el) { el.focus(); el.setSelectionRange(pos, pos); } } });
  /* shared modal */
  P.modal = function (title, body, btns) {
    var m = document.createElement("div"); m.className = "modal-bg"; m.innerHTML = '<div class="modal" role="dialog" aria-modal="true" aria-label="' + P.esc(title) + '"><header>' + P.esc(title) + '</header><div class="body">' + body + "</div><footer>" + btns.map(function (b, i) { return '<button class="btn ' + (b[1] || "") + '" data-mb="' + i + '">' + b[0] + "</button>"; }).join("") + "</footer></div>";
    m.addEventListener("click", function (e) { var b = e.target.closest("[data-mb]"); if (b) { var f = btns[+b.dataset.mb][2]; m.remove(); if (f) f(); } else if (e.target === m) m.remove(); });
    document.body.appendChild(m); m.querySelectorAll("[data-chart]").forEach(P.drawChart); var f = m.querySelector("footer .btn"); if (f) f.focus();
  };
})();
