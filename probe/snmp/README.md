# somnus-snmp

单独的 Rust 程序，只做一件事：按要求读一台交换机或防火墙的 SNMP，把读到的给出。2.3.0 起和 SNMP Exporter 一起安装，代替它给 Prometheus 读指标；2.3.2 起也能代替 Somnus 自己读设备其余内容。管理员在系统健康页对比后切换，也可以随时切回；默认仍是 SNMP Exporter 和 Somnus。

本文是它和 Somnus 之间的约定。改任何一边都先看这里。

## 各管什么

| somnus-snmp | Somnus（Go） |
| --- | --- |
| 发 SNMP 请求、收应答、重试 | 决定读哪台设备、用哪个团体字、多久一次、最多多少 |
| 按 SNMP Exporter 的指标名、类型和标签给出读数 | 名称、设备身份、历史、流量计算、告警、页面 |
| 设备其余内容：先问什么、后问什么，记住哪些不用再问，各型号的特殊读法（按 VLAN 读 MAC 表等） | 哪些 MAC 是选手、邻居怎么连、设备有没有换、型号叫什么 |
| 把应答解成一份报告：接口、部件、堆叠、光模块、邻居、MAC、ARP、外网口、温度、风扇、电源、PoE | 用报告更新页面和告警 |
| | 两个程序的对比和切换 |

它不读配置、不写文件、不记历史，日志和指标里没有团体字。

## 运行

`somnus-snmp --listen 127.0.0.1:19117`，只接受回环地址；`--version` 显示版本。服务 `monitor-v2-snmp` 没有任何特权，退出后 1 秒内自动启动，次数不限。

它停了，Somnus 照常运行：Prometheus 抓取失败，流量等指标没有新数据，不算设备掉线，不发告警。

## 接口

均为回环上的 HTTP/1.1。

### `GET /snmp?module=…&auth=…&target=…`

和 SNMP Exporter 相同，Prometheus 换个地址就能问。`target` 只接受 IPv4 地址；同一台设备同时只读一次，后来的排队。

| module | 内容 | 用在 |
| --- | --- | --- |
| `switch_port` | 所有接口管理状态和通断；在用接口的流量、错包、丢弃、速率、计数中断时间 | 交换机，30 秒 |
| `cisco_resources` | CPU、内存 | 交换机，2 分钟 |
| `if_mib` | 同 `switch_port` 的指标，全部接口，带接口名、说明、描述标签 | 防火墙，10 秒 |
| `hillstone_ha` | CPU、内存、主备状态 | 防火墙，60 秒 |
| `watchguard` | CPU、内存、FireCluster 主备状态 | 防火墙，60 秒；其他品牌只回运行时间 |
| `system_uptime` | 运行时间、设备名 | 全部，10 分钟 |

- 只支持 SNMP v2c。时限取请求头 `X-Prometheus-Scrape-Timeout-Seconds` 减 0.5 秒；每个请求 2 秒没有应答重发一次。
- 设备没有应答、应答不完整或看不懂，整次返回 500，不给一半的读数；没有这个团体字返回 503；参数不对返回 400。
- 64 位计数按 2^53 折回，和 SNMP Exporter 一致，切换时历史曲线接得上。

少发请求的办法：几列一起读，一次请求最多带 40 个值；记住每台设备有哪些行、一次能答多少，下次直接按上次的行数问，最后一次请求刚好读完；设备答不下时减半再问；一次读不了几列的设备改为逐列读，记住 1 小时。

### `POST /v1/device`

Somnus 自己要的设备内容。请求每行一项 `名称 值`；回答是 JSON，字段和 `internal/ingest/snmp` 的 `Report` 相同。

| 项 | 内容 |
| --- | --- |
| `do` | `read` 一次读取；`model` 型号；`ports` 全部接口通断；`errors` 几个接口的错包；`oper`、`links` 几个接口的通断、协商速率；`identity` 是什么设备 |
| `address`、`port`、`community` | 问谁；团体字按百分号编码 |
| `parts` | `read` 要读的部分：`ifmib`、`lag`、`entity`、`stackwise`、`optics`、`lldp`、`cdp`、`fdb`、`arp`、`wan` |
| `memo` | 这台设备记忆的名称；不给就不记。2 小时没用到就忘掉 |
| `patience`、`space` | 最多用多久、请求之间一共歇多久，毫秒 |
| `timeout`、`tries`、`repetitions`、`objects`、`rows`、`steps`、`requests`、`bytes`、`fdb_rows`、`arp_rows`、`neighbours` | 上限 |
| `seats`、`vlans`、`aps`、`ap_vlans`、`arp_vlans`、`ports`、`hardware`、`serial` | 选手接口、选手 VLAN、要找的 AP 等 |

