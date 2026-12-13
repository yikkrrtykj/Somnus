/* System Health: components, sources, storage, process vs host, query performance, SSE, freshness. */
"use strict";
(function () {
  var S = P.S, L = P.L;
  function comps() {
    var src = S.scenario === "src", an = S.scenario === "anom";
    return [
      ["Go Core", "ok", 3, "100%", "", ""],
      ["Prometheus", src ? "crit" : "ok", src ? 184 : 5, src ? "0%" : "100%", src ? L("连续 37 次查询失败：连接被拒绝。所有实时读数变为未知。", "37 consecutive query failures: connection refused. All live readings are unknown.") : "", src ? "prometheus_unreachable" : ""],
      ["SNMP Exporter", an ? "warn" : "ok", 31, an ? "94%" : "100%", an ? L("CORE-SW-2 超时（10 秒），其余设备正常", "CORE-SW-2 timed out (10 s); other devices OK") : "", an ? "snmp_timeout" : ""],
      ["Blackbox Exporter", "ok", 2, "100%", "", ""],
      ["Unpoller (UniFi)", "uncfg", null, "—", L("本 Workspace 未启用 UniFi，不影响整体状态", "UniFi not enabled in this workspace; does not affect overall state"), "optional_disabled"],
      ["LibreNMS", "ok", 58, "100%", "", ""],
      ["infra-ap-ping " + L("目标生成", "target job"), "uncfg", null, "—", L("V2 AP 自动目标发布保持关闭", "V2 AP auto-target publishing stays off"), "publishing_disabled"],
      ["Cisco DHCP", "ok", 41, "100%", "", ""],
      ["Kea DHCP", "uncfg", null, "—", L("已延期，不采集", "Deferred; not collected"), "deferred"]
    ];
  }
  function mini(label, v, sub, st) { return '<div class="card cb"><div class="xs muted">' + label + '</div><div class="num" style="font-size:18px;font-weight:650" ' + (st ? 'class="c-' + st + '"' : "") + '><span class="' + (st ? "c-" + st : "") + '">' + v + '</span></div><div class="xs muted">' + sub + "</div></div>"; }
  P.pages.health = function () {
    var src = S.scenario === "src", cs = comps(), bad = cs.filter(function (c) { return c[1] === "crit" || c[1] === "warn"; });
    var head = '<div class="ph"><h1>' + P.t("health_title") + '</h1><span class="sub">' + L("监控系统自身的运行状态，与网络健康分开", "Health of the monitoring system itself, separate from network health") + "</span></div>";
    var sum = '<div class="hsum"><span class="big">' + (bad.length ? '<span class="c-' + (src ? "crit" : "warn") + '">' + (src ? "× " : "▲ ") + P.t("n_issues", { n: bad.length }) + "</span>" : '<span class="c-ok">✓ ' + L("运行正常", "Healthy") + "</span>") + '</span><div class="reasons">' + bad.map(function (c) { return "<button><span class=\"c-" + c[1] + '">' + P.stateGlyph[c[1]] + "</span> " + c[0] + "</button>"; }).join("") + '</div><span class="sp"></span><span class="small muted">' + L("快照生成于 ", "Snapshot built ") + P.ago(2) + " · " + L("未配置的可选组件不计入", "optional components not configured are excluded") + "</span></div>";
    var tbl = '<section class="card"><h2>' + P.t("comp") + '</h2><div class="scroll"><table class="tbl dense"><thead><tr><th>' + P.t("comp") + "</th><th>" + P.t("status") + '</th><th class="r">' + P.t("last_poll") + '</th><th class="r">' + P.t("success") + " · 1h</th><th>" + P.t("reason") + "</th></tr></thead><tbody>" +
      cs.map(function (c) { return '<tr class="' + (c[1] === "crit" ? "bad" : c[1] === "warn" ? "deg" : "") + '"><td><b>' + c[0] + "</b></td><td>" + P.pill(c[1], c[1] === "uncfg" ? L("未启用", "Not enabled") : null) + '</td><td class="r">' + (c[2] == null ? "—" : P.ago(c[2])) + '</td><td class="r">' + c[3] + '</td><td style="white-space:normal;min-width:260px" class="small">' + (c[4] || '<span class="muted">—</span>') + (c[5] ? ' <details style="display:inline"><summary class="xs muted" style="display:inline;cursor:pointer">' + P.t("raw") + '</summary><code class="xs">' + c[5] + "</code></details>" : "") + "</td></tr>"; }).join("") + "</tbody></table></div></section>";
    var fresh = '<section class="card"><h2>' + P.t("sys_bar") + '<span class="meta">' + L("各数据源最新样本年龄", "Age of newest sample per source") + '</span></h2><table class="tbl dense"><thead><tr><th>' + L("数据类别", "Data") + '</th><th class="r">' + L("期望节拍", "Expected") + '</th><th class="r">' + L("最新样本", "Newest sample") + "</th><th>" + P.t("status") + "</th></tr></thead><tbody>" +
      [[L("选手 Ping", "Player ping"), "5 s", src ? 190 : 4], [L("基础设施 Ping", "Infra ping"), "2 s", src ? 188 : 2], ["ISP Ping", "1 s", src ? 186 : 1], [L("接口流量 (SNMP)", "Interface traffic (SNMP)"), "30 s", src ? 205 : 22], [L("设备运行时长", "Device uptime"), "10 min", 312]].map(function (r) { var st = src ? "stale" : "ok"; return "<tr><td>" + r[0] + '</td><td class="r muted">' + r[1] + '</td><td class="r">' + P.ago(r[2]) + "</td><td>" + P.pill(st, st === "stale" ? L("过期", "Stale") : null) + "</td></tr>"; }).join("") + "</tbody></table></section>";
    var res = '<section class="card"><h2>' + L("资源与存储", "Resources & storage") + '</h2><div class="cb grid" style="grid-template-columns:repeat(auto-fit,minmax(150px,1fr))">' +
      mini(L("Go 进程 CPU", "Go process CPU"), "6%", L("宿主机 CPU 23% · 8 核", "host CPU 23% · 8 cores")) + mini(L("Go 进程内存 RSS", "Go process RSS"), "212 MB", L("Heap 148 MB · 宿主机内存 41%", "heap 148 MB · host memory 41%")) +
      mini("SQLite WAL", "18.4 MB", L("最近 checkpoint ", "last checkpoint ") + P.ago(95)) + mini(L("写入延迟 P95", "Write latency P95"), "3.1 ms", L("1 小时 · 原始样本", "1 h · raw samples")) + "</div></section>";
    var api = '<section class="card"><h2>' + L("查询性能", "Query performance") + '<span class="meta">' + L("1 小时窗口；样本不足显示 N/A", "1 h window; N/A if too few samples") + '</span></h2><table class="tbl dense"><thead><tr><th>' + L("接口类别", "Endpoint class") + '</th><th class="r">' + L("请求", "Requests") + '</th><th class="r">P95</th><th class="r">' + L("失败", "Failures") + "</th></tr></thead><tbody>" +
      [[L("实时快照", "Live snapshot"), 4210, "38 ms", src ? 412 : 0], [L("历史曲线", "History"), 318, "212 ms", 0], [L("配置事务", "Config transactions"), 12, P.t("na"), 0], ["DHCP", 9, P.t("na"), 0]].map(function (r) { return "<tr><td>" + r[0] + '</td><td class="r">' + r[1] + '</td><td class="r">' + r[2] + '</td><td class="r ' + (r[3] ? "c-crit" : "") + '">' + r[3] + "</td></tr>"; }).join("") + "</tbody></table></section>";
    var sse = '<section class="card"><h2>' + L("实时推送 (SSE) 与目标", "Live push (SSE) & targets") + '</h2><div class="cb grid" style="grid-template-columns:repeat(auto-fit,minmax(150px,1fr))">' + mini(L("连接数", "Connections"), "7", L("含 2 个 Kiosk", "incl. 2 kiosks")) + mini(L("队列积压", "Queue backlog"), "0", L("慢客户端丢弃 0 · 重连 3", "slow drops 0 · reconnects 3")) + mini(L("探测目标", "Probe targets"), "94", L("选手 64 · 基础设施 26 · 自定义 4", "players 64 · infra 26 · custom 4")) + "</div></section>";
    return '<main data-page="health">' + head + sum + '<div class="grid" style="grid-template-columns:minmax(0,1.6fr) minmax(0,1fr);align-items:start"><div class="grid">' + tbl + api + '</div><div class="grid">' + fresh + res + sse + "</div></div></main>";
  };
})();
