-- Preview exposures are approved for a network scope (private = LAN + VPN,
-- lan, vpn) instead of a particular interface or address. Existing approvals
-- keep their lan/vpn scope.
CREATE TABLE previews_new (
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	preview_id TEXT NOT NULL,
	service TEXT NOT NULL DEFAULT '',
	mode TEXT NOT NULL CHECK (mode IN ('private','lan','vpn')),
	port INTEGER NOT NULL,
	allow_sensitive INTEGER NOT NULL DEFAULT 0,
	approved_at INTEGER NOT NULL,
	PRIMARY KEY (workspace_id, preview_id)
);
INSERT INTO previews_new SELECT workspace_id, preview_id, service, mode, port, allow_sensitive, approved_at FROM previews;
DROP TABLE previews;
ALTER TABLE previews_new RENAME TO previews;
