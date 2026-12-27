-- 故障报告里人工填写的内容：每次改动加一行，旧的留着。event_id 是那次故障
-- 里任一条告警，告警清理后这里仍在。
CREATE TABLE incident_notes (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  event_id       TEXT NOT NULL CHECK (length(event_id) BETWEEN 8 AND 64),
  rev            INTEGER NOT NULL CHECK (rev >= 1),
  cause          TEXT NOT NULL DEFAULT '' CHECK (length(cause) <= 2000),
  action         TEXT NOT NULL DEFAULT '' CHECK (length(action) <= 2000),
  remark         TEXT NOT NULL DEFAULT '' CHECK (length(remark) <= 2000),
  created_by     TEXT NOT NULL CHECK (length(created_by) <= 128),
  created_at     TEXT NOT NULL,
  PRIMARY KEY (workspace_id, event_id, rev)
) STRICT;

-- 生成并保存的报告：正文按当时数据写死，不再变；同一故障或同一天再存一份
-- 就是下一个 rev。
CREATE TABLE reports (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id             TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  kind           TEXT NOT NULL CHECK (kind IN ('fault', 'daily')),
  ref            TEXT NOT NULL CHECK (length(ref) BETWEEN 1 AND 64),
  rev            INTEGER NOT NULL CHECK (rev >= 1),
  subject        TEXT NOT NULL CHECK (length(subject) <= 512),
  body           TEXT NOT NULL CHECK (json_valid(body) AND length(body) <= 1048576),
  created_by     TEXT NOT NULL CHECK (length(created_by) <= 128),
  created_at     TEXT NOT NULL,
  PRIMARY KEY (workspace_id, id)
) STRICT;
CREATE UNIQUE INDEX reports_ref ON reports (workspace_id, kind, ref, rev);
CREATE INDEX reports_time ON reports (workspace_id, created_at);

-- 发送记录增加 report（手动把一份报告发到飞书）；其余照旧。
CREATE TABLE notification_deliveries_v31 (
  workspace_id         TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  id                   TEXT NOT NULL CHECK (length(id) BETWEEN 8 AND 64),
  event_id             TEXT,
  kind                 TEXT NOT NULL CHECK (kind IN ('firing', 'resolved', 'test', 'report')),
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
INSERT INTO notification_deliveries_v31 (workspace_id, id, event_id, kind, channel, state, attempts, lifecycle_generation, target_fingerprint,
  claimed_by, claimed_at, lease_until, next_attempt_at, last_error, payload, created_by, created_at, updated_at)
SELECT workspace_id, id, event_id, kind, channel, state, attempts, lifecycle_generation, target_fingerprint,
  claimed_by, claimed_at, lease_until, next_attempt_at, last_error, payload, created_by, created_at, updated_at
FROM notification_deliveries ORDER BY rowid;
DROP TABLE notification_deliveries;
ALTER TABLE notification_deliveries_v31 RENAME TO notification_deliveries;
CREATE UNIQUE INDEX notification_deliveries_once ON notification_deliveries (workspace_id, event_id, kind) WHERE event_id IS NOT NULL;
CREATE INDEX notification_deliveries_due ON notification_deliveries (state, next_attempt_at);
CREATE INDEX notification_deliveries_sending ON notification_deliveries (state, lease_until);
CREATE INDEX notification_deliveries_time ON notification_deliveries (workspace_id, created_at);
