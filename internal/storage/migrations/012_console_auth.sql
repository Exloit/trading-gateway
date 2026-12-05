CREATE TABLE console_admins (
    username TEXT PRIMARY KEY,
    password_hash BLOB NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE console_sessions (
    digest BLOB PRIMARY KEY,
    username TEXT NOT NULL REFERENCES console_admins(username) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
);

CREATE INDEX console_sessions_by_user ON console_sessions (username);
CREATE INDEX console_sessions_by_expiry ON console_sessions (expires_at);

CREATE TABLE console_audit (
    id INTEGER PRIMARY KEY,
    actor TEXT NOT NULL,
    operation TEXT NOT NULL,
    target TEXT NOT NULL,
    result TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
