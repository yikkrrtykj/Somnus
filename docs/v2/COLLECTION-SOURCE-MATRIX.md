# 采集源矩阵（B1-1）

只记录源码中能核查的事实；现场配置、真实标签值与设备实际 MIB 支持凡未见证据的，一律记为**待证**。

状态列含义：

* **B1 实现**：本批次已有 V2 适配器，并有测试或隔离真实组件证据（见“证据”列）。
* **B1 映射**：B1 已确定 V2 适配器的输入合同（job、标签、单位、语义），业务计算属 B2/B3。
* **B2 实现**：WAN（`firewall-snmp`）、HA（`infra-fw-ha-snmp`）、Remote OB / 业务 VLAN、网关 ICMP、Cisco 资源与无线（`unifi` `unpoller_device_info`、`infra-ap-ping`）已由 `internal/infra` 只读实现，规则见 [采集合同 B2 节](COLLECTION-CONTRACT.md)。下表“状态”列保留 B1 时的映射记录；无线 Unpoller 标签仍只有合成 fixture（`fixture_only_unverified`），待现场样本。
* **待证**：缺少现场配置、真实标签或设备能力证据。

## 1. Prometheus 抓取（[deploy/v2/standalone](../../deploy/v2/standalone/)）

全局 `scrape_interval` 默认 10 s。所有 ICMP job（`module: [icmp]`）由 [somnus-probe](../../probe/README.md) 回答（2.2.8 及以前为 Blackbox Exporter，job、标签和指标名不变），所有 SNMP job 走 SNMP Exporter。

**标签合同（关键）**：除下表注明者外，relabel 把 `instance` 改写为**显示名**（`display_name`，无显示名时为地址），真实地址放在 `target_ip`。因此适配器按 job 选择可信地址标签，不能统一用 `instance`。

