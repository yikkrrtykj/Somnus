# somnus-probe

单独的 Rust 程序，只做一件事：向指定的地址发 Ping、连 TCP 端口、请求网页，如实报告结果。2.2.9 起取代 Blackbox Exporter 和 Somnus 进程自己发的 Ping。

本文是它和 Somnus 之间的约定。改任何一边都先看这里；两边的测试读同一组样例 [`fixtures/probe`](../fixtures/probe)，格式对不上时检查不通过。

## 各管什么

| somnus-probe | Somnus（Go） |
| --- | --- |
| 发包、收包、计时，每个包的发送时刻随机错开 | 决定 Ping 谁、多久一次 |
| 算往返时间、最近 10 秒丢包 | 名称、设备身份、赛事、历史 |
| TCP 端口能否连上，网页是否应答 | 在线、掉线、变慢的判断，告警，页面 |
| | 域名解析：给过来的都是 IPv4 地址 |

它不读配置、不写文件、不记历史，也不知道设备名称。重启后从零开始，由 Somnus 在 1 秒内重新给出地址。

## 运行

`somnus-probe --listen 127.0.0.1:19115`，只接受回环地址；`--version` 显示版本。服务 `somnus-probe` 只有 `CAP_NET_RAW` 一项权限，退出后 1 秒内自动启动，次数不限。

它停了，Somnus 照常运行：Prometheus 抓取失败，延迟和丢包显示无数据，不算设备掉线，不发告警。

## 接口

均为回环上的 HTTP/1.1。

### `GET /probe`：问一次

Prometheus 按各 job 的间隔来问，一问一答，延迟历史、状态和告警只看这里。

每次问都现发一个 Ping，结果只答这一次，不拿旧结果。地址在密集 Ping 列表里时，这个包顶替列表里的下一个，不多发，也算进丢包；只有问得比列表还密时才会多发。不在列表里的地址单独发。

| 参数 | 取值 |
| --- | --- |
| `module` | `icmp`、`tcp_connect`、`http_answer` |
| `target` | `10.0.0.1`；`10.0.0.1:443`；`http://10.0.0.1:80/路径` 或 `https://…` |
| `hostname` | 网页检测可选：请求用的域名（Host 和 TLS 名称） |

回答是 Prometheus 文本格式（[Ping 样例](../fixtures/probe/probe-icmp.txt)、[网页样例](../fixtures/probe/probe-http.txt)）：

| 指标 | 含义 |
| --- | --- |
| `probe_success` | 1 应答，0 没有应答 |
| `probe_duration_seconds` | 用时 |
| `probe_icmp_duration_seconds{phase="rtt"}` | Ping 往返时间，没有应答为 0 |
| `probe_http_status_code` | 网页状态码，没有为 0 |

- 时限：Ping 1 秒，TCP 和网页 5 秒；请求头 `X-Prometheus-Scrape-Timeout-Seconds` 减 0.5 秒更短时用它。
- 网页：200、201、202、203、204、206、300 到 304、307、308、401、403 算应答；不跟随跳转，不判断证书，读完正文才算。
- 参数不对返回 400；同时进行的 TCP 和网页检测超过 256 个、Ping 包因服务器发送缓冲已满没发出去，返回 503。这几种都不是“没有应答”，Somnus 按未知处理；没发出去的包也不算进丢包。
- 发包用 16 个套接字，按地址分开：同网段不在线的地址会让包在发送缓冲里等几秒，分开后大量设备同时断开也不影响在线设备。

### `POST /v1/pings`：密集 Ping，用来算丢包

Somnus 每秒发一次完整列表，每行 `地址 间隔毫秒`（100 到 10000），[样例](../fixtures/probe/pings-request.txt)。有一行不对就整个拒绝（400）。30 秒没再收到列表就停止发送。

回答每个地址一行，用空格分开，[样例](../fixtures/probe/pings-response.txt)：

| 字段 | 含义 |
| --- | --- |
| 地址 | IPv4 |
| 覆盖秒数 | 从列入起累计，有结果的时间，包括 `/probe` 问的包 |
| 丢失秒数 | 其中丢包的部分 |
| 最近 10 秒丢包 | 0 到 1；结果少于 5 个为 `-` |
| 干净 | 列入满 10 秒且最近 10 秒没有丢包为 1，否则 0 |
| 连续丢失 | 最近连续没有应答的包数，有应答就归 0；Somnus 用它区分丢包和断线 |
| 最多连续丢失 | 最近 10 秒内按发送顺序连着丢的最大包数，恢复应答后仍保留到移出 10 秒；一段从更早开始的，按整段计。2.3.3 起有，只用来显示 |

以后只能在行尾加字段，旧的一边忽略不认识的字段。连续 10 个没有应答的地址降为每秒 1 个，应答后立即恢复。

### `GET /-/healthy`、`GET /metrics`

前者返回 200 表示能用（ICMP 套接字打不开时程序直接退出）；后者是它自己的计数。

## 计时

- 往返时间从内核记下的收包时刻算，服务器忙时也不会偏大。
- 每个包比整点晚 0 到 50 毫秒，随机、均匀，平均频率不变。有些交换机约每 10 毫秒才回一次 Ping，固定间隔会和它慢慢错位，曲线几分钟内从 1 毫秒涨到 10 毫秒再回落，设备其实没有变化。

## 和 Blackbox 0.25.0 的差别

用 77 种情况逐项对比（状态码、TLS 版本和加密方式、证书、不完整的回答、TCP、Ping），以下 3 种 Blackbox 算应答，这里算没有应答：只支持 3DES 加密的网站、只支持 P-521 曲线的网站、只支持 HTTP/2 的网站。

## 开发

```bash
cargo fmt --all --check && cargo clippy --workspace --all-targets -- -D warnings && cargo test --workspace
cargo deny --workspace check
```

同一目录下的 [somnus-snmp](snmp/README.md) 是另一个独立程序，读 SNMP。编译器版本固定在 `rust-toolchain.toml`，库固定在 `Cargo.lock`。安装包里的程序由 `tools/build-probe.sh` 编译（amd64、arm64，静态）。真实程序和 Prometheus、Go 一起的测试：`tools/probe_isolated.sh`。
