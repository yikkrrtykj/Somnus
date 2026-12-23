-- 已经发过上线卡的交换机、防火墙和 AP，以及当时的名称。不在这里的就是新
-- 设备，名称和这里不同的就是改了名。随卡片在同一个事务里写入，所以重启后
-- 不会重发，也不会漏发。
CREATE TABLE known_devices (
  workspace_id   TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  device_id      TEXT NOT NULL CHECK (length(device_id) BETWEEN 1 AND 128),
  name           TEXT NOT NULL CHECK (length(name) <= 255),
  known_at       TEXT NOT NULL,
  PRIMARY KEY (workspace_id, device_id)
) STRICT;
