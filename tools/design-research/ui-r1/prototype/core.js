/* UI-R1 prototype core: i18n, deterministic simulated data, chart, helpers.
   Simulated data only. No network access, no product API. */
"use strict";
var P = window.P = {};

/* ---------------- i18n ---------------- */
P.dict = {
  "zh-CN": {
    proto: "设计原型 · 模拟数据", nav_event: "赛事监控", nav_infra: "基础设施", nav_ping: "Ping", nav_topo: "拓扑", nav_diag: "诊断", nav_admin: "管理", nav_health: "系统健康",
    menu: "菜单", live: "实时", scenario: "场景", variant: "方案", rec: "推荐", alt: "对照", s_normal: "正常", s_anom: "异常", s_src: "数据源断开",
    ws_active: "当前赛事", ws_ro: "只读归档", ws_draft: "未启用", readonly_ws: "只读 Workspace：历史归档，不产生新的采集",
    layout: "布局", isp_n: "ISP 数", kiosk: "Kiosk 预览", fullscreen: "全屏", exit_fs: "退出全屏", mode_live: "比赛中", mode_pre: "赛前检查",
    infra_h: "基础设施", player_h: "选手", src_ok: "数据源正常", src_down: "数据源断开", src_note: "监控链路故障，不是选手掉线",
    seat: "号位", unbound: "未绑定", offline: "离线", lost: "丢包", rtt: "RTT", loss: "丢包", ip_hidden: "Kiosk 不显示地址",
    st_ok: "正常", st_warn: "延迟高", st_crit: "严重", st_off: "离线", st_unk: "未知", st_stale: "过期", st_uncfg: "未配置", st_loss: "丢包",
    team_ok: "全部正常", trend_note: "最近 {win} 分钟 · 采样间隔 {step} s（来自工作区配置）· 统一纵轴 0–{max} ms · 虚线 40 / 80 ms（产品延迟等级合同）",
    total: "合计", rx: "下行", tx: "上行", isp_down: "线路中断",
    layout_note: "原型切换器：产品中本场布局只读，来自已应用配置", per_seat: "独立趋势", merged: "队伍合并趋势", spark: "迷你趋势",
    connected: "已连接 {n} / {t}", ready: "全部座位已接入，可以开赛", not_ready: "{n} 个座位未就绪",
    pre_reason: "原因", pre_port: "交换机端口（描述）", pre_action: "处理建议", pre_seat: "座位",
    r_link: "网线未连接", r_addr: "未获取到地址", r_ping: "Ping 不通", a_link: "检查网线和端口", a_addr: "检查选手机是否开机、IP 设置", a_ping: "检查选手机防火墙或 IP 冲突",
    infra_title: "基础设施总览", all_good: "全部正常", n_issues: "{n} 项异常", players_sep: "选手健康单独统计",
    wan: "ISP / WAN", fw: "防火墙", ha: "HA 主备", single: "单机", core: "核心交换机", access: "汇聚与接入交换机", gw: "网关 / ISP Ping", devping: "设备 Ping · 运行时长",
    wireless: "无线异常", remote_ob: "Remote OB 隧道", vlan: "业务 VLAN", wan_hist: "WAN 历史流量", sys_bar: "数据新鲜度",
    util: "利用率", cap: "容量", probe: "探测", role_m: "主", role_b: "备", sync: "配置同步", cpu: "CPU", mem: "内存", reach: "可达",
    uptime: "运行", restarted: "近期重启", ports: "端口", show_hist: "展开历史", hide_hist: "收起历史", ob_off: "Remote OB 未启用（Workspace 开关）",
    fw_mode: "防火墙", ping_title: "延迟监控", targets: "目标数", cards: "卡片", table: "表格", compare: "多目标对比", compare_hint: "选择最多 4 个目标进行对比（勾选或点击卡片）",
    clear: "清除", csv: "导出 CSV", hist: "历史", custom: "自定义 Ping", abn: "异常", group: "分组", target: "目标", jitter: "抖动", trend: "趋势", avg: "平均", p95: "P95", max: "最大",
    locate: "定位", search: "搜索名称或地址", fit: "适应", inspector: "详情", nolink: "未发现链路的设备", nolink_note: "无 LLDP/CDP 证据，不推断连线",
    ifaces: "接口", peer: "对端", speed: "速率", errors: "错误", status: "状态", desc: "描述", evidence: "链路证据",
    diag_title: "诊断工作台", d_lat: "延迟历史", d_dhcp: "DHCP", d_iperf: "iPerf3", d_alert: "告警与通知", d_rec: "诊断记录", d_future: "后续候选（未实现）",
    pools: "地址池", leases: "租约", arp: "ARP", conflicts: "冲突", query: "查询设备", cooldown: "冷却中 {s} 秒", last_upd: "最近更新", kept: "冷却期间保留上次结果",
    hostkey: "SSH 主机公钥", trusted: "已信任", probe_key: "探测公钥", confirm_key: "确认并写入草稿",
    adm_title: "配置管理", draft: "草稿", diff: "Diff", preflight: "预检", apply: "应用", revisions: "版本", unsaved: "{n} 项未保存修改", save: "保存草稿",
    discard: "放弃", adv_json: "高级 JSON", wizard: "首次部署向导", modules: "按模块配置", not_impl: "未实现",
    health_title: "系统健康", comp: "组件", last_poll: "最近采集", success: "成功率", reason: "原因", raw: "原始原因码",
    secs_ago: "{n} 秒前", mins_ago: "{n} 分钟前", now: "刚刚", na: "N/A",
    close: "关闭", cancel: "取消", ok: "确定", next: "下一步", back: "上一步"
  },
  "en-US": {
    proto: "Design prototype · simulated data", nav_event: "Event", nav_infra: "Infra", nav_ping: "Ping", nav_topo: "Topology", nav_diag: "Diagnostics", nav_admin: "Admin", nav_health: "System Health",
    menu: "Menu", live: "LIVE", scenario: "Scenario", variant: "Option", rec: "recommended", alt: "reference", s_normal: "Normal", s_anom: "Anomalies", s_src: "Source down",
    ws_active: "Active event", ws_ro: "Read-only archive", ws_draft: "Disabled", readonly_ws: "Read-only workspace: archived, no new collection",
    layout: "Layout", isp_n: "ISPs", kiosk: "Kiosk preview", fullscreen: "Fullscreen", exit_fs: "Exit fullscreen", mode_live: "Live match", mode_pre: "Pre-match check",
    infra_h: "Infrastructure", player_h: "Players", src_ok: "Sources OK", src_down: "Source disconnected", src_note: "Monitoring path failure, not players offline",
    seat: "Seat", unbound: "Unbound", offline: "Offline", lost: "Lost", rtt: "RTT", loss: "Loss", ip_hidden: "Kiosk hides addresses",
    st_ok: "Normal", st_warn: "High latency", st_crit: "Critical", st_off: "Offline", st_unk: "Unknown", st_stale: "Stale", st_uncfg: "Unconfigured", st_loss: "Loss",
    team_ok: "All normal", trend_note: "Last {win} min · sample step {step} s (from workspace config) · shared scale 0–{max} ms · dashed 40 / 80 ms (product latency levels)",
    total: "Total", rx: "Down", tx: "Up", isp_down: "Line down",
    layout_note: "Prototype switcher: the product reads the applied layout", per_seat: "Per-player trend", merged: "Team trend", spark: "Mini trend",
    connected: "Connected {n} / {t}", ready: "All seats connected, ready to start", not_ready: "{n} seats not ready",
    pre_reason: "Reason", pre_port: "Switch port (description)", pre_action: "Action", pre_seat: "Seat",
    r_link: "Cable unplugged", r_addr: "No address", r_ping: "Ping fails", a_link: "Check cable and port", a_addr: "Check the PC is on and its IP settings", a_ping: "Check PC firewall or IP conflict",
    infra_title: "Infrastructure overview", all_good: "All good", n_issues: "{n} issues", players_sep: "Player health counted separately",
    wan: "ISP / WAN", fw: "Firewall", ha: "HA pair", single: "Single", core: "Core switches", access: "Distribution & access switches", gw: "Gateway / ISP ping", devping: "Device ping · uptime",
    wireless: "Wireless exceptions", remote_ob: "Remote OB tunnel", vlan: "Business VLANs", wan_hist: "WAN history", sys_bar: "Data freshness",
    util: "Utilisation", cap: "Capacity", probe: "Probe", role_m: "Master", role_b: "Backup", sync: "Config sync", cpu: "CPU", mem: "Memory", reach: "Reachable",
    uptime: "Up", restarted: "Recently restarted", ports: "Ports", show_hist: "Show history", hide_hist: "Hide history", ob_off: "Remote OB disabled (workspace switch)",
    fw_mode: "Firewall", ping_title: "Latency monitor", targets: "Targets", cards: "Cards", table: "Table", compare: "Compare targets", compare_hint: "Pick up to 4 targets to compare (tick or click a card)",
    clear: "Clear", csv: "Export CSV", hist: "History", custom: "Custom ping", abn: "Anomalies", group: "Group", target: "Target", jitter: "Jitter", trend: "Trend", avg: "Avg", p95: "P95", max: "Max",
    locate: "Locate", search: "Search name or address", fit: "Fit", inspector: "Inspector", nolink: "Devices without discovered links", nolink_note: "No LLDP/CDP evidence; no link is inferred",
    ifaces: "Interfaces", peer: "Peer", speed: "Speed", errors: "Errors", status: "Status", desc: "Description", evidence: "Link evidence",
    diag_title: "Diagnostics", d_lat: "Latency history", d_dhcp: "DHCP", d_iperf: "iPerf3", d_alert: "Alerts & notifications", d_rec: "Diagnostic records", d_future: "Later candidates (not built)",
    pools: "Pools", leases: "Leases", arp: "ARP", conflicts: "Conflicts", query: "Query device", cooldown: "Cooldown {s}s", last_upd: "Last update", kept: "Last result kept during cooldown",
    hostkey: "SSH host key", trusted: "Trusted", probe_key: "Probe key", confirm_key: "Confirm into draft",
    adm_title: "Configuration", draft: "Draft", diff: "Diff", preflight: "Pre-flight", apply: "Apply", revisions: "Revisions", unsaved: "{n} unsaved changes", save: "Save draft",
    discard: "Discard", adv_json: "Advanced JSON", wizard: "First-deploy wizard", modules: "By module", not_impl: "Not built",
    health_title: "System health", comp: "Component", last_poll: "Last poll", success: "Success", reason: "Reason", raw: "Raw reason code",
    secs_ago: "{n}s ago", mins_ago: "{n} min ago", now: "just now", na: "N/A",
    close: "Close", cancel: "Cancel", ok: "OK", next: "Next", back: "Back"
  }
};
P.t = function (k, v) {
  var s = (P.dict[P.S.lang] || {})[k];
  if (s === undefined) s = P.dict["zh-CN"][k] !== undefined ? P.dict["zh-CN"][k] : k;
  if (v) for (var x in v) s = s.split("{" + x + "}").join(v[x]);
  return s;
};
/* bilingual inline: L("中文","English") for page-local copy */
P.L = function (zh, en) { return P.S.lang === "en-US" ? en : zh; };
P.esc = function (s) { return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]; }); };

