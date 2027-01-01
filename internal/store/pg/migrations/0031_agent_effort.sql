-- Per-agent thinking effort (#206): agents.effort is the level the agent asks for ('' = the connector's
-- setting, else the provider's or CLI's default); agent_runs.effort is the level the run actually used
-- ('' = none set, or the runner didn't confirm it).
ALTER TABLE agents ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN effort TEXT NOT NULL DEFAULT '';
