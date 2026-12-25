package storage

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate initializes the schema and records each applied migration atomically.
func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer tx.Rollback()

	// Take the SQLite write lock before reading migration versions.
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
 )`); err != nil {
		return fmt.Errorf("initialize schema migrations: %w", err)
	}
	for index, file := range []string{"migrations/001_settings.sql", "migrations/002_webhook.sql", "migrations/003_simulation.sql", "migrations/004_accounts.sql", "migrations/005_intents.sql", "migrations/006_strategies.sql", "migrations/007_order_cancellation.sql", "migrations/008_account_network.sql", "migrations/009_reversal.sql", "migrations/010_portfolio_margin.sql", "migrations/011_feishu_outbox.sql", "migrations/012_console_auth.sql", "migrations/013_strategy_secret_ciphertext.sql"} {
		version := index + 1
		var applied bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = ?)", version).Scan(&applied)
		if err != nil {
			return fmt.Errorf("query migration %d: %w", version, err)
		}
		if applied {
			continue
		}
		script, err := migrations.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read migration %d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("apply migration %d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", version); err != nil {
			return fmt.Errorf("record migration %d: %w", version, err)
		}
	}
	return tx.Commit()
}
