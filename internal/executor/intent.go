package executor

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/storage"
)

type Venue interface {
	PlaceOrder(exchange.OrderRequest) (exchange.Order, error)
	GetOrder(symbol, exchangeID, clientID string) (exchange.Order, error)
}

// Submit records ownership of the single submission attempt before calling the venue.
// The caller must finish sizing and route checks before obtaining a submission intent.
func Submit(ctx context.Context, db *sql.DB, venue Venue, lease storage.Lease, req exchange.OrderRequest, now time.Time) error {
	if req.Symbol == "" || (req.Side != "buy" && req.Side != "sell") ||
		(req.Type != "market" && req.Type != "limit") || !req.Amount.IsPositive() ||
		(req.Type == "limit" && !req.Price.IsPositive()) {
		return errors.New("invalid submission request")
	}
	hash := sha256.Sum256(fmt.Appendf(nil, "order:%d:%d:%s:%s", lease.ID, lease.AlertID, lease.AccountID, lease.BindingID))
	req.ClientID = hex.EncodeToString(hash[:16])
	if err := recordIntent(ctx, db, lease, req, now); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	order, err := venue.PlaceOrder(req)
	if err != nil {
		order = exchange.Order{Status: "unknown"}
	}
	return applyObservation(ctx, db, lease.ID, req.ClientID, "", order, now)
}

func recordIntent(ctx context.Context, db *sql.DB, lease storage.Lease, req exchange.OrderRequest, now time.Time) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE execution_tasks SET status='reconciling', lease_token=NULL, lease_until_ms=NULL
  WHERE id=? AND status='processing' AND lease_token=? AND lease_until_ms>?
    AND alert_id IN (SELECT id FROM webhook_alerts WHERE expires_at_ms>?)
    AND NOT EXISTS (SELECT 1 FROM settings WHERE key='paused' AND value='true')`,
		lease.ID, lease.Token, now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return storage.ErrLeaseLost
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO execution_intents (task_id,client_order_id,request,status,created_at_ms,updated_at_ms)
  VALUES (?,?,?,'submitting',?,?)`, lease.ID, req.ClientID, string(payload), now.UnixMilli(), now.UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// Reconcile only reads the venue. A missing or ambiguous response never triggers another submission.
func Reconcile(ctx context.Context, db *sql.DB, venue Venue, taskID int64, now time.Time) error {
	var payload, exchangeID, clientID string
	err := db.QueryRowContext(ctx, `SELECT request,exchange_order_id,client_order_id FROM execution_intents
  WHERE task_id=? AND status IN ('submitting','submitted','partially_filled','unknown')`, taskID).
		Scan(&payload, &exchangeID, &clientID)
	if err != nil {
		return err
	}
	var req exchange.OrderRequest
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	order, err := venue.GetOrder(req.Symbol, exchangeID, clientID)
	if err != nil || (exchangeID == "" && order.ClientID != clientID) {
		order = exchange.Order{Status: "unknown"}
	}
	return applyObservation(ctx, db, taskID, clientID, exchangeID, order, now)
}

func applyObservation(ctx context.Context, db *sql.DB, id int64, clientID, knownID string, o exchange.Order, now time.Time) error {
	if (o.ClientID != "" && o.ClientID != clientID) || (knownID != "" && o.ID != "" && o.ID != knownID) {
		o = exchange.Order{Status: "unknown"}
	}
	switch o.Status {
	case "filled", "submitted", "partially_filled", "cancelled", "rejected":
	default:
		o.Status = "unknown"
	}
	if o.Filled.IsNegative() || o.Average.IsNegative() {
		o = exchange.Order{Status: "unknown"}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state, priorFill string
	err = tx.QueryRowContext(ctx, `UPDATE execution_intents SET status=status WHERE task_id=?
  AND status IN ('submitting','submitted','partially_filled','unknown') RETURNING status,filled_quantity`, id).Scan(&state, &priorFill)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	filled, err := decimal.NewFromString(priorFill)
	if err != nil {
		return err
	}
	if o.Filled.LessThan(filled) || (o.Status == "unknown" && (state == "submitted" || state == "partially_filled")) ||
		(o.Status == "submitted" && state == "partially_filled") {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE execution_intents SET status=?,
  exchange_order_id=COALESCE(NULLIF(?,''),exchange_order_id),filled_quantity=?,average_price=?,updated_at_ms=? WHERE task_id=?`,
		o.Status, o.ID, o.Filled.String(), o.Average.String(), now.UnixMilli(), id); err != nil {
		return err
	}
	taskState, reason := "", ""
	switch o.Status {
	case "filled", "cancelled":
		taskState = "completed"
	case "rejected":
		taskState, reason = "rejected", "exchange_rejected"
	}
	if taskState != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE execution_tasks SET status=?,error_code=? WHERE id=? AND status='reconciling'", taskState, reason, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
