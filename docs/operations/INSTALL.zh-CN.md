# Somnus 安装与运维手册（简体中文）

[English](INSTALL.en-US.md)

本手册适用于 Somnus 离线安装包（`somnus-<版本>-linux-<amd64|arm64>.tar.gz`）。程序、服务和目录都叫 `somnus`（2.3.1 及以前叫 `monitor-v2`，升级时自动改过来，见第 8 节）。

## 1. 离线组件

安装包面向空白主机，不依赖 Docker，已内置全部固定版本、经 SHA-256 校验的组件：

- `somnus`、`somnus-soak`（CGO_ENABLED=0 静态二进制，已内嵌前端）
- Prometheus `3.17.0`（含 `promtool`，监听回环并启用 `--web.enable-lifecycle`）
- `somnus-probe`（Ping、TCP 和网页检测，本仓库 `probe/` 编译，服务只有 `CAP_NET_RAW` 一项权限）
- SNMP Exporter `0.26.0`（加载随包附带的 `snmp/upstream.yml`、`snmp/modules.yml` 与 `snmp/auth.yml`）
- `somnus-snmp`（自己的 SNMP 采集程序，本仓库 `probe/snmp` 编译，服务没有任何特权）；和 SNMP Exporter 一起安装，由哪个采集在系统健康页选，见第 12 节

## 2. 前提条件

- Linux `amd64` 或 `arm64`，`systemd`、`bash`、`sha256sum`、`flock`、`runuser`、`useradd`、`curl`。`iperf3` 已随包内置，无需系统包。
- 安装阶段完全离线，不访问外网。
- 网页（监听地址 `listen`）：新装默认 `0.0.0.0:8088`，现场电脑和大屏打开 `http://服务器IP:8088`。查看不用登录，点“管理”才登录。端口已被其他程序占用时，安装脚本会先检查并停下。
- Prometheus（`127.0.0.1:19090`）、somnus-probe（`127.0.0.1:19115`）、SNMP Exporter（`127.0.0.1:19116`）、somnus-snmp（`127.0.0.1:19117`）和丢包计数（`127.0.0.1:19120`）都只绑定回环地址，别的电脑连不上。
- 网页是 http，不加密：同一网络里能抓包的人可以看到登录密码、会话，以及在页面上填写的团体字和 UniFi 密码。只在现场内网使用，不要把 8088 端口发布到公网；远程访问走 VPN。系统防火墙开着时要放行该端口，安装脚本会打印命令但不会代为修改。

## 3. 校验与安装

```bash
sha256sum -c SHA256SUMS-<版本>
tar -xzf somnus-<版本>-linux-amd64.tar.gz
cd somnus-<版本>

sudo ./deploy/install.sh
```

安装脚本执行流程：

1. 检查包内 `SHA256SUMS` 并防路径穿越，校验不通过立即中止。
2. 在 `/var/lib/somnus/.deploy.lock` 上获取排他 `flock`，防止并发安装/升级/回滚冲突。
3. 校验 Prometheus / somnus-probe / somnus-snmp / SNMP Exporter 二进制均存在（缺件即阻断）。
4. 创建 `_somnus` 系统用户及目录：`/opt/somnus/releases/<版本>`、`/etc/somnus`（0750）、`/var/lib/somnus`（0700）。
5. 仅当配置不存在时生成初始配置：`/etc/somnus/config.json`（回环 Prometheus `http://127.0.0.1:19090` 与独立 target 目录 `/var/lib/somnus/targets/{custom,players,infra,snmp,ap}`）；同时生成 `ping.json`、`infra.json`、`prometheus/prometheus.yml`、`prometheus/somnus.rules.yml`、`snmp/{upstream.yml,modules.yml,auth.yml}`（`auth.yml` 权限 `0600`），并用 `promtool check rules/config`、`snmp_exporter --dry-run` 做静态校验。
6. 在服务停止状态下执行数据库迁移与只读 `somnus schema-check`，安装 5 个 systemd 单元，确认就绪，并记录至 `/var/lib/somnus/deploy.log`。
7. 还没有管理员时，在终端里提示创建 `admin`：自己输密码（至少 12 位），或直接回车自动生成一个，只显示这一次，不写入任何文件或日志。没有默认密码。
8. 打印要打开的网址。