/* ---------------- deterministic RNG ---------------- */
P.rng = function (seed) { var a = seed >>> 0; return function () { a = (a + 0x6D2B79F5) >>> 0; var t = a; t = Math.imul(t ^ (t >>> 15), t | 1); t ^= t + Math.imul(t ^ (t >>> 7), t | 61); return ((t ^ (t >>> 14)) >>> 0) / 4294967296; }; };

/* Fixed reference clock so screenshots are reproducible. */
P.NOW = Date.UTC(2026, 11, 13, 7, 30, 0) / 1000; // 15:30 Asia/Shanghai
P.fmtClock = function (ts) { var d = new Date((ts + 8 * 3600) * 1000); var p = function (n) { return String(n).padStart(2, "0"); }; return p(d.getUTCHours()) + ":" + p(d.getUTCMinutes()) + ":" + p(d.getUTCSeconds()); };
P.ago = function (s) { if (s < 3) return P.t("now"); if (s < 120) return P.t("secs_ago", { n: Math.round(s) }); return P.t("mins_ago", { n: Math.round(s / 60) }); };
P.fmtMs = function (v) { if (v == null) return "—"; return v < 10 ? v.toFixed(1) : Math.round(v) + ""; };
P.fmtPct = function (v, d) { if (v == null) return "—"; return v.toFixed(d == null ? 1 : d) + "%"; };
P.fmtBps = function (v) { if (v == null) return "—"; if (v >= 1e9) return (v / 1e9).toFixed(2) + " Gbps"; if (v >= 1e6) return (v / 1e6).toFixed(v >= 1e8 ? 0 : 1) + " Mbps"; return (v / 1e3).toFixed(0) + " Kbps"; };

