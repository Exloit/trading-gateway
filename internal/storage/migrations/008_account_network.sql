ALTER TABLE exchange_accounts ADD COLUMN network TEXT NOT NULL DEFAULT 'testnet'
    CHECK (network IN ('testnet', 'demo'));