- 设备没应答也回 200，报告里写明哪一部分失败、为什么；看不懂请求才回 400。
- Somnus 断开连接就停止读取，不再向设备发请求。
- 给 Prometheus 的读取和这里的读取轮流向同一台设备发请求，一次一个。
- 程序正在重启时，Somnus 在 4 秒内每 0.25 秒再问一次；还不行，这一轮算失败，数据停留在上一次，不改由 Go 读。

### `POST /v1/auths`

Somnus 每 2 秒发一次完整列表，每行 `名称 团体字`，两项都按百分号编码。只留在内存里；程序刚启动还没收到时，来问的先等，不算失败。

### `GET /-/healthy`、`GET /metrics`

前者返回 200 表示在运行；后者是它自己的计数：设备数、发出的 SNMP 请求数、读取次数、失败次数。

## 对比

由 Somnus 做（`internal/snmpread`）。没在用的程序按 Prometheus 的间隔问同样的设备，时间在两次正式读取中间，结果只用来对比，不入库。

| 读数 | 一致的条件 |
| --- | --- |
| 通断、速率、名称、主备状态 | 前后两次正式读数相同时，必须等于它 |
| 流量、错包、丢弃 | 必须落在前后两次正式读数之间 |
| CPU | 相差不超过 30 个百分点（本身在变） |
| 内存 | 相差不超过 10% |
| 运行时间 | 按时钟推算，相差不超过 15 秒 |
| 接口和标签 | 一边有、另一边没有就是不一致 |

连续两次对不上算不一致，只有一次记为“单次不一致”。丢包时 SNMP Exporter 会漏掉整台设备的计数却仍报读取成功，这种不完整的读取当作失败，不算不一致。每台设备每类读够次数（间隔 10 秒 20 次、30 秒 10 次、60 秒 5 次、2 分钟 2 次、10 分钟 1 次）且没有不一致，才算一致；所有设备都一致才提示可以切换。

设备其余内容：正在用的程序每读完一轮，另一个马上问同样的内容，记忆各用各的。每一项都比较；只有和前后两轮都不同才算对不上，这样两次读取之间插拔网线、MAC 老化不会误报。光功率允许差 1 dB，温度 3 ℃，启动时间 5 秒。连续两次对不上算不一致；每台设备的设备信息、MAC 表、ARP 表各读够 2 次。对比期间 Somnus 会提前读取，一般几分钟内读够。

## 请求数

模拟设备每台每分钟收到的请求（43 台，含各类读取，不含 Somnus 自己的设备发现）：

| 设备 | 只有 SNMP Exporter | 两个同时读 | 只有 somnus-snmp |
| --- | --- | --- | --- |
| Catalyst 9300 堆叠 | 88 | 132 | 46 |
| Catalyst 3850 | 58 | 90 | 30 |
| Catalyst 2960X | 25 | 40 | 13 |
| Catalyst 2960L | 16 | 26 | 9 |
| Catalyst 1000 | 25 | 36 | 11 |
| 山石防火墙（单机） | 319 | 388 | 69 |

设备其余内容两种读法发出的请求逐条相同。43 台模拟设备（核心 5,000 个 MAC、3,000 条 ARP）约一小时的读取量，不含等待：Go 读用 CPU 5.8 秒；somnus-snmp 读用 1.8 秒，Somnus 收结果 1.3 秒。内存最高：Go 约 37 MB；somnus-snmp 约 18 MB，Somnus 约 21 MB。

## 开发

```bash
cargo test --locked -p somnus-snmp
cargo clippy --locked --workspace --all-targets -- -D warnings
cargo build --locked --profile snmp -p somnus-snmp
cd .. && SOMNUS_SNMP=$PWD/probe/target/snmp/somnus-snmp go test ./internal/ingest/snmp ./internal/collect ./internal/snmpread
```

最后一行让 Go 和 somnus-snmp 读同样的模拟设备，比对每一条请求和每一项结果；`internal/collect` 原有测试也改由 somnus-snmp 读。改了读法，两边要一起改。

HTTP 部分和 [somnus-probe](../README.md) 共用 `probe/src/http.rs`。安装包里的程序由 `tools/v2/build-probe.sh` 编译。和 SNMP Exporter 的真实对比、切换和切回在安装验收里跑：`tools/v2/acceptance/standalone.sh`。