/* ---------------- simulated series ---------------- */
P.series = function (seed, n, base, jit, opt) {
  opt = opt || {}; var r = P.rng(seed), out = [], v = base;
  for (var i = 0; i < n; i++) {
    v = base + (r() - 0.5) * jit * 2 + (r() < 0.04 ? r() * jit * 4 : 0);
    if (opt.spikeFrom != null && i >= opt.spikeFrom) v = opt.spikeBase + r() * opt.spikeJit;
    if (opt.gapEvery && r() < opt.gapEvery) v = null;
    if (opt.offFrom != null && i >= opt.offFrom) v = null;
    out.push(v == null ? null : Math.max(0.3, v));
  }
  return out;
};
P.times = function (n, step) { var t = []; for (var i = 0; i < n; i++) t.push(P.NOW - (n - 1 - i) * step); return t; };

/* Trend points mirror the product trend contract: [t, rtt_ms|null, loss 0..1|null].
   rtt null + loss null  = no valid sample (missing; NOT loss)
   loss > 0              = probes sent and lost (real loss); rtt null only when loss = 1
   offline               = the product's ping state "down" (shown as state, drawn as loss = 1)
   source failure        = the whole fetch failed: drawn as a hatched span, no loss inferred. */
P.LAT_WARN = 40; P.LAT_BAD = 80; // internal/players/seats.go LatencyWarnMs / LatencyBadMs (V1 0.04 / 0.08 s)
P.trend = function (seed, n, base, jit, opt) {
  opt = opt || {}; var r = P.rng(seed), rtt = [], loss = [];
  var f = function (x) { return Math.round(x * n); };
  for (var i = 0; i < n; i++) {
    var v = base + (r() - 0.5) * jit * 2 + (r() < 0.04 ? r() * jit * 4 : 0), l = 0;
    if (opt.spikeFrom != null && i >= f(opt.spikeFrom)) v = opt.spikeBase + r() * opt.spikeJit;
    if (opt.outlier && i === f(opt.outlier[0])) v = opt.outlier[1];
    if (opt.lossRate && r() < opt.lossRate) { l = r() < 0.5 ? 1 : 0.5; if (l === 1) v = null; }
    if (opt.lossBurst && i >= f(opt.lossBurst[0]) && i < f(opt.lossBurst[0]) + opt.lossBurst[1]) { l = 1; v = null; }
    if (opt.missRate && r() < opt.missRate) { v = null; l = null; }
    if (opt.missRun && i >= f(opt.missRun[0]) && i < f(opt.missRun[0]) + opt.missRun[1]) { v = null; l = null; }
    if (opt.offFrom != null && i >= f(opt.offFrom)) { v = null; l = 1; }
    if (opt.srcFrom != null && i >= f(opt.srcFrom)) { v = null; l = null; }
    rtt.push(v == null ? null : Math.max(0.3, v)); loss.push(l);
  }
  return { values: rtt, loss: loss };
};
P.stepN = function () { return Math.round((P.S.ewin || 15) * 60 / (P.S.step || 2)); };
P.lossNow = function (loss) { var k = Math.max(1, Math.round(30 / (P.S.step || 2))), v = loss.slice(-k).filter(function (x) { return x != null; }); return v.length ? v.reduce(function (a, b) { return a + b; }, 0) / v.length * 100 : null; };