> 注意：新装默认使用占位 SNMP community（`/etc/somnus/snmp/auth.yml` 中的 `CHANGE_ME_SNMP_COMMUNITY`）。真实团体字在配置页填；飞书在配置页勾上“发到飞书群”才会发，默认不勾。

首次接入设备：

1. SNMP 团体字：登录后在「管理 → 交换机和服务器」填一次即可，身份清点和指标采集都用它（防火墙默认用同一个；不同时在「更多 → 高级 JSON」的 `collection.credentials` 加 `snmp-firewall`，并把防火墙 target 的 `credential` 改成它）。它加密保存在配置里，另写一份给 SNMP Exporter（`/var/lib/somnus/snmp/auth.yml`，`0600`），somnus-snmp 由 Somnus 直接在内存里给，不写文件，都无需重启。也可以沿用文件方式，页面填了的以页面为准：把 `/etc/somnus/snmp/auth.yml` 中的占位 community 改为现场值，然后 `sudo systemctl restart somnus-snmp-exporter`。
2. 设备身份清点（安装默认 `collection_enabled: true`，`/etc/somnus/collection.json` 初始为空）：每个 community 写入单独文件（例如 `/etc/somnus/snmp/community-core`，属主 `_somnus`，权限 `0600`），在 Workspace 配置的 `collection` 段引用 `community_file`。需要强身份的设备应声明 `entity` 能力（读取 ENTITY-MIB 机箱序列号）；设备首次以弱证据（provisional）入库后再出现序列号，会进入人工身份复核，不会自动合并。
3. 浏览器登录后新建一个赛事（只填名称），在「管理」的五页里填交换机、防火墙、线路、服务器、UniFi 和飞书，点「保存并应用」就开始监控。
4. iPerf3：发布包内置固定版本静态 `iperf3`（`/opt/somnus/current/bin/iperf3`，服务 PATH 已包含），离线可用。

常用选项：`--prefix`、`--etc`、`--data`、`--listen`、`--prom-listen`、`--probe-listen`、`--snmp-listen`、`--somnus-snmp-listen`、`--ping-listen`、`--dry-run`。

安装时没在终端里（例如自动化脚本）就不会提示创建管理员，之后用下面任一方式补上：

```bash
# 再运行一次安装脚本，会提示创建（已装好的内容不变）：
sudo /opt/somnus/current/deploy/install.sh

# 或者直接创建（密码从标准输入读取；已有管理员时拒绝）：
sudo -u _somnus /opt/somnus/current/bin/somnus first-admin -config /etc/somnus/config.json -username admin
```

改自己的密码：登录后点右上角的用户名。忘了密码，在服务器上重设（新密码从标准输入读取，至少 12 个字符；这个账号会在所有地方退出）：

```bash
sudo -u _somnus /opt/somnus/current/bin/somnus user-password -config /etc/somnus/config.json -username admin
```

更改网页的监听地址（会重启 `somnus`，其他配置不变）：

```bash
sudo /opt/somnus/current/deploy/install.sh --listen 0.0.0.0:8088
```

## 4. 配置要点

`/etc/somnus/config.json` 为单个 JSON 对象，严格拒绝未知字段：

