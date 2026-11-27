-- Per-conversation effort level, and the model the agent reports it is
-- actually running (kept apart from the user's choice, which may be an alias
-- such as "opus").
ALTER TABLE sessions ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN active_model TEXT NOT NULL DEFAULT '';