| job | 组件 / 模块 | 周期（默认） | 目标来源 | 地址标签 | 指标与类型 | V2 适配器 | 状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `infra-isp-ping` | Blackbox icmp | 1 s | 外网线路的运营商网关（手填或发现） | `target_ip` | `probe_success` gauge 0/1，`probe_duration_seconds`，`probe_icmp_duration_seconds{phase}` | ICMP 模板族（job 已列入 ICMP 白名单） | B1 映射；ISP 模板与业务 B2 |
| `infra-wan-ping` | Blackbox icmp | 2 s | 每条外网线路的公网地址（`wan_ip`，手填或从防火墙读到） | `target_ip` | 同上 | ICMP 模板族（job 已列入 ICMP 白名单） | V2 新增；只显示，不参与告警和健康计数 |
| `infra-core-ping` | Blackbox icmp | 2 s | 核心交换机 | `target_ip` | 同上 | `icmp_core` | B1 实现（隔离 somnus-probe，`TestRealProbe`） |
| `infra-dist-ping` | Blackbox icmp | 2 s | 分线、舞台交换机（填写或扫到） | `target_ip` | 同上 | `icmp_dist` | B1 实现（模板单测） |
| `infra-fw-ping` | Blackbox icmp | 2 s | 防火墙 VIP | `target_ip` | 同上 | `icmp_fw` | B1 实现（隔离 somnus-probe；真实丢包仅 CI runner 可验证） |
| `infra-fw-unit-ping` | Blackbox icmp | 2 s | 防火墙物理单元 | `target_ip` | 同上 | `icmp_fw_unit`（HA 单元归属 B2） | B1 实现（模板单测） |
| `infra-srv-ping` | Blackbox icmp | 2 s | 服务器 | `target_ip` | 同上 | `icmp_srv` | B1 实现（隔离 somnus-probe：Exporter 不可达 = Unknown） |
| `infra-ap-ping` | Blackbox icmp | 2 s | UniFi 控制器的 AP | `target_ip` | 同上 | AP ICMP 独立任务（B2 无线） | B1 映射 |
| `infra-switch-snmp` | SNMP Exporter `system_uptime`（GET sysUpTime、sysName） | 600 s | 全部交换机 | `target_ip` | `sysUpTime` gauge（百分之一秒，TimeTicks 32 位），`sysName` info | `switch_uptime_raw`（原始值，不换算） | B1 实现（模板单测；真实标签待证） |
| `infra-fw-snmp` / `infra-fw-unit-snmp` | `system_uptime` | 600 s | 防火墙 VIP / 单元 | `target_ip` | 同上 | 防火墙 uptime 模板（VIP 与单元区分） | B1 映射；模板 B2 |
| `infra-fw-ha-snmp` | `hillstone_ha`（一次 GET 1.3.6.1.4.1.28557.2.2.1 的 .3.0、.4.0、.5.0、.8.0） | 60 s | 防火墙物理单元 | `target_ip` | `sysHAStatus` gauge（0 none…4 master，6 AA）；`sysCPU`（%）、`sysTotalMemory`、`sysCurMemory`（KB） | HA 状态模板，`firewall_unit_cpu`、`firewall_unit_memory` | B1 映射；模板与 HA 判定 B2 |
| `infra-fw-watchguard-snmp` | `watchguard`（一次 GET 12 个对象：`sysUpTime`；1.3.6.1.4.1.3097.6.3.77.0；1.3.6.1.4.1.2021.4 的 .5.0、.6.0、.14.0、.15.0、.27.0；1.3.6.1.4.1.3097.6.6 的 .1.0、.2.0、.3.0、.8.0、.9.0） | 60 s | 防火墙 VIP 和物理单元；品牌未知，都问，其他品牌只回 `sysUpTime` | `target_ip` | `wgSystemCpuUtil1`（0.01%，1 分钟平均）；`memTotalReal`、`memAvailReal`、`memBuffer`、`memCached`、`memSysAvail`（KB）；`wgClusterEnabled`、`wgFirstMemberRole`、`wgSecondMemberRole`（0 disabled、1 worker、2 backup、3 master、4 idle、5 standby）；`wgFirstMemberId`、`wgSecondMemberId`（序列号，标签） | `watchguard_cpu`、`watchguard_memory`；主备切换记录 | 2.3.1 起 |
| `infra-switch-ifmib` | `if_mib, if_stack` | 30 s | 全部交换机 | `target_ip` | IF-MIB 计数器（`ifHCInOctets` 等 counter）、`ifOperStatus`、`ifStackStatus`、`pagpGroupIfIndex`、`dot3adAgg*` | `switch_port_traffic`（2 m rate + 原始计数器） | B1 实现（模板单测）；B/C 流量 B2 |
| `infra-switch-stackwise` | `cisco_stackwise` | 60 s | 成员数 > 1 的已确认堆叠 | `target_ip` | `cswSwitchNumCurrent`、`cswSwitchRole`、`cswSwitchState`（索引 entPhysicalIndex）、`cswRingRedundant` | 专项 SNMP `stackwise` 证据 | B1 实现（专项采集）；现场能力待证 |
| `infra-switch-resources` | `cisco_resources` | 120 s | 全部交换机 | `target_ip` | `cpmCPUTotal5min(Rev)`、`ciscoMemoryPool{Used,Free}` gauge | B2 资源模板 | B1 映射 |
| `firewall-snmp` | `if_mib` | 全局 10 s | 防火墙 VIP | **`instance`（= 地址，无 `target_ip`）** | IF-MIB 计数器 | `firewall_interface_traffic`（instance + ifIndex，1 m rate） | B1 实现（模板单测）；WAN 定容 B2 |
| `player-ping` | Blackbox icmp | 2 s | 选手目标（静态或发现） | **`instance`（= 地址）**，另 `ip_last`、file_sd 标签 `team`/`seat`/`network`/`switch` | `probe_success` 等 | 选手模板 | B3 实现 |
| `custom-ping` | Blackbox icmp | 2 s，超时 2 s | Ping 页添加的目标 | **`target_ip`**；`instance` = `custom_id` | `up`、`probe_success`、`probe_icmp_duration_seconds` | Ping 模板 | B1 映射（B3） |
| `unifi` | Unpoller `v2.15.3` | 5 s | 控制器 | 控制器名、AP 名/MAC（非设备绑定） | `unifi_device_*` 等 | 无线适配 | 待证（真实标签需现场样本）；B2 |
| `blackbox-exporter` / `prometheus` | 自监控 | 全局 | 固定 | — | `up` 等 | System Health 外部组件 | B1 映射 |

SNMP Exporter（`prom/snmp-exporter:v0.26.0`）：`snmp.yml` 只定义 `if_mib`（ifTable、ifXTable，`max_repetitions` 25，`retries` 0，`timeout` 2 s）；其余 module 在 `snmp-modules.yml`。认证为 **SNMP v2c community**，没有 SNMPv3 的使用证据。

