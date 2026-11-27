-- Preview exposures approved by the user (reconciled against the worker), and
-- the macOS VM environment kind.
CREATE TABLE previews (
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	preview_id TEXT NOT NULL,
	service TEXT NOT NULL DEFAULT '',
	mode TEXT NOT NULL CHECK (mode IN ('lan','vpn')),
	interface TEXT NOT NULL DEFAULT '',
	address TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL,
	allow_all INTEGER NOT NULL DEFAULT 0,
	allow_sensitive INTEGER NOT NULL DEFAULT 0,
	approved_at INTEGER NOT NULL,
	PRIMARY KEY (workspace_id, preview_id)
);

CREATE TABLE environments_new (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('local','ssh','wsl','macvm')),
	config TEXT NOT NULL DEFAULT '{}',
	last_seq INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO environments_new SELECT * FROM environments;
DROP TABLE environments;
ALTER TABLE environments_new RENAME TO environments;