| 字段 | 说明 |
| --- | --- |
| `listen` | 网页的 `IP:端口`。新装为 `0.0.0.0:8088`（服务器所有地址），也可以只写一个网卡地址。 |
| `allowed_hosts` | 默认空：只接受用 IP 或 `localhost` 打开。要用域名打开，就把域名和仍要使用的 IP 都写进来。 |
| `secure_cookies` | 默认 `false`。只有前面有 https 反向代理时才设 `true`；直接用 http 打开时设了会登录不上。 |
| `notifications_enabled` | 不写即可：发不发由每个 Workspace 的飞书页决定，默认不发。写成 `false` 是服务器急停，页面勾了也不发（投递记录为 `suppressed_disabled`），飞书页会写明。 |
| `internet_probe_targets` | 判断外网是否断开的公网 `IP:端口` 列表，默认 `["223.5.5.5:53", "119.29.29.29:53"]`，另外总会检查飞书和 Lark 本身；只在真实发送通知时使用。全部连不上约 15 秒判为断网：期间不发卡片，恢复稳定 20 秒后每个 Workspace 只发一张汇总卡（断开、恢复、时长、还没恢复的对象）。经代理访问飞书时不启用；设为 `[]` 关闭。 |
| `prometheus_url` | 回环地址的 Prometheus URL。 |
| `ping_infra_target_dir` / `infra_snmp_target_dir` | 基础设施 ICMP 与 SNMP `file_sd` 输出目录，必须互不重叠。 |
| `infra_ap_target_dir` | AP 的 Ping 目标目录，默认 `/var/lib/somnus/targets/ap`。页面“无线”里填好 UniFi 后，AP 自动写进这里。 |
| `ping_enabled` / `infra_enabled` / `collection_enabled` | 采集与计算开关，安装后默认全部开启。 |

### 4.1 赛事显示设置与快速生效

赛事名称、战队名称和大屏上的队伍位置属于“显示设置”，在控制台 **管理 → 赛事和选手** 修改，保存并应用后马上生效，无需重启任何服务。

- **赛事名称**：只填一处，在“赛事和选手”最上面，仅管理员可改。保存时同时改 Workspace 名称（大屏和控制台用）和 `basics.event_name`（飞书卡片和机器人命令用），两边始终一样。控制台标题、Workspace 列表、赛事页和大屏同步更新，浏览器标签名固定为 Somnus；Workspace ID、历史数据、设备绑定和权限不变。
- **战队名称**：显示用元数据，按固定 Team 数字编号映射。未填写时显示 `TEAM 01` 等默认标题。名称不参与选手身份、采集标签和历史数据，改名不会重新分配座位或 IP。
  - 直接填在站位上，清空就恢复默认标题。
  - 批量导入：每行 `编号,名称`，也可从 Excel 直接粘贴两列（Tab 分隔），或选择 UTF-8 CSV 文件（≤64 KB）。编号可带前导零（`02` 视为 2），必须属于当前布局。
  - 未知、重复、越界编号，空名称，超过 48 个字符，控制字符，以及以 `= + - @` 开头的名称都会逐行报错；有任何错误时整批不写入。导入只覆盖列出的编号，其余名称保持不变。
- **物理排列**：调整 Team 编号在大屏上的位置，必须覆盖当前布局的全部编号，不重复不遗漏，可一键恢复布局默认顺序。排列与名称互相独立：移动位置不改变名称，改名不改变位置。

生效级别由服务端根据变更内容判定，不接受客户端自报：

| 级别 | 内容 | 生效方式 |
| --- | --- | --- |
| 显示（L1） | 赛事名称、战队名称、同一布局内的队伍位置、大屏语言 | 不重启任何运行模块；已打开的大屏通过实时推送更新（实测约 1 秒）。不改写采集目标文件，不中断 SSE。 |
| 业务（L2） | 布局（队伍数/座位范围变化）、ISP、游戏服务器、选手网段、VLAN、监控目标等 | 只更新受影响的运行模块（例如游戏服务器只触发 infra 模块），通常数秒内完成。 |
| 系统（L3） | 版本升级、安装目录、监听地址/端口、底层组件 | 按第 8 节升级或服务管理流程处理。 |

提交带 `expected_revision`，并发冲突返回 409；相同 `request_key` 重复提交返回同一操作。提交后服务异常重启时，已提交的版本在重启后继续生效，已打开的页面自动恢复。

游戏服务器在 **管理 → 交换机和服务器** 的服务器表中添加、修改和删除（名称 + IP）。大屏只显示探测端到服务器的 ICMP RTT、平均值、丢包和趋势，不代表游戏客户端实际延迟。

选手断线宽限期（默认 300 秒，0–3600）在 **管理 → 赛事和选手** 中调整，普通赛事无需修改。

### 4.2 WatchGuard 防火墙

在防火墙上开启 SNMP，页面填法和其他防火墙相同，品牌自动识别。

