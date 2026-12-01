-- Usage monitoring database (usage.db), kept apart from the application
-- database so it can be backed up, restored or wiped on its own. It has no
-- foreign keys to workspaces or sessions: usage history survives their
-- deletion. It never stores prompts, responses, tool output or credentials.
CREATE TABLE usage_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	event_key TEXT NOT NULL UNIQUE,
	source_event_id TEXT NOT NULL DEFAULT '',
	ts INTEGER NOT NULL,
	provider TEXT NOT NULL,
	agent TEXT NOT NULL,
	agent_version TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	workspace_id TEXT NOT NULL DEFAULT '',
	workspace_name TEXT NOT NULL DEFAULT '',
	app_session_id TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	parent_session_id TEXT NOT NULL DEFAULT '',
	execution_id TEXT NOT NULL DEFAULT '',
	subagent INTEGER NOT NULL DEFAULT 0,
	auth_type TEXT NOT NULL DEFAULT 'unknown' CHECK (auth_type IN ('subscription','api','unknown')),
	input_tokens INTEGER,
	output_tokens INTEGER,
	cache_read_tokens INTEGER,
	cache_write_tokens INTEGER,
	cache_write_5m INTEGER,
	cache_write_1h INTEGER,
	reasoning_tokens INTEGER,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cost_nanos INTEGER,
	currency TEXT NOT NULL DEFAULT '',
	pricing_version TEXT NOT NULL DEFAULT '',
	collection_source TEXT NOT NULL CHECK (collection_source IN ('live','session_log','import')),
	execution_environment TEXT NOT NULL DEFAULT 'unknown' CHECK (execution_environment IN ('container','host','unknown')),
	environment_id TEXT NOT NULL DEFAULT '',
	source_installation_id TEXT NOT NULL DEFAULT '',
	source_project_id TEXT NOT NULL DEFAULT '',
	source_project_name TEXT NOT NULL DEFAULT '',
	metadata TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX usage_ts ON usage_records(ts);
CREATE INDEX usage_ws_ts ON usage_records(workspace_id, ts);
CREATE INDEX usage_agent_ts ON usage_records(agent, ts);
CREATE INDEX usage_model_ts ON usage_records(model, ts);
CREATE INDEX usage_env_ts ON usage_records(execution_environment, ts);
CREATE INDEX usage_session ON usage_records(agent, session_id);
CREATE INDEX usage_app_session ON usage_records(app_session_id);

-- Identities of deleted records, so that re-reading the same session files
-- does not silently import deleted usage again.
CREATE TABLE usage_tombstones (
	event_key TEXT PRIMARY KEY,
	deleted_at INTEGER NOT NULL
);

-- Read position per source file (source = "host", "manual" or "env:<id>").
CREATE TABLE usage_checkpoints (
	source TEXT NOT NULL,
	path TEXT NOT NULL,
	agent TEXT NOT NULL,
	offset INTEGER NOT NULL,
	size INTEGER NOT NULL,
	mtime INTEGER NOT NULL,
	head TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT '',
	partial INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (source, path)
);

-- Sessions whose usage may be incomplete (interrupted agents, container
-- failures, unreadable records).
CREATE TABLE usage_incomplete (
	agent TEXT NOT NULL,
	session_id TEXT NOT NULL,
	reason TEXT NOT NULL,
	at INTEGER NOT NULL,
	PRIMARY KEY (agent, session_id)
);

CREATE TABLE usage_collectors (
	id TEXT PRIMARY KEY,
	data TEXT NOT NULL
);

CREATE TABLE usage_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE usage_subscriptions (
	id TEXT PRIMARY KEY,
	data TEXT NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE usage_budgets (
	id TEXT PRIMARY KEY,
	data TEXT NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE usage_budget_alerts (
	budget_id TEXT NOT NULL,
	period TEXT NOT NULL,
	threshold INTEGER NOT NULL,
	fired_at INTEGER NOT NULL,
	PRIMARY KEY (budget_id, period, threshold)
);
