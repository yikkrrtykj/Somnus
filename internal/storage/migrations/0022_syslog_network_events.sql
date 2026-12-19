-- #231：新增 network 告警类别（设备日志里的串线、MAC 漂移、err-disable、
-- BPDU 保护、回环、风暴），并新建 syslog_messages 保存收到的设备日志。
-- alert_states / alert_events 按 0021 的方式重建：列、约束和索引不变，
-- 只放宽 category，并逐行原样复制已有数据。
CREATE TABLE alert_states_v22 (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  key            TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 256),
  category       TEXT NOT NULL CHECK (category IN ('infra', 'player_ping', 'ap_icmp', 'ap_controller',
                   'isp_bandwidth', 'wan_data', 'device_resource', 'network')),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  phase          TEXT NOT NULL CHECK (phase IN ('pending', 'firing', 'recovering')),
  problem_since  TEXT NOT NULL,
  ok_since       TEXT,
  unknown_since  TEXT,
  event_id       TEXT,
  updated_at     TEXT NOT NULL,
  PRIMARY KEY (workspace_id, key)
) STRICT;
INSERT INTO alert_states_v22 (workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at)
SELECT workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at
FROM alert_states;
DROP TABLE alert_states;
ALTER TABLE alert_states_v22 RENAME TO alert_states;

CREATE TABLE alert_events_v22 (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id             TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  key            TEXT NOT NULL,
  category       TEXT NOT NULL CHECK (category IN ('infra', 'player_ping', 'ap_icmp', 'ap_controller',
                   'isp_bandwidth', 'wan_data', 'device_resource', 'network')),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  detail         TEXT NOT NULL CHECK (json_valid(detail) AND length(detail) <= 4096),
  problem_since  TEXT NOT NULL,
  opened_at      TEXT NOT NULL,
  resolved_at    TEXT,
  resolution     TEXT CHECK (resolution IS NULL OR resolution IN ('recovered', 'withdrawn')),
  PRIMARY KEY (workspace_id, id)
) STRICT;
INSERT INTO alert_events_v22 (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
SELECT workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution
FROM alert_events;
DROP TABLE alert_events;
ALTER TABLE alert_events_v22 RENAME TO alert_events;
CREATE UNIQUE INDEX alert_events_open ON alert_events (workspace_id, key) WHERE resolved_at IS NULL;
CREATE INDEX alert_events_time ON alert_events (workspace_id, opened_at);

-- 收到的设备日志（只接受采集计划里已登记的设备地址）。行数和保留期由
-- 进程按配置清理；text 已去掉 <PRI> 前缀和控制字符。
CREATE TABLE syslog_messages (
  id            INTEGER PRIMARY KEY,
  workspace_id  TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  received_at   TEXT NOT NULL,
  source        TEXT NOT NULL CHECK (length(source) BETWEEN 1 AND 64),
  severity      INTEGER NOT NULL CHECK (severity BETWEEN -1 AND 7),
  text          TEXT NOT NULL CHECK (length(text) <= 2048)
) STRICT;
CREATE INDEX syslog_messages_ws ON syslog_messages (workspace_id, id);
CREATE INDEX syslog_messages_source ON syslog_messages (workspace_id, source, id);
CREATE INDEX syslog_messages_time ON syslog_messages (received_at);