1. Fireware Web UI 打开 **System > SNMP**（Policy Manager 为 **Setup > SNMP**），版本选 **v1/v2c**，填写团体字并保存。
2. 新建防火墙策略，类型选 Packet Filters 里的 **SNMP**：From 只填监控服务器 IP（Host IP），删除默认的 Any-Trusted；To 填 **Firebox**，删除默认的 Any-External。
3. FireCluster 双机：给每台成员设置各自的管理 IP（Interface for management IP address）。页面“外网和防火墙”里，虚拟 IP 填两台共用的接口地址，成员填各自的管理 IP。监控服务器与管理 IP 最好在同一网段，备机可能不应答其他网段。
4. 外网线路的接口按物理名选择，如 `eth0`。

读到的数据：CPU（1 分钟平均）、内存（系统缓存不计入已用）、主备角色、接口流量和通断。备机不应答 SNMP 时，主备状态从主机读取，备机的 CPU、内存和接口无数据。目前只用模拟设备测试过，第一次接真机请核对这些数值与防火墙自己的页面是否一致。

检查能否读到（在监控服务器执行，`<团体字>` 和 `<防火墙IP>` 换成实际值，需安装 `snmp` 软件包）：

```bash
snmpget -v2c -c '<团体字>' <防火墙IP> 1.3.6.1.4.1.3097.6.3.77.0 1.3.6.1.4.1.2021.4.5.0 1.3.6.1.4.1.2021.4.27.0 1.3.6.1.4.1.3097.6.6.1.0
```

依次为 CPU（除以 100 为百分比）、总内存（KB）、可用内存（KB）、是否启用 FireCluster（1 为启用）。

## 5. 告警、飞书外发边界与不确定态处理

- 分类独立：基础设施、AP ICMP、AP 控制器状态互不混同。AP 控制器连续 2 分钟连不上才告警，不受页面掉线秒数影响；这期间 AP 掉线仍按 Ping 告警：控制器断开多久都用最后一次读到的 AP 名单，监控重启后也在；控制器恢复后换成新名单。AP 连续断开满 30 秒才告警，不受页面掉线秒数影响：换信道、下发配置会断约 20 秒；不满 30 秒的页面照常显示掉线，并记在“诊断 → 告警与通知”，不发飞书。新 AP 上线后 5 分钟内断开，满 2 分钟才告警。AP 换信道、重启、升级固件也记在那里，来自定时读取的 AP 清单，不读 UniFi 系统日志；发过掉线告警的，恢复卡写明原因，没读到不写。恢复耗时从断开算到重新 Ping 通，不含确认等待。选手掉线不告警，仅赛事大屏显示。
- 持续 `sustain` 触发、`recover` 恢复，Unknown/Stale 不计入恢复并在超限后撤回；Webhook 仅限官方飞书/Lark HTTPS 域名，脱敏展示与审计。
- **用哪个发**：填了机器人 Webhook 就用 Webhook 发；没填、但打开了飞书应用（App ID、App Secret、群名），告警也由这个应用发到它所在的群，不用另建群机器人。
- **发送前栅栏与租约调度**：投递调度受并发上限、原子 lease 认领及恢复机制保护；每次真实 HTTP 外发前再次核验 Workspace 生命周期状态/代数（否则标记 `suppressed_lifecycle`）与发送目标（Webhook，或应用加群）的 SHA-256 指纹（变更则标记 `suppressed_target_changed`）。
- **一个飞书应用只给一套监控用**：同一个应用（App ID）不能同时给两套监控用，否则按钮和命令会被另一套收走，例如翻页提示“页码无效”。
- **发送和重发**：每张卡片单独建立连接，外网线路切换后不会发到已失效的旧连接上。没发出去的卡片（连不上、被限流）在 10 分钟内一直重试，恢复卡排在掉线卡后面。已发出但没等到回执的（超时、连接中断、程序重启）也会重发：用飞书应用发送时带同一个 `uuid`，飞书 1 小时内只显示一张；自定义机器人没有去重，最多重发 2 次，偶尔会重复一张，仍没有回执的记为 `uncertain`。测试通知不自动重发。
- **没有可 Ping 网关的外网线路**：PPPoE、内网地址等线路没有网关，或网关从不回应 Ping 时，按防火墙接口断开告警。接口没断、只是拨号断开时发现不了；在“外网和防火墙”填写运营商网关并能 Ping 通后，就按网关判断。
- **线路断开时的带宽告警**：外网线路断线告警发出后，这条线路的带宽超限告警直接结束，不发“带宽恢复”；线路恢复后再次超限会重新告警。
- **多台同时断开**：设备、AP 和选手的卡片会等 5 秒；期间达到 5 个，合并成一张汇总卡片，恢复时也一样。外网线路和 AP 控制器的卡片不等待、不合并。事件列表里仍然逐条记录。

