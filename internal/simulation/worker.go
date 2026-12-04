package simulation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/executor"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

type Contract struct {
	Size       string `yaml:"contract_size"`
	AmountStep string `yaml:"amount_step"`
}

type Account struct {
	Contracts        map[string]Contract `yaml:"contracts"`
	MaxLeverage      int64               `yaml:"max_leverage"`
	Balances         map[string]string   `yaml:"balances"`
	Prices           map[string]string   `yaml:"prices"`
	MaxOrderNotional string              `yaml:"max_order_notional"`
}

func Initialize(ctx context.Context, db *sql.DB, accounts map[string]Account) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, account := range accounts {
		if !positive(account.MaxOrderNotional) || len(account.Prices) == 0 {
			return fmt.Errorf("invalid maximum order value or prices for simulated account %q", id)
		}
		for symbol, price := range account.Prices {
			base, quote, ok := strings.Cut(symbol, "/")
			if !ok || base == "" || base == "USDT" || (quote != "USDT" && quote != "USDT:USDT") || !positive(price) {
				return fmt.Errorf("invalid simulated spot price for account %q", id)
			}
		}
		for symbol, contract := range account.Contracts {
			if !strings.HasSuffix(symbol, "/USDT:USDT") || !positive(account.Prices[symbol]) ||
				!positive(contract.Size) || !positive(contract.AmountStep) ||
				account.MaxLeverage < 1 || account.MaxLeverage > 125 {
				return fmt.Errorf("invalid perpetual contract for simulated account %q", id)
			}
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO simulated_accounts (id) VALUES (?) ON CONFLICT DO NOTHING", id)
		if err != nil {
			return err
		}
		added, err := result.RowsAffected()
		if err != nil {
			return err
		}
		for asset, amount := range account.Balances {
			value, err := parse(amount)
			if asset == "" || err != nil || value.IsNegative() {
				return fmt.Errorf("invalid starting balance for simulated account %q", id)
			}
			if added == 1 {
				if _, err := tx.ExecContext(ctx, "INSERT INTO simulated_balances VALUES (?, ?, ?)", id, asset, value.String()); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

func positive(value string) bool {
	number, err := parse(value)
	return err == nil && number.IsPositive()
}

func parse(value string) (decimal.Decimal, error) {
	if len(value) > 49 || strings.ContainsAny(value, "eE") {
		return decimal.Zero, errors.New("invalid decimal")
	}
	return decimal.NewFromString(value)
}

func ProcessOne(ctx context.Context, db *sql.DB, accounts map[string]Account, now time.Time) error {
	ids := make([]string, 0, len(accounts))
	for id := range accounts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		lease, err := storage.ClaimAccount(ctx, db, now, 10*time.Second, id)
		if errors.Is(err, storage.ErrQueueEmpty) {
			continue
		}
		if err != nil {
			return err
		}
		return execute(ctx, db, lease, accounts[id], now)
	}
	return storage.ErrQueueEmpty
}

func execute(ctx context.Context, db *sql.DB, lease storage.Lease, account Account, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Acquire the write lock and fence execution with the active lease.
	var alertID int64
	var routeJSON string
	err = tx.QueryRowContext(ctx, `UPDATE execution_tasks SET lease_token=lease_token
  WHERE id=? AND status='processing' AND lease_token=? AND lease_until_ms>?
  RETURNING alert_id, route`, lease.ID, lease.Token, now.UnixMilli()).Scan(&alertID, &routeJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.ErrLeaseLost
	}
	if err != nil {
		return err
	}
	var paused bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key='paused' AND value='true')`).Scan(&paused); err != nil {
		return err
	}
	if paused {
		return settle(ctx, tx, lease.ID, "pending", "")
	}

	var payload string
	var expiry int64
	if err := tx.QueryRowContext(ctx, "SELECT payload, expires_at_ms FROM webhook_alerts WHERE id=?", alertID).Scan(&payload, &expiry); err != nil {
		return err
	}
	if expiry <= now.UnixMilli() {
		return settle(ctx, tx, lease.ID, "expired", "signal_expired")
	}
	var order alertOrder
	if err := json.Unmarshal([]byte(payload), &order); err != nil {
		return err
	}
	var route webhook.Binding
	if err := json.Unmarshal([]byte(routeJSON), &route); err != nil {
		return err
	}
	if len(route.Symbols) > 0 {
		mapped, ok := route.Symbols[order.Symbol]
		if !ok {
			return settle(ctx, tx, lease.ID, "rejected", "symbol_not_allowed")
		}
		order.Symbol = mapped
	}
	if lease.Market == "usdt_perpetual" {
		return executePerpetual(ctx, tx, lease, order, route, account, now)
	}
	if order.Action == "cancel" {
		return cancel(ctx, tx, lease, order.Symbol, order.OrderID, now)
	}
	if (order.OrderType != "market" && order.OrderType != "limit") || (order.Action != "buy" && order.Action != "sell") {
		return settle(ctx, tx, lease.ID, "rejected", "unsupported_simulated_instruction")
	}
	base, quote, _ := strings.Cut(order.Symbol, "/")
	price, pErr := parse(account.Prices[order.Symbol])
	cap, capErr := parse(account.MaxOrderNotional)
	if pErr != nil || !price.IsPositive() || capErr != nil || !cap.IsPositive() {
		return settle(ctx, tx, lease.ID, "rejected", "invalid_quantity_or_market")
	}
	limit := decimal.Zero
	reference := price
	fill := true
	if order.OrderType == "limit" {
		var err error
		limit, err = parse(order.Price)
		if err != nil || !limit.IsPositive() {
			return settle(ctx, tx, lease.ID, "rejected", "invalid_limit_price")
		}
		fill = crosses(order.Action, price, limit)
		reference = limit
	}
	if route.MaxOrderNotional != "" {
		maximum, err := parse(route.MaxOrderNotional)
		if err != nil || !maximum.IsPositive() {
			return settle(ctx, tx, lease.ID, "rejected", "invalid_route_notional")
		}
		cap = decimal.Min(cap, maximum)
	}
	var maxPosition decimal.Decimal
	if route.MaxPosition != "" {
		maxPosition, err = parse(route.MaxPosition)
		if err != nil || !maxPosition.IsPositive() {
			return settle(ctx, tx, lease.ID, "rejected", "invalid_route_position_limit")
		}
	}
	mode := executor.Mode(route.QuantityMode)
	rawQuantity := route.QuantityValue
	if mode == "" || mode == executor.SignalQuantity {
		mode, rawQuantity = executor.SignalQuantity, order.Quantity
	}
	value, err := parse(rawQuantity)
	if err != nil {
		return settle(ctx, tx, lease.ID, "rejected", "invalid_quantity")
	}
	debitAsset, creditAsset := quote, base
	if order.Action == "sell" {
		debitAsset, creditAsset = base, quote
	}
	available, err := balance(ctx, tx, lease.AccountID, debitAsset)
	if err != nil {
		return err
	}
	position, err := balance(ctx, tx, lease.AccountID, base)
	if err != nil {
		return err
	}
	sized, err := executor.Size(executor.Sizing{
		Mode: mode, Side: order.Action, Value: value, Price: reference, Available: available, Position: position,
		AmountStep: decimal.New(1, -18), MaximumNotional: cap,
	})
	if err != nil {
		return settle(ctx, tx, lease.ID, "rejected", "order_safety_check_failed")
	}
	qty := sized.Base
	if maxPosition.IsPositive() && order.Action == "buy" {
		working, err := workingExposure(ctx, tx, lease.AccountID, order.Symbol)
		if err != nil {
			return err
		}
		if position.Add(working).Add(qty).GreaterThan(maxPosition) {
			return settle(ctx, tx, lease.ID, "rejected", "maximum_position_exceeded")
		}
	}
	executionPrice := price
	if !fill {
		executionPrice = limit
	}
	notional := qty.Mul(executionPrice)
	if notional.GreaterThan(cap) {
		return settle(ctx, tx, lease.ID, "rejected", "maximum_notional_exceeded")
	}
	debit, credit := notional, qty
	if order.Action == "sell" {
		debit, credit = qty, notional
	}

	if err := writeBalance(ctx, tx, lease.AccountID, debitAsset, available.Sub(debit)); err != nil {
		return err
	}

	status, filled, avg := "submitted", decimal.Zero, decimal.Zero
	reservedAsset, reserved := debitAsset, debit
	if fill {
		if err := creditBalance(ctx, tx, lease.AccountID, creditAsset, credit); err != nil {
			return err
		}
		status, filled, avg = "filled", qty, price
		reservedAsset, reserved = "", decimal.Zero
	}

	sum := sha256.Sum256(fmt.Appendf(nil, "%d/%d/%s", lease.ID, alertID, lease.AccountID))
	clientOrderID := hex.EncodeToString(sum[:16])
	if _, err := tx.ExecContext(ctx, `INSERT INTO orders
  (task_id, account_id, client_order_id, symbol, side, order_type, status, quantity, filled_quantity, average_price,
   limit_price, reserved_asset, reserved_amount, created_at_ms, updated_at_ms)
  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, lease.ID, lease.AccountID, clientOrderID, order.Symbol, order.Action, order.OrderType,
		status, qty.String(), filled.String(), avg.String(), limit.String(), reservedAsset, reserved.String(),
		now.UnixMilli(), now.UnixMilli()); err != nil {
		return err
	}
	return settle(ctx, tx, lease.ID, "completed", "")
}

func settle(ctx context.Context, tx *sql.Tx, id int64, status, code string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE execution_tasks SET status=?, error_code=?, lease_token=NULL, lease_until_ms=NULL WHERE id=?`,
		status, code, id); err != nil {
		return err
	}
	return tx.Commit()
}

func balance(ctx context.Context, tx *sql.Tx, account, asset string) (decimal.Decimal, error) {
	var value string
	err := tx.QueryRowContext(ctx, "SELECT amount FROM simulated_balances WHERE account_id=? AND asset=?", account, asset).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return decimal.Zero, nil
	}
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.NewFromString(value)
}

func writeBalance(ctx context.Context, tx *sql.Tx, account, asset string, value decimal.Decimal) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO simulated_balances VALUES(?,?,?) ON CONFLICT(account_id,asset)
  DO UPDATE SET amount=excluded.amount`, account, asset, value.String())
	return err
}
