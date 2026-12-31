-- 试跑模式取消：当时没有发出的通知归到“未启用发送”。
UPDATE notification_deliveries SET state = 'suppressed_disabled' WHERE state = 'suppressed_shadow';
-- 早先导入用的两张表由程序删除（migrate.go，dropEmpty）：有内容的留着不动。