## 6. 备份和删除赛事

- **实例全库备份（认证+加密）**：
  - 创建：`somnus backup-create -config ...`
  - 校验：`somnus backup-verify -config ... -dir <目录>`
  - 隔离恢复：`somnus backup-restore -config ... -dir <目录> -target <新路径>`
  - 密钥位于 `/var/lib/somnus/keys`，异机保存备份必须同时安全备份密钥目录。
- **删除赛事**：管理员在“管理 → 赛事”先停用，再点“删除”并输入赛事名确认。确认后，配置、账号密码和团体字、飞书设置、设备和拓扑、告警和事件、流量和延迟历史在后台分小批清除，不影响其他赛事采集和告警；中途重启会继续清。不能恢复，最后一个赛事不能删。
  - 仍保留：操作记录（谁、何时删除）、赛事编号（不再使用）、已处理的设备身份确认记录，页面上都看不到。
  - 仍含旧数据：之前做的备份，需要自己删；Prometheus 原始采样到保留期限后自动清除，新赛事读不到。

## 7. 采样与采集配置

采样间隔在 `/etc/somnus/prometheus/prometheus.yml`：外网线路网关 1 秒，其他 Ping（含 AP）2 秒，SNMP 10 到 600 秒。检查并重新加载：

```bash
sudo /opt/somnus/current/deploy/scrape-profile.sh plan
sudo /opt/somnus/current/deploy/scrape-profile.sh apply
```

`apply` 先执行 `promtool check rules/config`，再调用回环 Prometheus `/-/reload` 热加载。

## 8. 升级、预停机校验与分级回滚

所有升级与回滚脚本均持有 `.deploy.lock`，在调用 `systemctl stop` **之前**完成严格校验与隔离预恢复：

```bash
# 在新包解压目录执行升级：
sudo ./deploy/upgrade.sh
```

1. **停服前只读校验与在线备份**：用新版二进制只读运行 `somnus schema-check` 验证可兼容（绝不提前建库、WAL 或 SHM），接着在线创建并校验加密备份。任何失败均不停止运行中的服务。
2. 停止服务（先 Prometheus，后 Exporter），迁移数据库并校验新 schema 与规则，更新单元并按配置中真实的 `effective_listen` 轮询 `/readyz`。
3. 升级不改网页监听地址。要一起改：`sudo ./deploy/upgrade.sh --listen 0.0.0.0:8088`。升级失败或回滚时恢复成原来的地址。
4. 从 2.2.8 及以前升级时，Blackbox 服务停用并移除，由 `somnus-probe` 接替，地址和历史曲线不变；回滚到这些版本时换回 Blackbox。
5. 从 2.2.9 及以前升级时，增加 `somnus-snmp` 服务（somnus-snmp），采集仍由 SNMP Exporter 做，切换由管理员在页面上决定；回滚到这些版本时自动回到 SNMP Exporter，不用先切回。
6. 从 2.3.1 及以前升级时，Prometheus 从 2.53 换成 3.17，曲线数据改放 `/var/lib/somnus/prometheus-v3`，升级前的曲线一并带过去：
   - 原来的 `/var/lib/somnus/prometheus` 原样保留，回滚后接着用，所以回滚后有升级前的曲线，没有升级后的那一段。Prometheus 官方不支持 2.53 读取 3.x 写过的数据。
   - 已写完的数据块两边共用（硬链接），只复制最近几小时，停服时间增加几秒。数据目录单独挂载、不支持硬链接时整份复制，停服时间看硬盘快慢，10 GB 一般几分钟。
   - 停服前检查剩余空间，要够再放一份现有曲线数据，不够就停在升级前，服务照常运行。停服后复制失败时自动启动旧版本。
   - 回滚后再次升级，两边的数据块合在一起；上次新版本停止前最近约 3 小时没写成数据块的部分不带过去。
   - 下一次升级成功后，旧目录随旧版本一起删除。磁盘紧张、确定不再回滚时可以提前清空：`sudo find /var/lib/somnus/prometheus -mindepth 1 -delete`（只清空，不要删目录本身）。
