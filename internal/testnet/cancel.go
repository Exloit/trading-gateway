package testnet

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/executor"
)

var ErrOrderNotOpen = errors.New("testnet order is not open")

// RequestCancellation durably records a request from the local administrator.
func RequestCancellation(ctx context.Context, db *sql.DB, taskID int64, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE execution_intents SET cancel_requested_at_ms=?
  WHERE task_id=? AND status IN ('submitted','partially_filled','unknown','submitting')
    AND cancel_requested_at_ms IS NULL`, now.UnixMilli(), taskID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var existing bool
		err = tx.QueryRowContext(ctx, `SELECT cancel_requested_at_ms IS NOT NULL AND
   status IN ('submitted','partially_filled','unknown','submitting') FROM execution_intents WHERE task_id=?`, taskID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !existing) {
			return ErrOrderNotOpen
		}
		if err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, "INSERT INTO audit_logs(event) VALUES ('testnet_order_cancel_requested')"); err != nil {
		return err
	}
	return tx.Commit()
}

func (w *Worker) cancelIfRequested(ctx context.Context, venue Venue, taskID int64) error {
	var payload, orderID string
	err := w.db.QueryRowContext(ctx, `UPDATE execution_intents SET cancel_attempted_at_ms=?
  WHERE task_id=? AND status IN ('submitted','partially_filled') AND exchange_order_id <> ''
    AND cancel_requested_at_ms IS NOT NULL AND cancel_attempted_at_ms IS NULL
  RETURNING request,exchange_order_id`, time.Now().UnixMilli(), taskID).Scan(&payload, &orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var order exchange.OrderRequest
	if err := json.Unmarshal([]byte(payload), &order); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A cancellation acknowledgment can be asynchronous. Keep using the order query
	// as the source of truth, including when the request times out.
	_, _ = venue.CancelOrder(order.Symbol, orderID)
	err = executor.Reconcile(ctx, w.db, venue, taskID, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
