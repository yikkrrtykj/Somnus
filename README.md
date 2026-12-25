# Somnus 赛事网络监控

装在现场一台 Linux 服务器上，用浏览器看交换机、防火墙、外网线路、AP 和选手电脑通不通、快不快，掉线发飞书。

> **正在现场试用，还没验收完。** 正式比赛前，请照 [现场验收清单 #363](https://github.com/yikkrrtykj/somnus/issues/363) 逐条试一遍。

- [能看什么](#能看什么)
- [安装](#安装)
- [填配置](#填配置)
- [投大屏](#投大屏)
- [升级和退回](#升级和退回)
- [忘记密码](#忘记密码)
- [常见问题](#常见问题)
- [旧版 V1](#旧版-v1)

## 能看什么

打开网页就能看，不用登录。页面顶上这几项：

- **基础设施：** 哪台掉线、断了多久，外网线路和业务 VLAN 流量，外网和防火墙延迟，防火墙主备。打开先看到这一页，点设备看端口、错包、温度、供电和谁插在哪个口。
- **赛事监控：** 每个选手座位在不在线、延迟和丢包，点座位看最近 1 小时，还有游戏服务器和外网出口。
- **Ping：** 每台设备延迟、丢包和历史曲线，最多选 4 台对比；可以自己加地址，也能测 TCP 端口和网页。
- **拓扑：** 外网、防火墙、核心、交换机和 AP 怎么连，点开看每个口通断和流量。
- **诊断：** 座位延迟历史、按 IP 或 MAC 查端口、无线设备、告警和事件、检查交换机配置。DHCP 地址池、交换机日志和 iPerf3 测速要登录。
- **管理：** 填配置，要登录。
- **系统健康：** 监控自己有没有问题。

顶上的 **搜索** 可以查设备、IP、MAC、座位和端口描述。

发飞书：设备、AP、外网线路掉线和恢复，外网带宽和指定接口流量超限，CPU、内存过高，DHCP 地址快用完，交换机环路和电源风扇等异常，新设备上线。飞书机器人还能查交换机、光功率和上联。

## 安装

### 准备

- 一台 Linux 服务器，用 systemd，例如 Ubuntu 24.04。不需要 Docker。
- 服务器能访问交换机、防火墙的管理地址。
- 下面的命令都用 **root** 运行。

交换机上要先开 SNMP，并把日志发到服务器。思科 IOS 的写法，`<团体字>` 和 `<服务器IP>` 换成你的：

```text
configure terminal
snmp-server community <团体字> RO
logging host <服务器IP>
logging trap informational
end
write memory
```

### 1. 同一台服务器上有 V1，先停掉

两个版本都用 8088 端口，不能一起跑。停了以后 V1 的大屏就看不到了，别在比赛中做。没有 V1 就跳过。

```bash
cd /root/monitor-autoconfig/librenms+grafana && docker compose stop
```

### 2. 下载并安装

整段粘贴。它从 [Releases](https://github.com/yikkrrtykj/somnus/releases/latest) 下载安装包（大约 137 MB，不用登录 GitHub），核对没问题才安装。网断了会自动接着下，停了就再粘贴一次。

```bash
f=somnus-linux-amd64.tar.gz
url=https://github.com/yikkrrtykj/somnus/releases/latest/download
sum="$(curl -fsSL --retry 10 --retry-all-errors "$url/SHA256SUMS" | grep " $f\$")" &&
mkdir -p "/opt/v2-$(echo "$sum" | cut -c1-12)" && cd "/opt/v2-$(echo "$sum" | cut -c1-12)" &&
for i in $(seq 100); do
  echo "$sum" | sha256sum -c --status 2>/dev/null && break
  curl -fL -C - --connect-timeout 15 --speed-limit 1000 --speed-time 30 -O "$url/$f" || sleep 3
done &&
echo "$sum" | sha256sum -c - && tar -xzf "$f" && cd somnus-*/ && ./deploy/install.sh
```

ARM 服务器把第一行的 `amd64` 改成 `arm64`。

中途会让你给管理员 `admin` 设密码，至少 12 位，要输两遍。直接回车会自动生成一个，只显示这一次，记下来。

安装时如果提示修改 `/etc/monitor-v2/snmp/auth.yml`，不用管，团体字等会儿在网页上填。

**服务器不能上网：** 用电脑打开 [Releases](https://github.com/yikkrrtykj/somnus/releases/latest)，下载 `somnus-linux-amd64.tar.gz`，传到服务器的 `/opt`，再运行：

```bash
cd /opt && d="$(tar -tzf somnus-linux-amd64.tar.gz | head -1)" && tar -xzf somnus-linux-amd64.tar.gz && chmod 755 "$d" && cd "$d" && ./deploy/install.sh
```

首页绿色 Code 按钮和 Releases 里的 Source code 都是源代码，装不了。

### 3. 打开网页

装完会显示网址，一般是 `http://服务器IP:8088`。点顶上的 **管理**，用 `admin` 登录。

同一个网络里谁都能打开看，但看不到 MAC、序列号和任何密码，也改不了东西。网页没有加密，只在现场内网用，不要把 8088 端口开放到公网。

## 填配置

登录后填一个赛事名称，点 **新建赛事**，然后填这五页，不用改服务器上的文件：

1. **赛事和选手：** 选本场布局，填队名，勾“监控选手”。选手口的端口描述写成 `team 1-1`（1 队 1 号位），座位会自动认出来。
2. **外网和防火墙：** 填防火墙地址，再给每条线路起名、选防火墙上的接口、填带宽。IP 和网关自己从防火墙读。没填带宽的线路，跑满了不会告警。
3. **交换机和服务器：** 填 SNMP 团体字，再填核心、舞台和其他交换机的 IP，后两种可以填一段，例如 `10.0.0.31-34`。服务器、业务 VLAN、DHCP 也在这页。
4. **无线：** 填 UniFi 控制器地址和一个只读账号。没有 UniFi 就空着。
5. **飞书：** 勾“发到飞书群”，填群机器人的 Webhook，或者启用飞书应用。不勾就不发。

填完点 **保存并应用** 才生效。飞书页应用后可以发一条测试。

## 投大屏

不用登录，手机也能看。在放大屏的电脑上输入：

- **赛事：** `服务器IP:8088/event`
- **基础设施：** `服务器IP:8088/infra`
- **Ping：** `服务器IP:8088/ping`

地址最后加 `/en` 直接显示英文，加 `/zh` 显示中文，例如给国外裁判 `服务器IP:8088/event/en`；只影响打开这一页，不改大屏语言设置。

在赛事大屏点座位，看这个座位最近 1 小时延迟和断线记录，点 **返回大屏** 回来；不用登录，手机也能用。

打开后点右上角 **全屏**。同时开着几场赛事时，地址后面加 `?ws=赛事编号`，例如 `/event?ws=demo`；编号在 **管理 → 更多 → 赛事列表** 里，赛事名后面。

V1 的大屏地址和以前发出去的 6 位数字地址还能用，会自动转过去。

## 升级和退回

**升级到 Releases 里最新的版本：** 整段粘贴。它会先备份，配置和数据都留着，升级时网页会断一会儿。没升成会自动退回原来的版本，退不回去时会显示接下来要运行的命令。

```bash
f=somnus-linux-amd64.tar.gz
url=https://github.com/yikkrrtykj/somnus/releases/latest/download
sum="$(curl -fsSL --retry 10 --retry-all-errors "$url/SHA256SUMS" | grep " $f\$")" &&
mkdir -p "/opt/v2-$(echo "$sum" | cut -c1-12)" && cd "/opt/v2-$(echo "$sum" | cut -c1-12)" &&
for i in $(seq 100); do
  echo "$sum" | sha256sum -c --status 2>/dev/null && break
  curl -fL -C - --connect-timeout 15 --speed-limit 1000 --speed-time 30 -O "$url/$f" || sleep 3
done &&
echo "$sum" | sha256sum -c - && tar -xzf "$f" && cd somnus-*/ && ./deploy/upgrade.sh
```

**服务器下载慢：** 用电脑下载 `somnus-linux-amd64.tar.gz`，传到服务器的 `/opt`，再运行：

```bash
cd /opt && d="$(tar -tzf somnus-linux-amd64.tar.gz | head -1)" && tar -xzf somnus-linux-amd64.tar.gz && chmod 755 "$d" && cd "$d" && ./deploy/upgrade.sh
```

**退回上一个版本：**

```bash
/opt/monitor-v2/current/deploy/rollback.sh --level program
```

提示 `newer than` 时，说明新版改过数据库，连数据一起退回升级前，升级后改的配置会没有：

```bash
/opt/monitor-v2/current/deploy/rollback.sh --level data --with-program --backup "$(ls -d /var/lib/monitor-v2/backups/*Z-* | tail -1)"
```

它说数据库太新、不能退时，要连数据一起退，见 [安装手册第 8 节](docs/v2/operations/INSTALL.zh-CN.md#8-升级预停机校验与分级回滚)。

**换回 V1：** 先停 V2，再启动 V1。V2 的配置和数据都留着。

```bash
systemctl disable --now monitor-v2 monitor-v2-prometheus monitor-v2-snmp-exporter monitor-v2-blackbox &&
cd /root/monitor-autoconfig/librenms+grafana && docker compose start
```

**再用 V2：**

```bash
cd /root/monitor-autoconfig/librenms+grafana && docker compose stop &&
systemctl enable --now monitor-v2-blackbox monitor-v2-snmp-exporter monitor-v2-prometheus monitor-v2
```

## 忘记密码

记得密码、只是想换，登录后点右上角的用户名。

忘了就在服务器上运行这段，再输入新密码（至少 12 位，输入时不显示）。`admin` 在所有电脑上都会退出登录。

```bash
read -rsp '新密码：' pw && echo &&
printf '%s\n' "$pw" | runuser -u monitor-v2 -- /opt/monitor-v2/current/bin/monitor \
  user-password -config /etc/monitor-v2/config.json -username admin &&
echo '改好了'; unset pw
```

## 常见问题

**安装时提示 `port 8088 is already in use`**

多半是 V1 还在运行，先做 [第 1 步](#1-同一台服务器上有-v1先停掉)，再重新安装。

**下载完一直说校验不对（FAILED）**

下载的文件坏了，删掉再重新安装：

```bash
rm -f /opt/v2-*/somnus-linux-*.tar.gz
```

**服务器自己能打开，别的电脑打不开**

系统防火墙没放行 8088。安装结束时如果发现防火墙开着，会显示要运行的命令。Ubuntu 是：

```bash
ufw allow 8088/tcp
```

**装完没让我设密码**

再运行一次，会提示创建管理员，已经装好的不变：

```bash
/opt/monitor-v2/current/deploy/install.sh
```

**交换机能 Ping 通，但没有名字、流量或连线**

能 Ping 通不等于能读 SNMP。先在交换机上看 `show snmp`，再核对团体字，以及交换机的访问控制有没有允许这台服务器。

**“诊断 → 设备日志”是空的**

先看交换机有没有配 `logging host`。服务器防火墙开着时，还要放行 UDP 514。

**要看 V2 自己的状态和报错**

```bash
systemctl status monitor-v2 --no-pager
journalctl -u monitor-v2 -n 100 --no-pager
```

别的问题写在 [Issues](https://github.com/yikkrrtykj/somnus/issues)。

## 旧版 V1

V1 用 Docker 运行，代码已从这里删除，全部留在标签 [v2.2.5](https://github.com/yikkrrtykj/somnus/tree/v2.2.5/librenms%2Bgrafana)。

还在用 V1 的服务器照常运行，但别再用 `git pull` 更新，会把 V1 的文件删掉。要更新或已经拉过，在 `/root/monitor-autoconfig` 运行：

```bash
git fetch --tags && git checkout v2.2.5
```

- [V1 安装、更新和排障](https://github.com/yikkrrtykj/somnus/blob/v2.2.5/docs/INSTALLATION.md)
- [V1 功能与配置参考](https://github.com/yikkrrtykj/somnus/blob/v2.2.5/docs/REFERENCE.md)
- [V1 公司服务器发布与验收](https://github.com/yikkrrtykj/somnus/blob/v2.2.5/docs/runbooks/company-deployment.md)

## 更多说明

- [V2 安装与运维手册](docs/v2/operations/INSTALL.zh-CN.md)：安装选项、备份、卸载和排障命令。
- [开发文档](docs/README.md) 和 [AGENTS.md](AGENTS.md)：改代码时再看。
