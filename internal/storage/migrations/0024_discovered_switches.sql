-- 按网段自动找到的交换机。只保存 SNMP 身份确认是交换机的地址；重启后
-- 立即继续监控，不用等下一轮查找。last_seen_at 是最近一次读到身份的时间，
-- 超过保留期的行由查找程序删除。
CREATE TABLE discovered_switches (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  address        TEXT NOT NULL CHECK (length(address) BETWEEN 7 AND 15),
  name           TEXT NOT NULL CHECK (length(name) <= 256),
  first_seen_at  TEXT NOT NULL,
  last_seen_at   TEXT NOT NULL,
  PRIMARY KEY (workspace_id, address)
) STRICT;