7. 从 2.3.1 及以前升级时，名字统一改成 `somnus`，不用手动搬：
   - 停服后改名，不是复制：`/opt`、`/etc`、`/var/lib` 三个目录，5 个服务（开机启动、`.service.d` 里自己加的设置一起搬），系统账号和组（改名为 `_somnus`，编号不变，文件权限不变），主程序 `bin/somnus`，数据库 `somnus.db`（以前 `monitor.db`），规则文件和采集目标文件。旧服务停用并删除，不会两套一起运行。
   - 配置随之改名：`ping.json`（以前 `monitor.json`），`config.json` 里 `ping_*` 各项（以前 `monitor_*`），环境变量 `SOMNUS_*`（以前 `MONITOR_*`）。写在别处的旧环境变量仍能读到。
   - `/var/lib` 里的目录单独挂载了磁盘时，磁盘仍挂在原来的位置，新目录名指向它，`/etc/fstab` 不用改。
   - 中途断电或失败：没到启动新版本这一步就自动改回旧名字；断电后按提示运行新包里的 `rollback.sh`，改名做到一半也能改回。
   - 升级结束时列出新名字，并指出 `/etc` 里还写着旧名字的文件（定时任务、sudo、日志切割、防火墙规则等），这些要自己改。自己写的命令和脚本也要换成新名字。
   - 升级时已经打开的页面和大屏还在用旧地址取数据，新版本照常回答，不用重新打开。登录状态不保留，管理员需重新登录一次。
   - 自己指定过 `--prefix`、`--etc`、`--data` 时，这些目录不改名，以后的命令照旧带上。
8. 新版本运行正常后清理旧文件：`/opt/somnus/releases` 只留当前版和上一版，升级前备份留最近 3 份，`/opt/somnus-packages` 里旧安装包删除；手动做的备份和其他文件不动。退回更早的版本需重新下载对应安装包。

分级回滚：

```bash
# 仅回滚程序（数据库结构没变时）：
sudo /opt/somnus/current/deploy/rollback.sh --level program

# 回滚数据并可附带回退至上一程序版本：
sudo /opt/somnus/current/deploy/rollback.sh --level data --backup <备份目录> --with-program
```

- `--level program` 在**停服前**先对现有库执行只读 `schema-check`，若当前 schema 高于目标版本则当场拒绝而不中断在服进程。
- `--level data` 在**停服前**完成 `backup-verify`、向同文件系统兄弟临时目录隔离 `backup-restore` 以及 `schema-check`；全部通过后才停服，并将现用 `somnus.db*` 完整移入 `/var/lib/somnus/pre-rollback-<时间>/`（绝不删除）后再切换。
- 从 2.3.2 退回 2.3.1 及以前：数据库结构变了，只能用 `--level data --with-program`。服务名、目录和账号自动改回旧名字。升级后改的配置、新增的告警和日志记录不在退回后的库里（留在 `pre-rollback-<时间>/`），升级后那一段曲线也不显示。已打开的页面和大屏会自动重新加载。
- 从备份恢复的数据先不往飞书发：旧数据里可能勾着发送。到飞书页点“开始发送”后才恢复，重启不影响。

### 磁盘和服务器时间

- 磁盘剩余不足一成（最少 1 GiB，最多 5 GiB）时，系统健康页标黄，飞书发告警。Prometheus 历史数据保留 30 天，最多占 10 GB，超过时先删最早的。
- 服务器时间往回调超过 20 秒时，监控自动重启 Prometheus；往回调超过 2 分钟时，监控程序自己也重启一次，并把已存的时间一起校正，约半分钟恢复。调整前那段时间的曲线可能有错位。
- 时间偏快超过 26 小时不自动校正，系统健康页写明原因。

