package simulation

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/storage"
)

func crosses(side string, market, limit decimal.Decimal) bool {
	return (side == "buy" && market.LessThanOrEqual(limit)) || (side == "sell" && market.GreaterThanOrEqual(limit))
}

func creditBalance(ctx context.Context, tx *sql.Tx, account, asset string, amount decimal.Decimal) error {
	current, err := balance(ctx, tx, account, asset)
	if err != nil {
		return err
	}
	return writeBalance(ctx, tx, account, asset, current.Add(amount))
}

func cancel(ctx context.Context, tx *sql.Tx, lease storage.Lease, symbol, orderID string, now time.Time) error {
	var id int64
	var asset, amount string
	err := tx.QueryRowContext(ctx, `UPDATE orders SET status='cancelled', updated_at_ms=?
  WHERE account_id=? AND symbol=? AND client_order_id=? AND status='submitted'
  RETURNING id, reserved_asset, reserved_amount`, now.UnixMilli(), lease.AccountID, symbol, orderID).Scan(&id, &asset, &amount)
	if errors.Is(err, sql.ErrNoRows) {
		return settle(ctx, tx, lease.ID, "rejected", "order_not_open")
	}
	if err != nil {
		return err
	}
	if err := release(ctx, tx, id, lease.AccountID, asset, amount); err != nil {
		return err
	}
	return settle(ctx, tx, lease.ID, "completed", "")
}

// Sync simulates fills of working limit orders at the configured quotes.
func Sync(ctx context.Context, db *sql.DB, account string, config Account, now time.Time) error {
	for symbol, raw := range config.Prices {
		market, err := parse(raw)
		if err != nil || !market.IsPositive() {
			continue
		}
		if err := syncMarket(ctx, db, account, symbol, market, now); err != nil {
			return err
		}
	}
	return nil
}

func syncMarket(ctx context.Context, db *sql.DB, account, symbol string, market decimal.Decimal, now time.Time) error {
	// The process holds no network requests while a SQLite write transaction is open.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id, side, quantity, limit_price, reserved_amount FROM orders
  WHERE account_id=? AND symbol=? AND status='submitted' ORDER BY id`, account, symbol)
	if err != nil {
		return err
	}
	type resting struct {
		id                     int64
		side, qty, limit, held string
	}
	var candidates []resting
	for rows.Next() {
		var order resting
		if err := rows.Scan(&order.id, &order.side, &order.qty, &order.limit, &order.held); err != nil {
			rows.Close()
			return err
		}
		candidates = append(candidates, order)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	base, quote, _ := strings.Cut(symbol, "/")
	for _, order := range candidates {
		limit, err := decimal.NewFromString(order.limit)
		if err != nil {
			return err
		}
		if !crosses(order.side, market, limit) {
			continue
		}
		qty, err := decimal.NewFromString(order.qty)
		if err != nil {
			return err
		}
		held, err := decimal.NewFromString(order.held)
		if err != nil {
			return err
		}
		notional := qty.Mul(market)
		if order.side == "buy" {
			if err := creditBalance(ctx, tx, account, base, qty); err != nil {
				return err
			}
			if err := creditBalance(ctx, tx, account, quote, held.Sub(notional)); err != nil {
				return err
			}
		} else if err := creditBalance(ctx, tx, account, quote, notional); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET status='filled', filled_quantity=quantity,
   average_price=?, reserved_asset='',reserved_amount='0',updated_at_ms=? WHERE id=?`, market.String(), now.UnixMilli(), order.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Working buys may fill and working sells can be cancelled. Both remain exposed until terminal.
func workingExposure(ctx context.Context, tx *sql.Tx, account, symbol string) (decimal.Decimal, error) {
	rows, err := tx.QueryContext(ctx, `SELECT quantity FROM orders
	 WHERE account_id=? AND symbol=? AND status='submitted'`, account, symbol)
	if err != nil {
		return decimal.Zero, err
	}
	defer rows.Close()
	total := decimal.Zero
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return decimal.Zero, err
		}
		qty, err := decimal.NewFromString(raw)
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Add(qty)
	}
	return total, rows.Err()
}

// CancelLocalOrder releases funds for an open local order in the same transaction.
func CancelLocalOrder(ctx context.Context, db *sql.DB, id int64, now time.Time) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var account, asset, amount string
	err = tx.QueryRowContext(ctx, `UPDATE orders SET status='cancelled', updated_at_ms=?
  WHERE id=? AND status='submitted' RETURNING account_id, reserved_asset, reserved_amount`, now.UnixMilli(), id).
		Scan(&account, &asset, &amount)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := release(ctx, tx, id, account, asset, amount); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO audit_logs (event) VALUES ('cancel_simulated_order')"); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func release(ctx context.Context, tx *sql.Tx, id int64, account, asset, amount string) error {
	held, err := decimal.NewFromString(amount)
	if err != nil {
		return err
	}
	if err := creditBalance(ctx, tx, account, asset, held); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE orders SET reserved_asset='', reserved_amount='0' WHERE id=?`, id)
	return err
}
