-- action_connector_ids are the action connectors this agent's deliverables may be handed to once a human
-- approves them. create_deliverable offers their names; with one, it is preset. Like tool_connector_ids,
-- no FK: ids of deleted connectors are skipped.
ALTER TABLE agents ADD COLUMN action_connector_ids UUID[] NOT NULL DEFAULT '{}';
