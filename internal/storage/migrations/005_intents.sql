CREATE TABLE execution_intents (
    task_id INTEGER PRIMARY KEY REFERENCES execution_tasks(id),
    client_order_id TEXT NOT NULL UNIQUE,
    request TEXT NOT NULL,
    exchange_order_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN (
        'submitting', 'submitted', 'partially_filled', 'filled', 'cancelled', 'rejected', 'unknown'
    )),
    filled_quantity TEXT NOT NULL DEFAULT '0',
    average_price TEXT NOT NULL DEFAULT '0',
    created_at_ms INTEGER NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE INDEX execution_intents_active ON execution_intents (status, updated_at_ms);
