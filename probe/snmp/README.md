# somnus-snmp

单独的 Rust 程序，只做一件事：按 Prometheus 的要求读一台交换机或防火墙的 SNMP，把读数原样给出。2.3.0 起和 SNMP Exporter 一起安装，管理员在系统健康页对比后切换，也可以随时切回；默认仍是 SNMP Exporter。

本文是它和 Somnus 之间的约定。改任何一边都先看这里。

## 各管什么

| somnus-snmp | Somnus（Go） |
| --- | --- |
| 发 SNMP 请求、收应答、重试 | 决定读哪台设备、用哪个团体字、多久一次 |
| 按 SNMP Exporter 的指标名、类型和标签给出读数 | 名称、设备身份、历史、流量计算、告警、页面 |
| | 两个程序的对比和切换 |

它不读配置、不写文件、不记历史，日志和指标里没有团体字。设备发现、MAC 表、LLDP/CDP、序列号等仍由 Somnus 自己读，不经过它。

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

## 开发

```bash
cargo test --locked -p somnus-snmp
cargo clippy --locked --workspace --all-targets -- -D warnings
```

HTTP 部分和 [somnus-probe](../README.md) 共用 `probe/src/http.rs`。安装包里的程序由 `tools/v2/build-probe.sh` 编译。和 SNMP Exporter 的真实对比、切换和切回在安装验收里跑：`tools/v2/acceptance/standalone.sh`。
