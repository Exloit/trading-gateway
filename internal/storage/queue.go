package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

var ErrQueueEmpty = errors.New("no task ready")
var ErrLeaseLost = errors.New("task lease lost")

type Lease struct {
	ID        int64
	AlertID   int64
	BindingID string
	AccountID string
	Market    string
	Token     string
}

func Claim(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration) (Lease, error) {
	return claim(ctx, db, now, ttl, "", "", "", "", "", false)
}

func ClaimAccount(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration, accountID string) (Lease, error) {
	if accountID == "" {
		return Lease{}, errors.New("account ID is required")
	}
	return claim(ctx, db, now, ttl, accountID, "", "", "", "", false)
}

func ClaimTestnetSpot(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration, accountID, venue string) (Lease, error) {
	if accountID == "" {
		return Lease{}, errors.New("account ID is required")
	}
	if venue != "okx" && venue != "bybit" {
		return Lease{}, errors.New("unsupported spot testnet exchange")
	}
	return claim(ctx, db, now, ttl, accountID, venue, "spot", "testnet", "testnet", false)
}

func ClaimTestnetPerpetual(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration, accountID, venue string) (Lease, error) {
	if accountID == "" {
		return Lease{}, errors.New("account ID is required")
	}
	if venue != "bybit" && venue != "okx" {
		return Lease{}, errors.New("unsupported perpetual testnet exchange")
	}
	return claim(ctx, db, now, ttl, accountID, venue, "usdt_perpetual", "testnet", "testnet", false)
}

func ClaimBinanceDemo(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration, accountID, market string) (Lease, error) {
	if accountID == "" || (market != "spot" && market != "usdt_perpetual") {
		return Lease{}, errors.New("invalid Binance demo account or market")
	}
	return claim(ctx, db, now, ttl, accountID, "binance", market, "testnet", "demo", false)
}

func ClaimLive(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration, accountID, venue, market string, portfolioMargin bool) (Lease, error) {
	if accountID == "" || (portfolioMargin && (venue != "binance" || market != "usdt_perpetual")) || (venue != "binance" && venue != "bybit") || (market != "spot" && market != "usdt_perpetual") {
		return Lease{}, errors.New("invalid live account or market")
	}
	return claim(ctx, db, now, ttl, accountID, venue, market, "live", "testnet", portfolioMargin)
}

func claim(ctx context.Context, db *sql.DB, now time.Time, ttl time.Duration, accountID, venue, market, environment, network string, portfolioMargin bool) (Lease, error) {
	if ttl < time.Millisecond {
		return Lease{}, fmt.Errorf("task lease duration must be positive")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Lease{}, err
	}
	token := hex.EncodeToString(random[:])
	millis := now.UnixMilli()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Lease{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE execution_tasks SET status = 'expired', error_code = 'signal_expired',
   lease_token = NULL, lease_until_ms = NULL
   WHERE (status = 'pending' OR (status = 'processing' AND lease_until_ms <= ?))
     AND alert_id IN (SELECT id FROM webhook_alerts WHERE expires_at_ms <= ?)`, millis, millis); err != nil {
		return Lease{}, err
	}
	var lease Lease
	err = tx.QueryRowContext(ctx, `UPDATE execution_tasks SET status = 'processing', lease_token = ?, lease_until_ms = ?
   WHERE id = (SELECT candidate.id FROM execution_tasks AS candidate
    WHERE (status = 'pending' OR (status = 'processing' AND lease_until_ms <= ?))
      AND (? = '' OR candidate.account_id = ?)
      AND (? <> '' OR NOT EXISTS (
        SELECT 1 FROM exchange_accounts a WHERE a.id=candidate.account_id AND a.environment='live'
      ))
      AND (? = '' OR (
        candidate.market = ?
        AND EXISTS (SELECT 1 FROM exchange_accounts a WHERE a.id = candidate.account_id AND a.enabled = 1 AND a.exchange = ? AND a.environment = ? AND a.network = ? AND a.portfolio_margin = ?)
        AND NOT EXISTS (
          SELECT 1 FROM execution_tasks active
          WHERE active.account_id = candidate.account_id AND active.id <> candidate.id
            AND (active.status = 'reconciling' OR (active.status = 'processing' AND active.lease_until_ms > ?))
        )
      ))
      AND NOT EXISTS (SELECT 1 FROM settings WHERE key = 'paused' AND value = 'true')
    ORDER BY candidate.reversal_parent_id IS NULL, candidate.id LIMIT 1)
   RETURNING id, alert_id, binding_id, account_id, market, lease_token`,
		token, now.Add(ttl).UnixMilli(), millis, accountID, accountID, venue, venue, market, venue, environment, network, portfolioMargin, millis).Scan(&lease.ID, &lease.AlertID, &lease.BindingID, &lease.AccountID, &lease.Market, &lease.Token)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Lease{}, err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return Lease{}, commitErr
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Lease{}, ErrQueueEmpty
	}
	return lease, nil
}

func Finish(ctx context.Context, db *sql.DB, lease Lease, now time.Time, errorCode string) error {
	status := "completed"
	if errorCode != "" {
		status = "failed"
	}
	result, err := db.ExecContext(ctx, `UPDATE execution_tasks
   SET status = ?, error_code = ?, lease_token = NULL, lease_until_ms = NULL
   WHERE id = ? AND status = 'processing' AND lease_token = ? AND lease_until_ms > ?`,
		status, errorCode, lease.ID, lease.Token, now.UnixMilli())
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrLeaseLost
	}
	return nil
}