/* Players: name pool (fictional handles) */
var HANDLES = ["Kite", "Morrow", "Vex", "Juno", "Rook", "Lumen", "Sable", "Quill", "Pike", "Nova", "Ember", "Flint", "Oskar", "Wren", "Talon", "Cobalt", "Haze", "Ivo", "Mira", "Zeal", "Bram", "Cyra", "Dax", "Echo"];
P.players = function (teams, size, scen) {
  var out = {}, n = P.stepN();
  teams.forEach(function (tm) {
    out[tm] = [];
    for (var s = 1; s <= size; s++) {
      var seed = tm * 31 + s * 7, r = P.rng(seed), base = 8 + r() * 14, opt = {};
      var ip = P.S.ipw ? "192.168." + (100 + tm) + "." + (100 + s) : "10.20." + tm + "." + (10 + s);
      var pl = { team: tm, seat: s, name: HANDLES[(tm * 5 + s) % HANDLES.length] + (tm > 4 ? tm : ""), ip: ip, state: "ok" };
      if (scen === "anom") {
        if (tm === 2 && s === 3) opt = { spikeFrom: 0.72, spikeBase: 82, spikeJit: 60, outlier: [0.86, 262] };
        if (tm === 1 && s === 5) opt = { lossRate: 0.05, lossBurst: [0.97, 4] };
        if (tm === 5 && s === 3) opt = { missRate: 0.03, missRun: [0.55, Math.round(n * 0.05)] };
        if (tm === 7 && s === 2) opt = { offFrom: 0.84 };
        if (tm === 12 && s === 1) opt = { spikeFrom: 0.5, spikeBase: 44, spikeJit: 26 };
      }
      if (scen === "src") opt = { srcFrom: 0.8 };
      var tr = P.trend(seed, n, base, 2.2, opt);
      pl.values = tr.values; pl.lossv = tr.loss;
      pl.loss = P.lossNow(tr.loss); pl.rtt = tr.values[n - 1];
      if (opt.offFrom != null) pl.state = "off";
      else if (pl.loss != null && pl.loss > 0) pl.state = "loss";
      else if (pl.rtt != null && pl.rtt >= P.LAT_BAD) pl.state = "crit";
      else if (pl.rtt != null && pl.rtt >= P.LAT_WARN) pl.state = "warn";
      if (scen === "anom" && tm === 4 && s === 3 && size >= 3) { pl.state = "uncfg"; pl.values = pl.values.map(function () { return null; }); pl.lossv = pl.values.slice(); pl.rtt = null; pl.loss = null; pl.ip = null; pl.name = "—"; }
      if (scen === "src") { pl.state = "stale"; pl.rtt = null; pl.loss = null; pl.srcFrom = Math.round(n * 0.8); }
      out[tm].push(pl);
    }
  });
  return out;
};
P.stateCls = { ok: "ok", warn: "warn", crit: "crit", off: "crit", loss: "warn", unk: "unk", stale: "stale", uncfg: "uncfg" };
P.stateGlyph = { ok: "✓", warn: "▲", crit: "×", off: "×", loss: "▲", unk: "?", stale: "◷", uncfg: "—" };
P.stateText = function (s) { return P.t({ ok: "st_ok", warn: "st_warn", crit: "st_crit", off: "st_off", loss: "st_loss", unk: "st_unk", stale: "st_stale", uncfg: "st_uncfg" }[s]); };
P.stPill = function (s, hideOk) { if (hideOk && s === "ok") return '<span class="st c-ok" title="' + P.stateText(s) + '">✓</span>'; return '<span class="st c-' + P.stateCls[s] + '">' + P.stateGlyph[s] + " " + P.stateText(s) + "</span>"; };
P.pill = function (s, txt) { return '<span class="pill ' + P.stateCls[s] + '">' + P.stateGlyph[s] + " " + P.esc(txt || P.stateText(s)) + "</span>"; };

