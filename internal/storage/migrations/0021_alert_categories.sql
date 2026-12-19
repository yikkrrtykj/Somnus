-- V1 告警对齐（#221）：新增 isp_bandwidth、wan_data、device_resource 三个
-- 告警类别。SQLite 无法原地修改 CHECK，因此按 0009 的方式重建 alert_states
-- 和 alert_events：列、约束和索引与 0018 相同，只放宽 category，并逐行原样
-- 复制已有数据。两张表都没有被其他表引用，也没有触发器。
CREATE TABLE alert_states_v1p (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  key            TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 256),
  category       TEXT NOT NULL CHECK (category IN ('infra', 'player_ping', 'ap_icmp', 'ap_controller',
                   'isp_bandwidth', 'wan_data', 'device_resource')),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  phase          TEXT NOT NULL CHECK (phase IN ('pending', 'firing', 'recovering')),
  problem_since  TEXT NOT NULL,
  ok_since       TEXT,
  unknown_since  TEXT,
  event_id       TEXT,
  updated_at     TEXT NOT NULL,
  PRIMARY KEY (workspace_id, key)
) STRICT;
INSERT INTO alert_states_v1p (workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at)
SELECT workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at
FROM alert_states;
DROP TABLE alert_states;
ALTER TABLE alert_states_v1p RENAME TO alert_states;

CREATE TABLE alert_events_v1p (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id             TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  key            TEXT NOT NULL,
  category       TEXT NOT NULL CHECK (category IN ('infra', 'player_ping', 'ap_icmp', 'ap_controller',
                   'isp_bandwidth', 'wan_data', 'device_resource')),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  detail         TEXT NOT NULL CHECK (json_valid(detail) AND length(detail) <= 4096),
  problem_since  TEXT NOT NULL,
  opened_at      TEXT NOT NULL,
  resolved_at    TEXT,
  resolution     TEXT CHECK (resolution IS NULL OR resolution IN ('recovered', 'withdrawn')),
  PRIMARY KEY (workspace_id, id)
) STRICT;
INSERT INTO alert_events_v1p (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
SELECT workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution
FROM alert_events;
DROP TABLE alert_events;
ALTER TABLE alert_events_v1p RENAME TO alert_events;
CREATE UNIQUE INDEX alert_events_open ON alert_events (workspace_id, key) WHERE resolved_at IS NULL;
CREATE INDEX alert_events_time ON alert_events (workspace_id, opened_at);