## 9. 卸载

```bash
# 默认仅移除程序与全部 5 个 systemd 单元，保留配置、数据库和密钥：
sudo /opt/somnus/current/deploy/uninstall.sh

# 彻底清除（必须全部满足：外部已校验备份 + 本机主机名确认，并先导出 .keys 旁路副本）：
sudo /opt/somnus/current/deploy/uninstall.sh --purge-data --backup <数据目录外的备份> --confirm-host "$(hostname)"
```

## 10. 稳定性验收（`somnus-soak`）

`somnus-soak` 默认 **fail-closed**：一旦 `-mode` 所需监控端/Prometheus/认证凭据或对比证据缺失、采样中断或出现未解释重启，将输出 `incomplete_evidence` 并返回**非零退出码**。

```bash
# 口令从环境变量或文件提供，才能同时核验 /live、SSE /stream 与 Prometheus：
SOMNUS_SOAK_PASS='...' /opt/somnus/current/bin/somnus-soak \
  -mode standalone \
  -url http://127.0.0.1:8088 \
  -prom-url http://127.0.0.1:19090 \
  -config /etc/somnus/config.json \
  -data-dir /var/lib/somnus \
  -workspace <WorkspaceID> \
  -username admin \
  -password-env SOMNUS_SOAK_PASS \
  -pid "$(systemctl show -p MainPID --value somnus)" \
  -duration 72h \
  -out <新输出目录>
```

关键核验项：

- 通过 `/proc/<pid>/stat` 启动时间与命令行检测进程重启（`pid_restarts`）；
- 记录最大采样间隔（`max_sample_gap_seconds`）及显式 SQLite 读取错误（`db_read_errors`）；
- Prometheus 新鲜度按每个目标自身的采集间隔判断（`/api/v1/targets` 的 `lastScrape` 与 `scrapeInterval`；超出自身间隔 `-max-prom-stale`（默认 30s）即失败，600s 的 SNMP 任务在 290s 时不算过期）；任何 `up=0` 目标都判失败，除非用 `-expect-down job/instance,...` 逐个点名（报告分别列出 `prom_expected_down` 与 `prom_unexpected_down`，不提供笼统豁免）；
- RSS、Heap、FD、Goroutine 的增长在 `-warmup`（默认 10m）之后判断，并以窗口最大值比较（各取预热后样本的前后各 1/10，报告字段 `resource_window_samples`），避免 GC 锯齿把单点读数误判为增长；冷启动后内存约 4 分钟才稳定，预热不得短于此；
- 结论取值：`passed_72h`（连续满 `-require` ≥72h）、`short_run_passed`（时长不足但证据齐全，**不构成** 72h 验收）、`self_test_passed`（仅证明工具本身，永不作为验收结论）、`incomplete_evidence`、`failed`、`no_samples`；后三者 CLI 返回非零退出码；
- 只有 `/readyz` 连续通过不算验收：必须同时取得 Prometheus 目标与新鲜样本、`/live` 各域及 SSE 事件证据。

### 10.1 空白主机完整链路验收脚本

源码仓库附带 `tools/acceptance/standalone.sh`（CI `release` 作业在全新 Ubuntu runner 上以真实 systemd 运行）。它只在空白、可丢弃的隔离主机上执行（检测到已有 `/opt/somnus`、`/etc/somnus` 或 `/var/lib/somnus` 即拒绝）：安装离线包 → 断外网（iptables 仅放行回环）→ 用 net-snmp 与 snmpsim 模拟防火墙/核心交换 → 创建管理员与 Workspace → 配置设备并启用 → 验证真实 ICMP、Prometheus 采集与查询、SNMP IF-MIB、设备身份、Ping/Players/Infra/WAN/拓扑/赛事布局、历史、SSE 与浏览器页面、选手 2s/ISP 1s/Infra 2s 实际采样间隔 → 服务重启与冷启动后复验 → 探测程序被强行结束后自动恢复，停止时页面为未知且不告警 → SNMP Exporter 和 somnus-snmp 同时读取并对比、切换、切回 → `somnus-soak` 短时运行 → 升级与程序级回滚并确认 TSDB 样本不减少。证据为 JSONL（`report.jsonl`），最后一行 `acceptance.complete` 为 `ok: true` 才算通过。**禁止在公司服务器或生产主机运行。**

