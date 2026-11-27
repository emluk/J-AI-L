-- Initial schema.
CREATE TABLE environments (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('local','ssh','wsl')),
	config TEXT NOT NULL DEFAULT '{}',
	last_seq INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE authentication_profiles (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	scope TEXT NOT NULL CHECK (scope IN ('shared','client','workspace')),
	kind TEXT NOT NULL CHECK (kind IN ('subscription','apikey')),
	created_at INTEGER NOT NULL
);
CREATE TABLE agent_profiles (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	agent TEXT NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	permission_mode TEXT NOT NULL DEFAULT 'default',
	created_at INTEGER NOT NULL
);
CREATE TABLE workspaces (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	environment_id TEXT NOT NULL REFERENCES environments(id),
	template TEXT NOT NULL,
	agent_profile_id TEXT NOT NULL REFERENCES agent_profiles(id),
	auth_profile_id TEXT NOT NULL REFERENCES authentication_profiles(id),
	project_dir TEXT NOT NULL DEFAULT '',
	network_id TEXT NOT NULL DEFAULT '',
	resources TEXT NOT NULL DEFAULT '{}',
	network TEXT NOT NULL DEFAULT '{}',
	allow_docker INTEGER NOT NULL DEFAULT 1,
	env TEXT NOT NULL DEFAULT '{}',
	archived INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	agent TEXT NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	permission_mode TEXT NOT NULL DEFAULT 'default',
	provider_session_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'idle',
	cost_usd REAL NOT NULL DEFAULT 0,
	context_tokens INTEGER NOT NULL DEFAULT 0,
	context_window INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX sessions_ws ON sessions(workspace_id, updated_at);
CREATE TABLE messages (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	role TEXT NOT NULL,
	text TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX messages_session ON messages(session_id, created_at);
CREATE TABLE events (
	environment_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	id TEXT NOT NULL,
	workspace_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	type TEXT NOT NULL,
	ts INTEGER NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (environment_id, seq)
);
CREATE INDEX events_session ON events(session_id, seq);
CREATE TABLE artifacts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	session_id TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL,
	kind TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	UNIQUE (workspace_id, path)
);
CREATE TABLE application_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
