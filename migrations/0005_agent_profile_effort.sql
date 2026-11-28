-- Default effort level for new conversations of a workspace ('' = the
-- agent's default).
ALTER TABLE agent_profiles ADD COLUMN effort TEXT NOT NULL DEFAULT '';
