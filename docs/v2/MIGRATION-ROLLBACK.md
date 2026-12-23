# Phase 0 迁移、影子与回滚合同

## 配置事务

V2 不导入 V1 的配置，全部在页面上填。早先版本从 V1 导入过的 Workspace 照常使用，导入记录留在库里，不再读取，也不再拦启用。

新 Workspace 的 Remote OB 默认关。Enabled 且没有可用映射显示 Unconfigured。禁用隐藏展示。保存模块配置和来源证据。

Config Revision 比较、快照、operation 唯一键与状态写入按 [数据合同](DATA-MODEL.md)；Pending 有界复查，确定失败定向恢复，恢复失败提示人工介入。旧 V1 数据中的事故保留原始历史与超限保护。

预检证据（V2.0-C C-R05）只在预检读事务内读数据库，不做网络 I/O：其他启用 Workspace 的已应用配置（采集目标、防火墙/VIP/WAN 发现与固定 WAN 地址、静态选手地址）与运行时持有（活动管理地址、开放 Ping 授权窗口、开放选手绑定、启用的 Custom 目标与开放 DNS generation、动态 ISP 线路的 WAN IP / 指标目标），以及本 Workspace 的动态状态（Custom revision 与 generation、开放 DNS generation、Device/Port 与选手绑定、开放授权窗口、WAN 清单 generation、运行时加载 revision）。任何证据源读取失败或超出上限（`MaxClaims`）都以 `evidence_unavailable` 判预检失败，不当作“无冲突”。采集、基础设施和选手地址与他方持有冲突为失败，Ping 目标与他方持有重叠为警告。Apply 在写事务内重新授权并重算证据摘要：草稿、base revision 或生命周期 generation 变化即 `preflight_stale` / 对应冲突；只有证据变化时，在同一事务内用新证据重跑同样的检查，仍通过且没有出现操作者未见过的失败或警告就继续（审计记 `preflight_rechecked`），否则 `preflight_stale`。应用后 90 s 仍无法确认生效的操作（例如填错地址，永远没有样本）不再占用唯一的在途名额，下一次 Apply 会取代它（`superseded_unconfirmed`）。存在未结束配置操作时 Custom Ping 增删改一律拒绝（`config_operation_in_progress`）。

## 归档与切换

Template 剥离历史及凭据；Backup 包含恢复所需状态，保护所需秘密；Archive 保有 SQLite 一致性备份、TSDB 块、拓扑、报告、脱敏配置、窗口与 SHA256SUMS。TSDB Snapshot 的管理端只允许内部隔离调用；包含所需 head 时段，恢复试读确认完整性。原生完整 TSDB 快照限实例级灾备权限。只有证明确含单一已授权 Workspace 的隔离实例才可直接用于 Workspace Archive；共享实例必须生成并复核仅含目标 Workspace 的 SQLite 与时序导出。范围无法证明时阻断导出、跨 Workspace 恢复、清理。通过校验与隔离恢复演练才可归档后清理对应范围。在线保留按 30 天评估，另定归档生命周期。

影子期至少 72 小时，复用原抓取，V2 只读 V1 且模拟通知。隔离输出与 V1 运行目录，比较对等、资源、告警和快照；仅 Owner 可授权流量切换。需要专项采集的设备范围和预算单独审核。

| 故障 | 处理 | 验收 |
| --- | --- | --- |
| 启动或程序退化 | 回退程序/服务单元，旧版无法读取新 schema 时用对应数据备份 | 管理、读路径和告警所有权恢复 |
| SQLite/迁移失败 | 保留失败输入，使用同代一致性备份；验证事务完整性再恢复 | 计数、参照、历史时间段核对 |
| 配置或规则错误 | 回退匹配 revision 和规则快照，复查后定向恢复受影响模块 | 操作状态明确，健康服务保持身份 |
| 已切 V2 后回退 V1 | 停 V2 写入，封存其 DB/告警/审计增量及 TSDB；恢复 V1 投影和告警所有权 | 双向保全时间窗，无重复通知与静默数据丢失 |

V2.0-E 实现（[#182](https://github.com/yikkrrtykj/monitor-autoconfig/issues/182)）：单 Workspace 归档见 `internal/archive`，命令为 `archive-create`、`archive-verify`、`archive-restore-drill`。共享 Prometheus 无法证明单一 Workspace 范围，因此时序数据不导出，在 manifest 中记录为排除，不解除任何时序清理。程序和数据的分级回滚见 `deploy/v2/{upgrade,rollback,uninstall}.sh`，操作步骤见 [安装运维手册](operations/INSTALL.zh-CN.md)。

[Prometheus TSDB API](https://prometheus.io/docs/prometheus/latest/querying/api/#tsdb-admin-apis)