2.3.0 起 V2 独立部署另带 [somnus-snmp](../../probe/snmp/README.md)，回答同样的 module，指标名和标签不变；管理员在系统健康页切换后，表中 SNMP Exporter 各 job 改问它，间隔和目标不变。2.3.2 起 V2 采集器自己读的内容（接口、序列号、部件、堆叠、光模块、LLDP/CDP、MAC、ARP、外网口、温度、风扇、电源、PoE）随同切换，间隔、请求和结果不变。

`infra-switch-ifmib` 用自己的 `switch_port` 模块，每 30 s 只 walk `ifAdminStatus` 和 `ifOperStatus` 两列，流量、错包、丢弃、速率和计数中断时间只用 GET 读在用端口（`ifOperStatus` 为 1），不再走整张 ifTable、ifXTable 和 `if_stack`。指标名、类型与上游 `if_mib` 一致；2.2.6 起序列不带 `ifName`、`ifDescr`、`ifAlias` 标签，按 `ifIndex` 认接口，V2 读取时把升级前后两段接成一条。断开端口没有计数样本，页面写“未连接”或“—”，不填 0。LAG 归属由 V2 采集器每 5 分钟自己读取（`ifmib`/`lag` 能力），Prometheus 不再重复采。每台填了或扫到的交换机都采这个任务，拓扑页据此显示任意端口的通断、流量和错包；24 口交换机 9 口在用时，每次约 250 个值（原约 650 个，模拟）。

**没有 DNS 探测模块**：域名按 A 记录解析后，以 ICMP 探测解析结果。

## 2. 专项 SNMP

| 用途 | OID / MIB | V2 适配器 | 状态 |
| --- | --- | --- | --- |
| 交换机准入：身份与分类 | sysDescr、sysObjectID、sysName、sysServices（GET） | `snmp` 身份采集（`system`） | B1 实现 |
| 确认多成员堆叠 | `cswSwitchNumCurrent` walk | `snmp` `stackwise` | B1 实现；现场能力待证 |
| 骨干邻居 | LLDP：lldpLocPortDesc、lldpRemSysName、lldpRemPortId、lldpRemPortDesc；CDP：cdpCacheAddress、DeviceId、DevicePort；ifName、ifOperStatus、sysName | `snmp` `lldp` / `cdp` → 邻居证据 | B1 实现 |
| LAG 归属 | ifStackStatus、pagpGroupIfIndex、dot3adAggPortAttachedAggID、dot3adAgg(Port)ActorAdminKey | `snmp` `ifmib` LAG 关系 → `Interface.LagParent` | B1 实现 |
| 服务器挂接、选手机位（共享 FDB） | ipNetToMediaPhysAddress（网关 ARP）、dot1qTpFdbPort、dot1dTpFdbPort、dot1dBasePortIfIndex、dot1qVlanFdbId、ifAlias、ifOperStatus | `snmp` `fdb` → 有界 FDB 缓存 | B1、B3 实现 |
| ISP 网关发现 | ifDescr、ifName、ifAlias、ipAdEntIfIndex/NetMask、ipCidrRoute 默认路由下一跳/ifIndex、ipRoute 回退 | `infra.DiscoverWAN` | B2 实现 |

Stack 来自 CISCO-STACKWISE-MIB。ENTITY-MIB 的读取已实现，但所有型号的能力保持 **Unknown**（见设备能力矩阵）。

## 3. 身份、时间与缺样语义

| 方面 | 规则 |
| --- | --- |
| 设备身份 | 只经 B0 Observation Intake 与身份确认；名称不建立身份 |
| 时间 | `observed_at` 为该次采集完成时刻；`received_at` 由 Intake 写入；查询求值时刻与样本时刻分开（B0） |
| 重启 | sysUpTime 回退区分重启、32 位回绕与无法判断（`snmp` epoch 判定，见采集合同） |
| 缺样 | 超时、部分 walk、空表、不支持、解析错误分别表示；超时或部分 walk 从不表示端口消失 |
| 计数器 | `counter` 包显式区分正常、reset、回绕（仅 32 位）与重启，缺样不补 0 |

## 4. 待证清单（现场证据缺口）

