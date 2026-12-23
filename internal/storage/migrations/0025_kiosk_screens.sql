-- 大屏免登录链接可以指定能看哪些屏，并记下名称。旧凭据只能看赛事大屏。
-- code 是 6 位数字的短地址（/s/482613），要随时能在页面上看到、照着打，
-- 所以存原文；用过的号码留在表里，不再发第二次。
ALTER TABLE kiosk_tokens ADD COLUMN screens TEXT NOT NULL DEFAULT 'tournament' CHECK (length(screens) BETWEEN 1 AND 64);
ALTER TABLE kiosk_tokens ADD COLUMN name TEXT NOT NULL DEFAULT '' CHECK (length(name) <= 64);
ALTER TABLE kiosk_tokens ADD COLUMN code TEXT CHECK (code IS NULL OR code GLOB '[1-9][0-9][0-9][0-9][0-9][0-9]');
CREATE UNIQUE INDEX kiosk_tokens_code ON kiosk_tokens (code) WHERE code IS NOT NULL;
