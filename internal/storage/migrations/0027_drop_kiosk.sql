-- 看的页面和大屏都不用登录了：免登录链接和 6 位数字短地址整套不再需要。
-- 发过的凭据、它们的会话和身份一起删掉；审计记录保留。
DELETE FROM sessions WHERE principal_id IN (SELECT id FROM principals WHERE kind = 'kiosk');
DELETE FROM role_bindings WHERE role = 'kiosk' OR principal_id IN (SELECT id FROM principals WHERE kind = 'kiosk');
DROP TABLE kiosk_tokens;
DELETE FROM principals WHERE kind = 'kiosk';
