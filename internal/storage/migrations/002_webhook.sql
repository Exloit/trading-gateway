CREATE TABLE webhook_alerts (
    id INTEGER PRIMARY KEY,
    strategy_id TEXT NOT NULL,
    signal_id TEXT NOT NULL,
    payload TEXT NOT NULL,
    received_at_ms INTEGER NOT NULL,
    expires_at_ms INTEGER NOT NULL,
    UNIQUE(strategy_id, signal_id)
);

CREATE TABLE execution_tasks (
    id INTEGER PRIMARY KEY,
    alert_id INTEGER NOT NULL REFERENCES webhook_alerts(id),
    binding_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    market TEXT NOT NULL CHECK (market IN ('spot', 'usdt_perpetual')),
    status TEXT NOT NULL CHECK (status IN ('pending', 'processing', 'reconciling', 'completed', 'failed', 'expired', 'rejected')),
    error_code TEXT NOT NULL DEFAULT '',
    route TEXT NOT NULL DEFAULT '{}',
    lease_token TEXT,
    lease_until_ms INTEGER,
    UNIQUE(alert_id, binding_id)
);

CREATE INDEX execution_tasks_by_status ON execution_tasks (status, id);

CREATE TABLE audit_logs (
    id INTEGER PRIMARY KEY,
    event TEXT NOT NULL,
    recorded_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
