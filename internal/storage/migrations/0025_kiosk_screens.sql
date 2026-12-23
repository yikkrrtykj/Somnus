-- 大屏免登录链接可以指定能看哪些屏，并记下名称。旧凭据只能看赛事大屏。
ALTER TABLE kiosk_tokens ADD COLUMN screens TEXT NOT NULL DEFAULT 'tournament' CHECK (length(screens) BETWEEN 1 AND 64);
ALTER TABLE kiosk_tokens ADD COLUMN name TEXT NOT NULL DEFAULT '' CHECK (length(name) <= 64);
