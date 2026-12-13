# Monitor V2 UI-R1 设计研究

> **设计原型 / 模拟数据**。本目录是 RC.3 UI-R1 设计研究的交付物，**不属于正式产品**：不参与 `web/` 构建、不进入发布包、不连接任何监控服务。
> 状态：UI-R1 DESIGN RESEARCH COMPLETE · INTERACTIVE PROTOTYPES READY · OWNER DESIGN APPROVAL PENDING · UI IMPLEMENTATION HOLD · KEA DEFERRED · PRODUCTION HOLD。
> 任务与进度：Issue #195，Draft PR #196（不合并）。第二轮审查修订见 [DECISION-REPORT §13](DECISION-REPORT.md)。

## 内容

| 路径 | 说明 |
| --- | --- |
| [DESIGN-SPEC.md](DESIGN-SPEC.md) | 全站设计规范：颜色、字体、间距、表格、卡片、图表、状态、导航、响应式 |
| [DECISION-REPORT.md](DECISION-REPORT.md) | 逐页设计决策：当前问题、推荐与备选、取舍、后端依赖、合同影响、UI-R2 建议、Owner 待决事项 |
| `prototype/` | 可交互原型（原生 JS + CSS，无依赖，离线可开） |
| `scripts/capture.mjs` | 原型截图与量化检查（137 个状态：第一轮 108 + 第二轮修订 29）；有任何标记问题时退出码非 0 |
| `scripts/build-book.mjs` | 生成视觉对比审查册（产品截图 vs 原型截图） |
| `scripts/shot.mjs` | 单张截图工具（查询参数不要带开头的 `?`，脚本会自己加） |
| `reference/product-135b19a/` | 当前产品参考截图（39 张 JPEG，基线 `135b19a`，合成数据）与产品空间测量 JSON。仅供审查包复用，避免重跑 289 张产品截图；#196 不合并，任何合并前须删除 |
| `.github/workflows/ui-r1-design-artifact.yml` | 在 PR 上生成可下载的 GitHub Artifact（原型、截图、产品参考图、审查册、规范与报告），保留 90 天 |

原型截图、审查册 HTML 和测量 JSON 是生成物，不提交到仓库；通过 PR 的 GitHub Artifact `monitor-v2-ui-r1-design-<commit>` 下载（Actions → “UI-R1 Design Research Artifact”）。

## 打开原型

直接用 Chromium/Chrome/Edge（≥105，需要 CSS 容器查询）打开 `prototype/index.html`，无需服务器。

- 顶部导航切换页面；虚线琥珀色的“原型控制条”用于切换方案（A/B/C）、场景（正常 / 异常 / 数据源断开）、赛事布局、ISP 数量、Kiosk 预览等。控制条本身不是产品设计的一部分。
- 赛事页控制条（第二轮）：纵轴“统一阶梯 / 固定 0–100”、时间窗“10（需后端）/ 15 分钟”、采样“2 s（V2 默认）/ 5 s（V1 兼容）”、5v5 A 趋势高度“48 / 64 / 80px”、64 人“常规 IP / 最长 IP 测试”。
- 运维页图表：鼠标悬停十字线跨图联动；拖选进入历史模式；顶部时间选择器有实时、预设、历史、自定义。
- 所有“写入”（保存、预检、应用、DHCP 查询、发送测试）都只改变原型内存状态。
- 语言：顶部 中文 / English。

URL 参数可直接定位状态（截图脚本使用），例如：

```text
prototype/index.html?layout=tournament-64-233&scenario=anom&screen=1#event
prototype/index.html?pingN=60&v.ping=B#ping
prototype/index.html?v.admin=B&wstep=7#admin
prototype/index.html?ch5=48&ewin=10&step=5#event
prototype/index.html?layout=tournament-64-233&ipw=1&scenario=anom&screen=1#event
prototype/index.html?v.admin=C&ajbad=1#admin
```

## 重新生成截图与审查册

需要 Node 20 和 Playwright（仓库 `web/` 已依赖；云端环境预装 Chromium）。输出目录请放在仓库之外。

```bash
node tools/design-research/ui-r1/scripts/capture.mjs /tmp/ui-r1-out
```

```bash
node tools/design-research/ui-r1/scripts/build-book.mjs tools/design-research/ui-r1/reference/product-135b19a /tmp/ui-r1-out /tmp/ui-r1-book tools/design-research/ui-r1/reference/product-135b19a/product-metrics.json
```

第一个参数也可以是 visual-baseline 输出的 shots 目录（PNG 会被转成 JPEG）。

产品基线截图由 `tools/v2/visual-baseline/run.sh` 在独立 worktree 中生成（见该脚本说明）。

## 边界

- 不修改 `web/src`、Go 后端、API、数据库 Schema、采样周期、告警逻辑、设备身份、V1。
- 本目录路径不在 `tools/ci/ci_scope.py` 的任何产品范围内，不触发 V1/V2/Phase 0 产品 CI。新增的 workflow 文件只触发 V2 Contracts（Action 固定版本检查）。
- 原型中的设备名、IP、指纹、密钥均为虚构；凭据只以 `{"$secret":{"set":true}}` 或 `********` 形式出现；JSON 拒绝示例中的 `example-plaintext` 是虚构占位。
- “未实现”标签表示产品不具备该能力（例如用户与角色管理、Kiosk 授权、主动 Ping/Traceroute），原型不代表已实现。
