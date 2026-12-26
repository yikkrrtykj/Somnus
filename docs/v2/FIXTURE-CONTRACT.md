# 确定性夹具合同

V1 源码已从 main 删除，原来的 V1 回放（`tools/phase0/replay.py`、`fixtures/v1/`）留在标签 `v2.2.5`，不再运行。`fixtures/v2/` 里的 `*-golden.json` 是 V1 代码在同样输入下的真实输出，由 Go 测试逐项核对；V2 有意不同的地方写在对应测试的注释里。这些文件不重新生成，也不为了让测试通过而修改。

| 来源类别 | 处理 |
| --- | --- |
| 真实数据 | 只保留有授权的原证据链接与场景，原始标识、配置、事故与指标样本不入库 |
| 脱敏真实 | 复用 V1 明确标记脱敏的 Cisco SNMP 和骨干拓扑夹具；以原来源和 SHA-256 为准 |
| 合成 | 固定时钟、地址段和黄金断言覆盖没有原始证据或无法安全重放的反例；包括舞台、IP 变化、物理边、AP/ISP/HA、DNS 代次、配置恢复与统计规则 |

增加样本时先在隔离区脱敏，使用保留地址、随机稳定代号与相对时间，移除凭据、名称/站点和业务标识；保存来源、版本、相对窗口和原样本范围。保持计数器宽度、采集顺序、相互关联及缺失语义，真实 0、reset、缺样、过期分别处理。可核查黄金结果独立于被测投影。更新固定版本内容需新版本与审查，导入的真实片段不能按合成结果填空。

B0 增加两组合成夹具：`fixtures/v2/b0-stack/`（Cisco Stack 与模块证据序列，含手写预期）与 `fixtures/v2/b0-prometheus/`（OpenMetrics 时序，由 `tools/v2/gen_prom_fixture.py` 确定性生成），均不代表现场证据。B1 增加 `fixtures/v2/b1-snmp/`（合成 Cisco 堆叠、接入与 Hillstone 的 snmprec，由 `tools/v2/gen_snmp_fixture.py` 确定性生成；sysObjectID `.65535`、文档 MAC 块与 TEST-NET 地址），供进程内代理与 snmpsim 1.1.7 逐项比对；隔离 Blackbox/Prometheus 测试的 ICMP 采集任务取自 V1 生成的配置，固定在 `fixtures/v2/b1-blackbox/`。真实 C3850、2960X、C1000 的脱敏记录在 `fixtures/v2/cisco/`。实际站点数据缺口见[遗留验收](V1-LEGACY-ACCEPTANCE.md)及[只读测量方案](PERFORMANCE-CONTRACT.md)。
