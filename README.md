# Somnus

面向赛事现场的网络监控系统，在浏览器中集中展示交换机、防火墙、外网线路、无线 AP 和选手终端的连通性、延迟、丢包与流量，并通过飞书发送告警。

Somnus 部署在单台 Linux 服务器上，不依赖 Docker，支持离线安装。

[下载](https://github.com/yikkrrtykj/somnus/releases/latest) · [安装与运维手册](docs/operations/INSTALL.zh-CN.md) · [更新记录](CHANGELOG.md) · [问题反馈](https://github.com/yikkrrtykj/somnus/issues)

> [!NOTE]
> 当前处于现场试运行阶段。首次用于正式比赛前，请按[现场验收清单](https://github.com/yikkrrtykj/somnus/issues/363)逐项确认。

## 目录

- [功能特性](#功能特性)
- [兼容设备](#兼容设备)
- [安装](#安装)
- [配置](#配置)
- [大屏展示](#大屏展示)
- [升级](#升级)
- [回退](#回退)
- [重置管理员密码](#重置管理员密码)
- [故障排查](#故障排查)
- [系统组成](#系统组成)
- [开发](#开发)
- [文档](#文档)

## 功能特性

- **基础设施监控：** 设备在线状态与中断时长，外网线路和业务 VLAN 流量，防火墙主备状态；设备详情包含端口流量、错包、温度和 PoE 供电。
- **赛事监控：** 按队伍和座位显示选手在线状态、延迟和丢包，支持 5v5、6 队和 64 人布局；同屏显示外网线路、游戏服务器和指定 Ping 目标。
- **延迟检测：** 支持 ICMP、TCP 端口和网页检测，提供历史曲线，最多同时对比 4 个目标。
- **网络拓扑：** 自动发现外网、防火墙、交换机和 AP 之间的连接关系，显示端口状态与流量。
- **故障分析：** 将告警、端口通断、连线变化和防火墙主备切换合并为时间线，支持导出证据包，生成故障报告和日报。
- **座位回看：** 选座位和时间，查看当时设备、接入口、上联、防火墙、外网线路和游戏服务器的延迟、丢包、流量和错包，以及同时段告警和交换机日志，可查最近 7 天。
- **诊断工具：** 按 IP、MAC 或座位查询端口，查看 DHCP 地址池和交换机日志，进行 iPerf3 测速，检查思科交换机配置。
- **飞书通知：** 设备、AP 和外网线路中断与恢复，带宽超限，CPU 和内存过高，DHCP 地址不足，交换机环路及电源、风扇异常，新设备上线；机器人支持网络、光功率和上联冗余巡检。
- **免登录查看：** 监控页面和大屏无需登录，支持手机访问和中英文切换；修改配置、查看故障报告和日报、DHCP 和交换机日志、测速及导出证据包需要登录。

## 兼容设备

| 类型 | 支持范围 |
| --- | --- |
| 交换机 | 思科 IOS / IOS XE；其他品牌支持标准 SNMP 接口数据，不含 CPU、内存等厂商专有指标 |
| 防火墙 | 山石网科、WatchGuard（Fireware），支持单台和主备部署 |
| 无线 | UniFi 控制器 |
| DHCP | 思科交换机（SSH 或 Telnet）、Kea |
| 通知 | 飞书、Lark，支持群机器人 Webhook 和飞书应用 |

## 安装

### 环境要求

- 使用 systemd 的 Linux 服务器，amd64 或 arm64 架构，例如 Ubuntu 24.04。
- 服务器可访问交换机、防火墙和 UniFi 控制器的管理地址。
- 服务器的 TCP 8088 端口（网页）和 UDP 514 端口（交换机日志）未被占用。

以下命令均以 **root** 用户执行。

### 1. 配置交换机

在交换机上启用 SNMP，并将日志发送到服务器。以下为思科 IOS 示例，请替换 `<团体字>` 和 `<服务器IP>`：

```text
configure terminal
snmp-server community <团体字> RO
logging host <服务器IP>
logging trap informational
end
write memory
```

### 2. 安装程序

根据服务器能否访问 GitHub，选择一种方式。

**在线安装**

以下命令下载最新安装包（约 73 MB），校验通过后开始安装。下载支持断点续传，中断后可重新执行。

```bash
url=https://github.com/yikkrrtykj/somnus/releases/latest/download
sum="$(curl -fsSL --retry 10 --retry-all-errors "$url/SHA256SUMS" | grep linux-amd64)" && f="${sum##* }" &&
dir="/opt/somnus-packages/$(echo "$sum" | cut -c1-12)" && mkdir -p "$dir" && cd "$dir" &&
for i in $(seq 100); do
  echo "$sum" | sha256sum -c --status 2>/dev/null && break
  curl -fL -C - --connect-timeout 15 --speed-limit 1000 --speed-time 30 -O "$url/$f" || sleep 3
done &&
echo "$sum" | sha256sum -c - && tar -xzf "$f" && cd somnus-*/ && ./deploy/install.sh
```

**离线安装**

在其他电脑上从 [Releases](https://github.com/yikkrrtykj/somnus/releases/latest) 下载 `somnus-<版本>-linux-amd64.tar.gz`，上传到服务器的 `/opt` 目录，然后执行（有多个版本时使用最新版本）：

```bash
cd /opt && f="$(ls somnus-[0-9]*-linux-amd64.tar.gz | sort -V | tail -1)" && echo "$f" && d="$(tar -tzf "$f" | head -1)" &&
tar -xzf "$f" && chmod 755 "$d" && cd "$d" && ./deploy/install.sh
```

> [!TIP]
> arm64 服务器请将命令中的 `amd64` 替换为 `arm64`。Releases 中的 Source code 为源代码，不能用于安装。

### 3. 设置管理员密码

安装过程中会提示为管理员 `admin` 设置密码，至少 12 位。直接按回车将自动生成密码，该密码仅显示一次，请妥善保存。

安装程序提示修改 `/etc/somnus/snmp/auth.yml` 时可忽略，SNMP 团体字在网页中配置。

### 4. 访问网页

安装完成后，在浏览器中打开 `http://<服务器IP>:8088`，进入 **管理** 页面，使用 `admin` 登录。未登录时可查看监控页面，但不显示 MAC 地址和序列号。

> [!WARNING]
> 网页使用 HTTP，传输内容未加密。请仅在现场内网使用，不要将 8088 端口开放到公网，远程访问请使用 VPN。

## 配置

首次登录后，填写赛事名称并点击 **新建赛事**，然后依次完成以下五个页面。点击 **保存并应用** 后配置生效。

| 页面 | 配置内容 |
| --- | --- |
| 赛事和选手 | 选择布局，填写队名，启用选手监控 |
| 外网和防火墙 | 填写防火墙地址，为每条外网线路选择接口并填写带宽，IP 和网关自动读取；未填写带宽的线路不会触发带宽告警 |
| 交换机和服务器 | 填写 SNMP 团体字和交换机地址，支持地址段，例如 `10.0.0.31-34`；游戏服务器、业务 VLAN 和 DHCP 也在此页配置 |
| 无线 | 填写 UniFi 控制器地址和只读账号；未使用 UniFi 时留空 |
| 飞书 | 启用 **发到飞书群**，填写群机器人 Webhook 或飞书应用信息；应用后可发送测试通知 |

选手座位根据交换机端口描述自动识别，格式为 `team 队伍-座位`，例如 `team 1-1` 表示 1 队 1 号位。

## 大屏展示

大屏无需登录，在展示电脑或手机的浏览器中输入地址即可打开：

| 大屏 | 地址 |
| --- | --- |
| 赛事 | `http://<服务器IP>:8088/event` |
| 基础设施 | `http://<服务器IP>:8088/infra` |
| Ping | `http://<服务器IP>:8088/ping` |

- **指定语言：** 在地址末尾添加 `/en` 或 `/zh`，例如 `/event/en`，仅对当前页面生效。
- **指定赛事：** 同时运行多个赛事时，添加 `?ws=<赛事编号>`，例如 `/event?ws=demo`。编号可在 **管理 → 更多 → 赛事列表** 中查看。
- **全屏显示：** 点击页面右上角的 **全屏**。
- **座位详情：** 在赛事大屏中点击座位，可查看最近 1 小时的延迟和断线记录。

## 升级

升级前会自动备份，现有配置和历史数据均保留。升级期间网页会短暂中断，已打开的大屏自动恢复；升级失败时自动恢复到原版本，无法自动恢复时会显示后续处理命令。

从 2.3.1 及以前升级到 2.3.2 时：

- 服务名、目录和系统账号自动改为 `somnus`，配置、数据和开机启动一并迁移，不需要手动操作。2.3.1 及以前版本的命令见[当时的说明](https://github.com/yikkrrtykj/somnus/blob/v2.3.1/README.md)。
- 会给回退保留一份旧曲线，需要与现有曲线数据（最多约 10 GB）相当的剩余空间，不足时不会开始升级。

**在线升级**

```bash
url=https://github.com/yikkrrtykj/somnus/releases/latest/download
sum="$(curl -fsSL --retry 10 --retry-all-errors "$url/SHA256SUMS" | grep linux-amd64)" && f="${sum##* }" &&
dir="/opt/somnus-packages/$(echo "$sum" | cut -c1-12)" && mkdir -p "$dir" && cd "$dir" &&
for i in $(seq 100); do
  echo "$sum" | sha256sum -c --status 2>/dev/null && break
  curl -fL -C - --connect-timeout 15 --speed-limit 1000 --speed-time 30 -O "$url/$f" || sleep 3
done &&
echo "$sum" | sha256sum -c - && tar -xzf "$f" && cd somnus-*/ && ./deploy/upgrade.sh
```

**离线升级**

将新版 `somnus-<版本>-linux-amd64.tar.gz` 上传到服务器的 `/opt` 目录，然后执行（有多个版本时使用最新版本）：

```bash
cd /opt && f="$(ls somnus-[0-9]*-linux-amd64.tar.gz | sort -V | tail -1)" && echo "$f" && d="$(tar -tzf "$f" | head -1)" &&
tar -xzf "$f" && chmod 755 "$d" && cd "$d" && ./deploy/upgrade.sh
```

输出 `upgrade-done version=<版本号>` 表示升级成功。各版本的变更内容见[更新记录](CHANGELOG.md)。

## 回退

**仅回退程序**

恢复到上一个版本，网页中的配置和监控数据均保留：

```bash
/opt/somnus/current/deploy/rollback.sh --level program
```

**同时回退数据**

新版本修改过数据库结构时，上述命令会提示 `newer than` 并退出，当前服务不受影响。此时需使用升级时自动创建的备份，将程序和数据库一并恢复到升级前。2.3.2 回退到 2.3.1、2.2.8 回退到 2.2.7 属于这种情况。

```bash
/opt/somnus/current/deploy/rollback.sh --level data --with-program \
  --backup "$(ls -d /var/lib/somnus/backups/*Z-* | tail -1)"
```

> [!IMPORTANT]
> 升级后的配置修改和告警记录不会保留，原数据库移至 `/var/lib/somnus/pre-rollback-<时间>/`。回退后飞书通知处于暂停状态，需在 **管理 → 飞书** 中点击 **开始发送** 恢复。
>
> 从 2.3.2 回退到 2.3.1 及以前时，服务名、目录和系统账号自动改回原来的名字，上述目录也随之改名；延迟和流量曲线恢复到升级前，升级后的一段不显示。

详细说明见[安装与运维手册第 8 节](docs/operations/INSTALL.zh-CN.md#8-升级预停机校验与分级回滚)。

## 重置管理员密码

已登录时，点击右上角的用户名修改密码。忘记密码时，在服务器上执行以下命令并输入新密码（至少 12 位，输入内容不显示）。重置后，该账号在所有设备上退出登录。

```bash
read -rsp '新密码：' pw && echo &&
printf '%s\n' "$pw" | runuser -u _somnus -- /opt/somnus/current/bin/somnus \
  user-password -config /etc/somnus/config.json -username admin &&
echo '密码已重置'; unset pw
```

## 故障排查

### 查看运行状态和日志

```bash
systemctl status somnus --no-pager
journalctl -u somnus -n 100 --no-pager
```

### 提示 `port 8088 is already in use`

8088 端口已被其他程序占用。使用以下命令查看占用端口的程序，停止该程序后重新安装：

```bash
ss -ltnp 'sport = :8088'
```

如需改用其他端口，在安装命令末尾添加 `--listen 0.0.0.0:<端口>`。

### 安装包校验失败（`FAILED`）

安装包下载不完整或已损坏，删除后重新执行安装或升级命令：

```bash
rm -f /opt/somnus-packages/*/somnus-*.tar.gz
```

### 其他电脑无法打开网页

服务器防火墙未放行 8088 端口。根据系统使用的防火墙执行对应命令：

```bash
# Ubuntu（ufw）
ufw allow 8088/tcp

# firewalld
firewall-cmd --permanent --add-port=8088/tcp && firewall-cmd --reload
```

### 安装后未提示设置管理员密码

重新执行安装程序，已安装的内容不受影响：

```bash
/opt/somnus/current/deploy/install.sh
```

### 交换机可以 Ping 通，但没有名称、流量或连线

服务器未能通过 SNMP 读取交换机。请在交换机上执行 `show snmp`，核对团体字，并确认访问控制列表已允许服务器地址。

### 设备日志为空

确认交换机已配置 `logging host`，且服务器防火墙已放行 UDP 514 端口。

## 系统组成

程序名、服务名和安装目录均为 `somnus`。

| 服务 | 用途 | 监听地址 |
| --- | --- | --- |
| `somnus` | 网页、数据采集、告警和配置管理 | `0.0.0.0:8088`、UDP `514` |
| `somnus-prometheus` | 监控数据存储，保留 30 天 | `127.0.0.1:19090` |
| `somnus-probe` | 延迟、丢包和可用性探测（[somnus-probe](probe/README.md)） | `127.0.0.1:19115` |
| `somnus-snmp-exporter` | SNMP 数据采集 | `127.0.0.1:19116` |
| `somnus-snmp` | 自己的 SNMP 采集程序（[somnus-snmp](probe/snmp/README.md)），系统健康页对比后可切换 | `127.0.0.1:19117` |

| 目录 | 内容 |
| --- | --- |
| `/opt/somnus` | 程序文件，按版本保存 |
| `/etc/somnus` | 服务配置 |
| `/var/lib/somnus` | 数据库、监控数据和备份 |

## 开发

后端使用 Go，前端使用 React 和 TypeScript，构建后嵌入同一个可执行文件。构建需要 Go 1.26 和 Node.js 22.18 或更高版本：

```bash
(cd web && npm ci && npx vite build)
go build -o /tmp/somnus ./cmd/somnus
go test ./...
```

提交代码前请阅读[工程标准](docs/ENGINEERING.md)和 [Git 工作流](docs/GIT_WORKFLOW.md)。

## 文档

- [安装与运维手册](docs/operations/INSTALL.zh-CN.md)（[English](docs/operations/INSTALL.en-US.md)）：安装选项、配置字段、备份、卸载和排障命令
- [更新记录](CHANGELOG.md)：各版本新增、改进和修复
- [开发文档索引](docs/README.md)：架构、工程规范和设计文档

问题和建议请提交到 [Issues](https://github.com/yikkrrtykj/somnus/issues)。
