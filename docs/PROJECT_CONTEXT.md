# 项目长期上下文

维护日期：2027-01-01。只写长期有效的约束；当前任务、TODO 和验收状态以 [开放 Issues](https://github.com/yikkrrtykj/somnus/issues) 和 PR 为准。

## 环境与协作

- 仓库：`https://github.com/yikkrrtykj/somnus`（原名 `monitor-autoconfig`，旧地址由 GitHub 跳转，不要再用旧名新建仓库）。程序、服务、服务器目录和 Go module 都叫 `somnus`。
- 仓库公开。服务器和设备的实际地址、团体字、Webhook、密码和赛事内部信息不写进仓库、Issue 和 PR，需要时问用户。
- Agent 不连接用户的服务器和设备。安装、升级和现场验收由用户执行，Agent 给出完整命令和预期结果。默认中文。
- 代码更新使用 Issue、`codex/` 分支和 PR，见 [Git 工作流](GIT_WORKFLOW.md)。
- 旧版（Python、LibreNMS、Docker 部署）的代码和文档只在标签 [`v2.2.5`](https://github.com/yikkrrtykj/somnus/tree/v2.2.5)，仍有服务器在用，不得用 `main` 更新。

## 运行方式

单台 Linux 服务器，systemd 管理，不用 Docker，可离线安装。组成见 [README 系统组成](../README.md#系统组成)，安装、升级、退回和备份见 [安装与运维手册](operations/INSTALL.zh-CN.md)。

网页使用 HTTP，只在内网或 VPN 使用。监控页面和大屏免登录，MAC 地址和序列号登录后才显示；修改配置、报告、日志、测速和导出需要登录。

## 业务约束

1. 选手 Ping 不计入基础设施健康统计，选手断线不发告警。
2. AP 控制器在线和 AP 能否 Ping 通是两件事，分别告警。
3. 外网线路和防火墙主备成员的流量不重复汇总；Tunnel 接口有流量不能证明 IPsec SA 正常。
4. 未知和过期不得计为正常，也不得写成 0。
5. 防火墙主备时，两台实机各用自己的管理地址采集，流量、Ping 和状态分开显示；虚拟地址不当作一台设备。
6. 座位来自交换机端口描述 `team x-y`，由 ARP 和 MAC 表对应到设备。
7. 断网期间不补发积压告警，恢复后合成一张；飞书拒收期间出现、恢复发送后仍未恢复的告警同样合成一张。

## 通知安全

不为测试主动向真实飞书群发消息。测试使用模拟接收端；恢复旧备份后先停发，由用户确认后再开始。

## 历史资料

旧上下文、TODO、STATUS 和迭代记录的原文已转存：[#16–#24](https://github.com/yikkrrtykj/somnus/issues/16)、[#44](https://github.com/yikkrrtykj/somnus/issues/44)。现场验收清单见 [#363](https://github.com/yikkrrtykj/somnus/issues/363)。