## 11. 排障常用命令

- 只读 schema 检查（不触碰 WAL/SHM）：`/opt/somnus/current/bin/somnus schema-check -config /etc/somnus/config.json`
- 服务状态与日志：`journalctl -u somnus -u somnus-prometheus -u somnus-probe -u somnus-snmp-exporter -u somnus-snmp`
- 本地就绪检查：`curl -s http://127.0.0.1:8088/readyz`
- 服务器上能打开、别的电脑打不开：先看系统防火墙有没有放行 8088，再看 `config.json` 的 `listen` 是不是 `127.0.0.1`
- 恢复与 WAL：`somnus recovery-status` / `somnus wal-status` / `/var/lib/somnus/deploy.log`

## 12. SNMP 采集程序：对比、切换、切回

2.3.0 起安装包带两个 SNMP 采集程序：SNMP Exporter 和自己的 somnus-snmp。升级后仍由 SNMP Exporter 采集，两个程序都在运行，没在用的那个不向设备发请求。

2.3.2 起 somnus-snmp 读全部内容：端口流量、CPU、内存、运行时间，以及接口、序列号、光模块、LLDP/CDP 邻居、MAC 表、ARP 表、温度、风扇、电源、PoE。没切换时后一部分由 Somnus 自己读。对比、切换、切回都是全部内容一起。

2.3.0 或 2.3.1 已切换过的，升级后端口流量等仍由 somnus-snmp 读，其余先由 Somnus 读；页面有“切换到 somnus-snmp”和“切换到 SNMP Exporter”两个按钮，再对比一次后切换。

位置：登录后「系统健康 → SNMP 采集程序」，只有管理员能看到。

1. **开始对比**：两个程序同时读所有设备，页面显示已对比设备数、数值数和不一致数。一般 5 到 10 分钟出结果，期间监控照常。
2. **看结论**：
   - “读数一致，可以切换”：所有设备都读够次数，没有不一致。
   - “读数不一致”：列出设备、指标和两边数值。先不要切换，把这一段截图发给维护人员。
   - “设备没有应答”：两个程序都读不到时不算不一致，先看设备 SNMP 是否正常。
3. **切换到 somnus-snmp**：几秒内生效，不用重启，曲线接着画；切换那一刻两次读取间隔不均匀，流量曲线约 2 分钟内可能偏低，之后正常，切回时也一样。对比一致后 48 小时内可直接切换；其间新增设备、更换地址或团体字的，页面列出这些设备，需重新对比（改名、删除设备不用）；没有对比过也能强制切换，页面会先提醒。
4. **切回 SNMP Exporter**：同一位置，随时可以，不需要先对比。

对比期间设备要多回答请求。模拟设备实测，每台每分钟请求数：

| 设备 | 只有 SNMP Exporter | 两个同时读 | 只有 somnus-snmp |
| --- | --- | --- | --- |
| Catalyst 9300 堆叠 | 88 | 132 | 46 |
| Catalyst 3850 | 58 | 90 | 30 |
| Catalyst 2960X | 25 | 40 | 13 |
| Catalyst 2960L | 16 | 26 | 9 |
| Catalyst 1000 | 25 | 36 | 11 |
| 山石防火墙（单机） | 319 | 388 | 69 |

表中不含 Somnus 自己读的内容；这部分两种读法请求数相同，对比期间约为平时两倍。

对比 24 小时后自动停止，也可以随时停止；切换后自动停止。

somnus-snmp 异常退出 1 秒内自动恢复；停止期间流量等 SNMP 指标没有新数据，邻居、MAC 和 ARP 停留在上一次读数，不算设备掉线。范围、数据格式和对比办法见 [probe/snmp/README.md](../../probe/snmp/README.md)。
