-- 接入记录：每个 MAC 在哪段时间接在哪个交换机口，每个 IP 在哪段时间是
-- 哪个 MAC。内容来自采集本来就读的 MAC 表和 ARP 表，不多读交换机。同一个
-- 口连续看到只延长 last_seen，换口才加一行；保留 30 天。
CREATE TABLE port_attachments (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  mac            TEXT NOT NULL CHECK (length(mac) = 17),
  device_id      TEXT NOT NULL CHECK (length(device_id) BETWEEN 1 AND 128),
  port_id        TEXT NOT NULL CHECK (length(port_id) BETWEEN 1 AND 128),
  -- 同一个口上的 MAC 数，大于 1 表示口下面还有小交换机、AP 等。
  port_macs      INTEGER NOT NULL CHECK (port_macs >= 1),
  first_seen     TEXT NOT NULL,
  last_seen      TEXT NOT NULL,
  PRIMARY KEY (workspace_id, mac, first_seen)
) STRICT;
CREATE INDEX port_attachments_port ON port_attachments (workspace_id, port_id, last_seen);
CREATE INDEX port_attachments_seen ON port_attachments (workspace_id, last_seen);

CREATE TABLE address_macs (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  ip             TEXT NOT NULL CHECK (length(ip) BETWEEN 2 AND 64),
  mac            TEXT NOT NULL CHECK (length(mac) = 17),
  first_seen     TEXT NOT NULL,
  last_seen      TEXT NOT NULL,
  PRIMARY KEY (workspace_id, ip, mac, first_seen)
) STRICT;
CREATE INDEX address_macs_mac ON address_macs (workspace_id, mac, last_seen);
CREATE INDEX address_macs_seen ON address_macs (workspace_id, last_seen);
