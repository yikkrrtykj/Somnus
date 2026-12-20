-- #242：Ping 刷新每次都要找出“其他工作区仍打开或在历史范围内关闭的窗口”
-- （workspace_id <> ? AND (valid_to IS NULL OR valid_to > ?)）。已有的两个
-- 索引都以 workspace_id 或 address 开头，这个条件只能全表扫描；按 valid_to
-- 建索引后只读需要的行。
CREATE INDEX ping_target_windows_valid_to
  ON ping_target_windows (valid_to);
