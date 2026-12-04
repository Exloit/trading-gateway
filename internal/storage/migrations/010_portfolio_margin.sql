ALTER TABLE exchange_accounts ADD COLUMN portfolio_margin INTEGER NOT NULL DEFAULT 0
 CHECK (portfolio_margin IN (0,1) AND (portfolio_margin=0 OR (exchange='binance' AND environment='live')));
