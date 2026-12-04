CREATE TABLE exchange_accounts (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    exchange TEXT NOT NULL CHECK (exchange IN ('binance', 'bybit', 'okx')),
    environment TEXT NOT NULL CHECK (environment IN ('testnet', 'live')),
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    encrypted_credentials BLOB NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
