ALTER TABLE execution_intents ADD COLUMN cancel_requested_at_ms INTEGER;
ALTER TABLE execution_intents ADD COLUMN cancel_attempted_at_ms INTEGER;
