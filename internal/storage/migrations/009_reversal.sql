ALTER TABLE execution_tasks ADD COLUMN reversal_open_action TEXT NOT NULL DEFAULT ''
    CHECK (reversal_open_action IN ('', 'open_long', 'open_short'));
ALTER TABLE execution_tasks ADD COLUMN reversal_parent_id INTEGER REFERENCES execution_tasks(id);
CREATE UNIQUE INDEX execution_tasks_reversal_parent ON execution_tasks(reversal_parent_id)
    WHERE reversal_parent_id IS NOT NULL;
