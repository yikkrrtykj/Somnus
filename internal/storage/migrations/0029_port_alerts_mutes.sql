-- 接口流量告警、静音和确认。
--   port_traffic_limits：给指定端口填的流量上限（Mbps），接收、发送分开，
--     不填的方向不告警。
--   alert_mutes：静音。期间告警照常判定和记录，只是不发飞书。
--   alert_events 加 acked_at / acked_by（谁确认过）；告警类别加
--     port_traffic；投递状态加 suppressed_muted。
-- SQLite 不能原地改 CHECK，三张表按 0021、0022 的方式重建：其余列、约束和
-- 索引不变，已有数据逐行原样复制。
CREATE TABLE alert_states_v29 (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  key            TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 256),
  category       TEXT NOT NULL CHECK (category IN ('infra', 'player_ping', 'ap_icmp', 'ap_controller',
                   'isp_bandwidth', 'wan_data', 'device_resource', 'network', 'port_traffic')),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  phase          TEXT NOT NULL CHECK (phase IN ('pending', 'firing', 'recovering')),
  problem_since  TEXT NOT NULL,
  ok_since       TEXT,
  unknown_since  TEXT,
  event_id       TEXT,
  updated_at     TEXT NOT NULL,
  PRIMARY KEY (workspace_id, key)
) STRICT;
INSERT INTO alert_states_v29 (workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at)
SELECT workspace_id, key, category, subject, phase, problem_since, ok_since, unknown_since, event_id, updated_at
FROM alert_states;
DROP TABLE alert_states;
ALTER TABLE alert_states_v29 RENAME TO alert_states;

CREATE TABLE alert_events_v29 (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id             TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  key            TEXT NOT NULL,
  category       TEXT NOT NULL CHECK (category IN ('infra', 'player_ping', 'ap_icmp', 'ap_controller',
                   'isp_bandwidth', 'wan_data', 'device_resource', 'network', 'port_traffic')),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  detail         TEXT NOT NULL CHECK (json_valid(detail) AND length(detail) <= 4096),
  problem_since  TEXT NOT NULL,
  opened_at      TEXT NOT NULL,
  resolved_at    TEXT,
  resolution     TEXT CHECK (resolution IS NULL OR resolution IN ('recovered', 'withdrawn')),
  acked_at       TEXT,
  acked_by       TEXT CHECK (acked_by IS NULL OR length(acked_by) <= 128),
  PRIMARY KEY (workspace_id, id)
) STRICT;
INSERT INTO alert_events_v29 (workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution)
SELECT workspace_id, id, key, category, subject, detail, problem_since, opened_at, resolved_at, resolution
FROM alert_events ORDER BY rowid;
DROP TABLE alert_events;
ALTER TABLE alert_events_v29 RENAME TO alert_events;
CREATE UNIQUE INDEX alert_events_open ON alert_events (workspace_id, key) WHERE resolved_at IS NULL;
CREATE INDEX alert_events_time ON alert_events (workspace_id, opened_at);

CREATE TABLE notification_deliveries_v29 (
  workspace_id         TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id                   TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  event_id             TEXT,
  kind                 TEXT NOT NULL CHECK (kind IN ('firing', 'resolved', 'test')),
  channel              TEXT NOT NULL CHECK (channel IN ('feishu')),
  state                TEXT NOT NULL CHECK (state IN ('pending', 'sending', 'sent', 'failed', 'uncertain', 'suppressed_shadow', 'suppressed_disabled', 'suppressed_lifecycle', 'suppressed_target_changed', 'suppressed_muted')),
  attempts             INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  lifecycle_generation INTEGER NOT NULL DEFAULT 0 CHECK (lifecycle_generation >= 0),
  target_fingerprint   TEXT NOT NULL DEFAULT '' CHECK (length(target_fingerprint) <= 64),
  claimed_by           TEXT,
  claimed_at           TEXT,
  lease_until          TEXT,
  next_attempt_at      TEXT,
  last_error           TEXT CHECK (last_error IS NULL OR length(last_error) <= 128),
  payload              TEXT NOT NULL CHECK (json_valid(payload) AND length(payload) <= 16384),
  created_by           TEXT NOT NULL,
  created_at           TEXT NOT NULL,
  updated_at           TEXT NOT NULL,
  PRIMARY KEY (workspace_id, id)
) STRICT;
INSERT INTO notification_deliveries_v29 (workspace_id, id, event_id, kind, channel, state, attempts, lifecycle_generation, target_fingerprint,
  claimed_by, claimed_at, lease_until, next_attempt_at, last_error, payload, created_by, created_at, updated_at)
SELECT workspace_id, id, event_id, kind, channel, state, attempts, lifecycle_generation, target_fingerprint,
  claimed_by, claimed_at, lease_until, next_attempt_at, last_error, payload, created_by, created_at, updated_at
FROM notification_deliveries ORDER BY rowid;
DROP TABLE notification_deliveries;
ALTER TABLE notification_deliveries_v29 RENAME TO notification_deliveries;
CREATE UNIQUE INDEX notification_deliveries_once ON notification_deliveries (workspace_id, event_id, kind) WHERE event_id IS NOT NULL;
CREATE INDEX notification_deliveries_due ON notification_deliveries (state, next_attempt_at);
CREATE INDEX notification_deliveries_sending ON notification_deliveries (state, lease_until);
CREATE INDEX notification_deliveries_time ON notification_deliveries (workspace_id, created_at);

-- scope：all 全部；category 一类告警；device 一台设备（设备 ID 或地址）；
-- alert 一条告警（它的 key）。
CREATE TABLE alert_mutes (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id             TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  scope          TEXT NOT NULL CHECK (scope IN ('all', 'category', 'device', 'alert')),
  value          TEXT NOT NULL CHECK (length(value) <= 256),
  label          TEXT NOT NULL CHECK (length(label) <= 512),
  reason         TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 512),
  created_by     TEXT NOT NULL,
  created_at     TEXT NOT NULL,
  until_at       TEXT NOT NULL,
  PRIMARY KEY (workspace_id, id)
) STRICT;

CREATE TABLE port_traffic_limits (
  workspace_id   TEXT NOT NULL,
  port_id        TEXT NOT NULL,
  in_mbps        REAL CHECK (in_mbps IS NULL OR in_mbps > 0),
  out_mbps       REAL CHECK (out_mbps IS NULL OR out_mbps > 0),
  updated_by     TEXT NOT NULL,
  updated_at     TEXT NOT NULL,
  PRIMARY KEY (workspace_id, port_id),
  CHECK (in_mbps IS NOT NULL OR out_mbps IS NOT NULL),
  FOREIGN KEY (workspace_id, port_id) REFERENCES ports (workspace_id, id) ON DELETE CASCADE
) STRICT;