/* ---------------- chart (SVG, drawn at clientWidth) ----------------
   Registry: P.charts[id] = {t:[], series:[{label,color,values}], unit, yMax|fixed, thr:[50,100], compact, axes} */
P.charts = {}; P._cid = 0;
P.chart = function (spec, cls, style) {
  var id = "c" + (++P._cid); P.charts[id] = spec;
  return '<div class="chart ' + (cls || "") + '" data-chart="' + id + '"' + (style ? ' style="' + style + '"' : "") + "></div>";
};
P.niceMax = function (v) { var steps = [10, 20, 25, 50, 80, 100, 150, 200, 250, 300, 400, 500, 1000, 2000, 5000, 1e4]; for (var i = 0; i < steps.length; i++) if (v <= steps[i]) return steps[i]; return Math.ceil(v / 1e4) * 1e4; };
/* Stable shared latency scale: fixed ladder, raise at once when the P99 nears the top, lower only after the
   P99 has stayed under half of the current top for HOLD seconds. Outliers above the top are clipped and marked. */
P.Y_LADDER = [100, 150, 200, 300, 500]; P.Y_HOLD = 300;
P.yStable = function (peak, prev, quietSec) {
  var need = P.Y_LADDER.filter(function (x) { return peak * 1.15 <= x; })[0] || P.Y_LADDER[P.Y_LADDER.length - 1];
  if (prev == null || need > prev) return need;
  if (need < prev && quietSec >= P.Y_HOLD) return need;
  return prev;
};
function sliceSpec(sp) {
  var S = P.S; if (!S.zoom || sp.zoom === false || S.page === "event" || !sp.t || sp.t.length < 3) return sp;
  var a = 0, b = sp.t.length - 1; while (a < b && sp.t[a] < S.zoom[0]) a++; while (b > a && sp.t[b] > S.zoom[1]) b--;
  if (b - a < 2) return sp;
  var c = Object.assign({}, sp); c.t = sp.t.slice(a, b + 1);
  c.series = sp.series.map(function (s) { var x = Object.assign({}, s); x.values = s.values.slice(a, b + 1); if (s.loss) x.loss = s.loss.slice(a, b + 1); return x; });
  if (sp.srcFrom != null) c.srcFrom = Math.max(0, sp.srcFrom - a);
  return c;
}
P.drawChart = function (el) {
  var sp0 = P.charts[el.dataset.chart]; if (!sp0) return;
  var sp = sliceSpec(sp0); el._sp = sp;
  var W = el.clientWidth, H = el.clientHeight; if (W < 10 || H < 10) return;
  var fs = sp.fs || Math.max(9, Math.min(13, H / 6));
  var axes = sp.axes !== false && H >= 34;
  var L = axes ? Math.round(fs * 2.6) : 2, R = 4, T = axes ? Math.round(fs * 0.9) : 3, B = axes && sp.xaxis !== false ? Math.round(fs * 1.5) : 2;
  var n = sp.t.length, ymax = sp.yMax;
  if (!ymax) { var m = 0; sp.series.forEach(function (s) { s.values.forEach(function (v) { if (v != null && v > m) m = v; }); }); ymax = P.niceMax(Math.max(m * 1.1, sp.yFloor || 1)); }
  var X = function (i) { return L + (W - L - R) * (n <= 1 ? 0 : i / (n - 1)); };
  var Y = function (v) { if (v == null) v = 0; return T + (H - T - B) * (1 - Math.min(v, ymax) / ymax); };
  var o = '<svg viewBox="0 0 ' + W + " " + H + '" preserveAspectRatio="none" role="img">';
  o += '<defs><pattern id="hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><rect width="6" height="6" fill="rgba(139,92,246,.06)"/><line x1="0" y1="0" x2="0" y2="6" stroke="rgba(139,92,246,.35)" stroke-width="2"/></pattern></defs>';
  if (axes) {
    var ticks = sp.ticks || [0, ymax / 2, ymax];
    o += '<g class="grid">'; ticks.forEach(function (v) { o += '<line x1="' + L + '" x2="' + (W - R) + '" y1="' + Y(v) + '" y2="' + Y(v) + '"/>'; }); o += "</g>";
    ticks.forEach(function (v) { o += '<text class="ax" style="font-size:' + fs + 'px" x="' + (L - 4) + '" y="' + (Y(v) + fs * 0.35) + '" text-anchor="end">' + (sp.fmtY ? sp.fmtY(v) : Math.round(v)) + "</text>"; });
    if (sp.xaxis !== false) { [0, Math.floor(n / 2), n - 1].forEach(function (i, k) { o += '<text class="ax" style="font-size:' + fs + 'px" x="' + X(i) + '" y="' + (H - 2) + '" text-anchor="' + (k === 0 ? "start" : k === 2 ? "end" : "middle") + '">' + P.fmtClock(sp.t[i]).slice(0, 5) + "</text>"; }); }
  }
  (sp.thr || []).forEach(function (v, k) { if (v < ymax) o += '<line class="thr" x1="' + L + '" x2="' + (W - R) + '" y1="' + Y(v) + '" y2="' + Y(v) + '" stroke="' + (k ? "rgba(239,68,68,.55)" : "rgba(245,158,11,.5)") + '"/>'; });
  var dx = n > 1 ? (W - L - R) / (n - 1) : 1;
  sp.series.forEach(function (s) {
    var d = "", pen = false, runs = [], run = null;
    // missing samples (rtt and loss both unknown) when the series carries loss data: a quiet grey band, no loss mark
    if (s.loss) { var ms = -1; for (var i = 0; i <= n; i++) { var miss = i < n && s.values[i] == null && s.loss[i] == null && (sp.srcFrom == null || i < sp.srcFrom); if (miss && ms < 0) ms = i; if (!miss && ms >= 0) { o += '<rect class="miss" x="' + (X(ms) - dx / 2).toFixed(1) + '" y="' + T + '" width="' + ((i - ms) * dx).toFixed(1) + '" height="' + (H - T - B) + '" fill="rgba(148,163,184,.10)"/>'; ms = -1; } } }
    s.values.forEach(function (v, i) {
      if (v == null) { pen = false; return; }
      d += (pen ? "L" : "M") + X(i).toFixed(1) + " " + Y(v).toFixed(1); pen = true;
      if (v > ymax) { if (!run) { run = { a: i, mx: v }; runs.push(run); } else run.mx = Math.max(run.mx, v); } else run = null;
    });
    if (s.area) { var seg = [], segs = []; s.values.forEach(function (v, i) { if (v == null) { if (seg.length) segs.push(seg); seg = []; } else seg.push(i); }); if (seg.length) segs.push(seg);
      segs.forEach(function (g) { var a = "M" + X(g[0]) + " " + Y(0); g.forEach(function (i) { a += "L" + X(i).toFixed(1) + " " + Y(s.values[i]).toFixed(1); }); a += "L" + X(g[g.length - 1]) + " " + Y(0) + "Z"; o += '<path d="' + a + '" fill="' + s.color + '" opacity=".08"/>'; }); }
    o += '<path d="' + d + '" fill="none" stroke="' + s.color + '" stroke-width="' + (sp.sw || 1.4) + '" stroke-linejoin="round"/>';
    runs.forEach(function (rn) {
      o += '<path class="clipm" d="M' + (X(rn.a) - 4) + " " + (T + 6) + "L" + X(rn.a) + " " + (T - 1) + "L" + (X(rn.a) + 4) + " " + (T + 6) + 'Z" fill="#F87171"/>';
      if (axes) o += '<text class="cliplbl" x="' + (X(rn.a) + 6) + '" y="' + (T + fs * 0.75) + '" style="font-size:' + fs + 'px" fill="#F87171">' + Math.round(rn.mx) + " ms</text>";
    });
    // real loss only from the loss field (never from a null RTT)
    if (s.loss && sp.lossTicks !== false) s.loss.forEach(function (l, i) { if (l != null && l > 0) { var h = l >= 1 ? 7 : 4; o += '<rect class="lossm" x="' + (X(i) - Math.max(1, dx / 2)).toFixed(1) + '" y="' + (H - B - h) + '" width="' + Math.max(2, dx).toFixed(1) + '" height="' + h + '" fill="#F87171" opacity="' + (l >= 1 ? ".9" : ".55") + '"/>'; } });
  });
  if (sp.srcFrom != null && sp.srcFrom < n) {
    var sx = X(sp.srcFrom) - dx / 2; o += '<rect class="srcdown" x="' + sx.toFixed(1) + '" y="' + T + '" width="' + (W - R - sx).toFixed(1) + '" height="' + (H - T - B) + '" fill="url(#hatch)"/>';
    if (H >= 40 && W - R - sx > fs * 7) o += '<text x="' + (sx + 4) + '" y="' + (T + fs + 2) + '" style="font-size:' + fs + 'px" fill="#A78BFA">' + P.L("数据源断开", "Source down") + "</text>";
  }
  o += '<rect class="zsel" x="0" y="' + T + '" width="0" height="' + (H - T - B) + '" fill="rgba(76,154,255,.18)" stroke="rgba(76,154,255,.6)" style="display:none"/>';
  o += '<line class="xh" x1="0" x2="0" y1="' + T + '" y2="' + (H - B) + '" stroke="rgba(226,232,240,.35)" style="display:none"/></svg>';
  el.innerHTML = o;
  el._geo = { L: L, R: R, W: W, n: n };
};
P.tipEl = null;
function idxAt(el, clientX) { var g = el._geo, r = el.getBoundingClientRect(); var i = Math.round((clientX - r.left - g.L) / (g.W - g.L - g.R) * (g.n - 1)); return Math.max(0, Math.min(g.n - 1, i)); }
function xOf(g, i) { return g.L + (g.W - g.L - g.R) * (g.n <= 1 ? 0 : i / (g.n - 1)); }
P.chartHover = function (e) {
  var el = e.target.closest && e.target.closest("[data-chart]");
  if (!P.tipEl) { P.tipEl = document.createElement("div"); P.tipEl.className = "tip"; P.tipEl.style.display = "none"; document.body.appendChild(P.tipEl); }
  document.querySelectorAll(".chart .xh").forEach(function (l) { l.style.display = "none"; });
  if (P._drag) { P._drag.move(e); }
  if (!el || !el._geo || !el._sp) { P.tipEl.style.display = "none"; return; }
  var sp = el._sp, i = idxAt(el, e.clientX), ts = sp.t[i];
  // shared crosshair: every chart on the page that covers this instant (same contract as the product's uPlot cursor sync)
  document.querySelectorAll("[data-chart]").forEach(function (c) {
    var s2 = c._sp, g2 = c._geo; if (!s2 || !g2 || !s2.t || s2.t.length < 2) return;
    if (ts < s2.t[0] || ts > s2.t[s2.t.length - 1]) return;
    var k = 0, best = 1e18; for (var j = 0; j < s2.t.length; j++) { var dd = Math.abs(s2.t[j] - ts); if (dd < best) { best = dd; k = j; } }
    var xh = c.querySelector(".xh"); if (xh) { var x = xOf(g2, k); xh.setAttribute("x1", x); xh.setAttribute("x2", x); xh.style.display = ""; }
  });
  var h = "<div><b>" + P.fmtClock(ts) + "</b>" + (sp.title ? " · " + P.esc(sp.title) : "") + "</div>";
  sp.series.forEach(function (s) {
    var v = s.values[i], l = s.loss ? s.loss[i] : undefined, txt;
    if (sp.srcFrom != null && i >= sp.srcFrom) txt = '<span class="c-stale">' + P.L("数据源断开（不是选手问题）", "source down (not a player fault)") + "</span>";
    else if (v == null && s.loss && l == null) txt = '<span class="muted">' + P.L("缺样本（无有效采样）", "no valid sample") + "</span>";
    else if (v == null && l != null && l >= 1) txt = '<span class="c-crit">' + P.L("丢包 100%", "loss 100%") + "</span>";
    else if (v == null) txt = '<span class="muted">' + P.L("无数据", "no data") + "</span>";
    else txt = (sp.fmtV ? sp.fmtV(v) : P.fmtMs(v) + " " + (sp.unit || "ms")) + (l ? ' <span class="c-crit">' + P.L("丢 ", "loss ") + Math.round(l * 100) + "%</span>" : "") + (sp.yMax && v > sp.yMax ? ' <span class="c-crit">▲ ' + P.L("超出纵轴", "above scale") + "</span>" : "");
    h += '<div class="row"><span><i class="seat-sw" style="background:' + s.color + '"></i> ' + P.esc(s.label) + "</span><b>" + txt + "</b></div>";
  });
  P.tipEl.innerHTML = h; P.tipEl.style.display = "";
  var tx = e.clientX + 14, ty = e.clientY + 12; if (tx + 260 > innerWidth) tx = e.clientX - 270; if (ty + 120 > innerHeight) ty = e.clientY - 120;
  P.tipEl.style.left = tx + "px"; P.tipEl.style.top = ty + "px";
};
/* Box zoom → HISTORY range (product contract: drag on a chart sets a history range; big screens are locked LIVE). */
document.addEventListener("mousedown", function (e) {
  var el = e.target.closest && e.target.closest("[data-chart]"); if (!el || !el._sp || !el._geo || e.button !== 0) return;
  if (P.S.page === "event" || P.S.screen || el._sp.zoom === false) return;
  var r = el.getBoundingClientRect(), x0 = e.clientX - r.left, sel = el.querySelector(".zsel"); e.preventDefault();
  P._drag = { move: function (ev) { var x1 = ev.clientX - r.left; sel.setAttribute("x", Math.min(x0, x1)); sel.setAttribute("width", Math.abs(x1 - x0)); sel.style.display = ""; },
    up: function (ev) { var x1 = ev.clientX - r.left; P._drag = null; sel.style.display = "none"; if (Math.abs(x1 - x0) < 6) return;
      var a = idxAt(el, Math.min(x0, x1) + r.left), b = idxAt(el, Math.max(x0, x1) + r.left), sp = el._sp;
      P.S.zoom = [sp.t[a], sp.t[b]]; P.S.tmode = "history"; P.S.tsrc = "zoom"; P.render(); } };
});
document.addEventListener("mouseup", function (e) { if (P._drag) P._drag.up(e); });
P.drawAll = function () { document.querySelectorAll("[data-chart]").forEach(P.drawChart); };

P.toast = function (msg) { var t = document.createElement("div"); t.className = "toast"; t.textContent = msg; document.body.appendChild(t); setTimeout(function () { t.remove(); }, 2200); };
P.seg = function (key, opts, cur, attr) { return '<span class="seg" role="group">' + opts.map(function (o) { return '<button type="button" data-set="' + key + '" data-val="' + o[0] + '" aria-pressed="' + (String(cur) === String(o[0])) + '"' + (attr || "") + ">" + o[1] + "</button>"; }).join("") + "</span>"; };
/* natural interface sort: Gi1/0/2 < Gi1/0/10, Te before Gi kept by prefix */
P.natCmp = function (a, b) { return a.localeCompare(b, "en", { numeric: true, sensitivity: "base" }); };
