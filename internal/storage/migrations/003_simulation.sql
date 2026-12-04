CREATE TABLE simulated_accounts (
    id TEXT PRIMARY KEY NOT NULL
);

CREATE TABLE simulated_balances (
    account_id TEXT NOT NULL REFERENCES simulated_accounts(id),
    asset TEXT NOT NULL,
    amount TEXT NOT NULL,
    PRIMARY KEY (account_id, asset)
);

CREATE TABLE orders (
    id INTEGER PRIMARY KEY,
    task_id INTEGER NOT NULL REFERENCES execution_tasks(id),
    leg INTEGER NOT NULL DEFAULT 1,
    account_id TEXT NOT NULL,
    client_order_id TEXT NOT NULL UNIQUE,
    symbol TEXT NOT NULL,
    side TEXT NOT NULL,
    order_type TEXT NOT NULL,
    status TEXT NOT NULL,
    quantity TEXT NOT NULL,
    filled_quantity TEXT NOT NULL,
    average_price TEXT NOT NULL,
    limit_price TEXT NOT NULL DEFAULT '0',
    reserved_asset TEXT NOT NULL DEFAULT '',
    reserved_amount TEXT NOT NULL DEFAULT '0',
    created_at_ms INTEGER NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    UNIQUE(task_id, leg)
);

CREATE TABLE simulated_positions (
    account_id TEXT NOT NULL REFERENCES simulated_accounts(id),
    symbol TEXT NOT NULL,
    quantity TEXT NOT NULL,
    entry_price TEXT NOT NULL,
    margin TEXT NOT NULL,
    leverage INTEGER NOT NULL,
    PRIMARY KEY(account_id, symbol)
);
