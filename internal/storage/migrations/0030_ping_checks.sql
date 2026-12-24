-- A device added on the Ping page may be checked by a TCP connection or an
-- HTTP request instead of ICMP, on an address that is pinged already.
ALTER TABLE custom_ping_targets ADD COLUMN probe TEXT NOT NULL DEFAULT 'icmp' CHECK (probe IN ('icmp', 'tcp', 'http', 'https'));
ALTER TABLE custom_ping_targets ADD COLUMN port INTEGER NOT NULL DEFAULT 0 CHECK (port BETWEEN 0 AND 65535 AND (port = 0) = (probe = 'icmp'));
ALTER TABLE custom_ping_targets ADD COLUMN path TEXT NOT NULL DEFAULT '' CHECK (length(path) <= 256 AND (path = '' OR probe IN ('http', 'https')));

DROP INDEX custom_ping_identity;
CREATE UNIQUE INDEX custom_ping_identity ON custom_ping_targets (workspace_id, kind, address, probe, port, path);

-- The one the infrastructure screen shows beside the firewall and the
-- gateways (a DNS server, mostly).
ALTER TABLE custom_ping_targets ADD COLUMN on_wall INTEGER NOT NULL DEFAULT 0 CHECK (on_wall IN (0, 1));
CREATE UNIQUE INDEX custom_ping_on_wall ON custom_ping_targets (workspace_id) WHERE on_wall = 1;
