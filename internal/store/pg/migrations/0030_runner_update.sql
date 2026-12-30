-- A runner's latest update request (#191): an admin's "Update now" sets update_state 'pending' with a new
-- update_request_id and update_target (the server's version); the runner reports how it went for that id.
-- '' is no request.
ALTER TABLE runners ADD COLUMN update_state TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN update_target TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN update_request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN update_error TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN update_state_at TIMESTAMPTZ;