* 各现场 `display_name`、`target_ip`、`job` 的真实取值（含发现文件 file_sd 的实际内容）。
* 各型号对 LLDP/CDP/Q-BRIDGE/ENTITY/StackWise 的实际支持、行数与响应时间；GETBULK 的实际负载。
* SNMPv3：无证据，不启用。
* Unpoller 指标与 AP 身份的真实标签。
* Hillstone 固件的 HA 状态枚举实际取值。
* WatchGuard 真机：备机的管理地址是否应答 SNMP；内存（UCD-SNMP-MIB）在各 Fireware 版本是否都有；`sysUpTime` 是整机还是 SNMP 服务的运行时间。

## 5. 设备 / MIB 能力矩阵

B1 的 SNMP 采集按能力分节（`system`、`ifmib`、`lag`、`entity`、`stackwise`、`lldp`、`cdp`、`fdb`），每节独立给出 complete / empty / unsupported / truncated / timeout / error / parse_error。下表只记录**已有证据**；没有现场证据的一律 Unknown，不由型号名推断。

| 设备 / 来源 | system | ifmib | lag | entity | stackwise | lldp | cdp | fdb | 证据 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 合成 Cisco 堆叠（`fixtures/v2/b1-snmp/synthetic-cisco-stack`） | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | snmpsim 1.1.7 与进程内代理逐项一致（`TestRealSNMPSim`） |
| 合成 Cisco 接入（`synthetic-cisco-access`） | 支持 | 支持 | 支持 | 支持 | 无（unsupported） | 支持 | 支持 | 支持 | 同上 |
| 合成 Hillstone（`synthetic-hillstone`） | 支持 | 支持 | — | — | 无 | 无 | 无 | — | 同上 |
| net-snmp snmpd（Linux 主机 MIB） | 支持 | 支持 | — | — | unsupported | unsupported | unsupported | — | `TestRealSnmpd` |
| 去标识 Cisco 2960X / 3850 / C1000 walk | 无样本 | 部分列 | 2960X：PAgP / LACP 父口可解析（ifType 为测试补充） | 无样本 | 无样本 | 仅 3850 有片段 | 仅 3850 有片段 | 仅 3850 有片段 | `fixtures/v2/cisco` 文本 walk；只证明字段形状，不证明设备能力 |
| 任何真实现场型号 | Unknown | Unknown | Unknown | Unknown | Unknown | Unknown | Unknown | Unknown | 待证（D1 现场证据） |

SNMPv3：UNVERIFIED，B1 配置只接受 v2c。合成夹具使用 sysObjectID `.65535`、文档 MAC 块 `00:00:5e:00:53:xx` 与 TEST-NET 地址，不代表任何真实设备。

## 6. B3 监控域来源

| 来源 | 消费者 | 读取方式 | 状态 |
| --- | --- | --- | --- |
| Blackbox ICMP job（`infra-*-ping`、`infra-ap-ping`、`player-ping`、`custom-ping`） | `internal/ping`（B3-1） | 每个 job 一次原始样本读取（按地址正则集合，服务端模板），结果按 job 的地址标签归属 | B3 实现 |
| Ping 页添加的目标 | `internal/ping` 自定义目标与 DNS 代次（B3-2，迁移 0012；端点修订窗口迁移 0014） | SQLite 保存目标与解析窗口；DNS 直接查询配置的解析器 | B3 实现 |
| Ping 历史 | `ping.Historian`（B3-3） | 原始与聚合均读原始样本 `QueryRawSamples`（聚合按 ≤ 15000 个探测分块，同一有效性定义，B3-R03），模板绑定 job + 地址 | B3 实现 |
| 共享 FDB 缓存（B1） | `inventory.ClassifyFDB`（B3-4） | 一次读事务按观测时刻判定身份、ifIndex 窗口、端口角色、VLAN、连续性强度 | B3 实现 |
| 选手座位 | `internal/players`（B3-5） | 静态目标 + IP-MIB ARP（有线：IP→MAC→FDB 证据→ifAlias `team X-Y` 座位端口；无线：ARP 与有线 MAC 配对，不做 AP 定位）+ `player-ping` 结果；座位绑定迁移 0014。ifAlias 任意位置匹配（team 1–999、seat 1–99）；已知非 up 的座位端口跳过；golden：`fixtures/v2/b3-players/dynamic-golden.json` | B3 实现（B3-R04 `arp_fdb`；B1 采集关闭时 `static_only`） |
| LLDP / CDP 邻居证据 | `internal/topology`（B3-6，迁移 0013） | SQLite `links` / `link_evidence`；变更日志与检查点 | B3 实现（骨干；AP 退役） |
