package simulation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/executor"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

type alertOrder struct {
	Symbol          string `json:"symbol"`
	Action          string `json:"action"`
	OrderType       string `json:"order_type"`
	Quantity        string `json:"quantity"`
	QuantityPercent string `json:"quantity_percent"`
	Price           string `json:"price"`
	OrderID         string `json:"order_id"`
}

type perpetualPosition struct {
	base     decimal.Decimal
	entry    decimal.Decimal
	margin   decimal.Decimal
	leverage int64
}

func executePerpetual(ctx context.Context, tx *sql.Tx, lease storage.Lease, order alertOrder, route webhook.Binding, account Account, now time.Time) error {
	if order.OrderType != "market" {
		return settle(ctx, tx, lease.ID, "rejected", "unsupported_simulated_perpetual_order")
	}
	price, e1 := parse(account.Prices[order.Symbol])
	contract, e2 := parse(account.Contracts[order.Symbol].Size)
	step, e3 := parse(account.Contracts[order.Symbol].AmountStep)
	cap, e4 := parse(account.MaxOrderNotional)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || !price.IsPositive() || !contract.IsPositive() || !step.IsPositive() || !cap.IsPositive() {
		return settle(ctx, tx, lease.ID, "rejected", "invalid_perpetual_market")
	}
	if route.MaxOrderNotional != "" {
		maximum, err := parse(route.MaxOrderNotional)
		if err != nil || !maximum.IsPositive() {
			return settle(ctx, tx, lease.ID, "rejected", "invalid_route_notional")
		}
		cap = decimal.Min(cap, maximum)
	}
	var maximumPosition decimal.Decimal
	if route.MaxPosition != "" {
		var err error
		maximumPosition, err = parse(route.MaxPosition)
		if err != nil || !maximumPosition.IsPositive() {
			return settle(ctx, tx, lease.ID, "rejected", "invalid_maximum_position")
		}
	}
	leverage := max(route.Leverage, 1)
	if leverage > account.MaxLeverage {
		return settle(ctx, tx, lease.ID, "rejected", "maximum_leverage_exceeded")
	}

	p, err := readPosition(ctx, tx, lease.AccountID, order.Symbol)
	if err != nil {
		return err
	}
	available, err := balance(ctx, tx, lease.AccountID, "USDT")
	if err != nil {
		return err
	}
	size := executor.Sizing{Perpetual: true, Value: decimal.Zero, Price: price, AmountStep: step,
		ContractSize: contract, MaximumNotional: cap, MaximumPosition: maximumPosition, Leverage: decimal.NewFromInt(leverage),
	}
	closeOnly := order.Action == "close_long" || order.Action == "close_short"
	mode, value, err := executor.ResolveQuantity(route.QuantityMode, route.QuantityValue, order.Quantity, order.QuantityPercent, closeOnly)
	if err != nil {
		return settle(ctx, tx, lease.ID, "rejected", "invalid_quantity")
	}
	leg := 1
	targetSide := "buy"
	if order.Action == "open_short" || order.Action == "close_long" || order.Action == "reverse_short" {
		targetSide = "sell"
	}
	if (order.Action == "reverse_long" && p.base.IsPositive()) || (order.Action == "reverse_short" && p.base.IsNegative()) {
		return settle(ctx, tx, lease.ID, "rejected", "position_already_in_target_direction")
	}
	if (order.Action == "reverse_long" || order.Action == "reverse_short") && !p.base.IsZero() {
		closeInput := size
		closeInput.Mode = executor.SignalQuantity
		closeInput.Value = p.base.Abs()
		closeInput.ReduceOnly = true
		closeInput.Side = targetSide
		closeInput.Position = p.base
		closed, err := executor.Size(closeInput)
		if err != nil || !closed.Base.Equal(p.base.Abs()) {
			return settle(ctx, tx, lease.ID, "rejected", "could_not_close_before_reverse")
		}
		remaining, funds := closePosition(p, available, price, closed.Base)
		if err := persistPerpetual(ctx, tx, lease, order.Symbol, targetSide, leg, closed, remaining, funds, price, now); err != nil {
			return err
		}
		p, available = remaining, funds
		leg++
	}
	if !closeOnly && leg == 1 && !p.base.IsZero() && p.leverage != leverage {
		return settle(ctx, tx, lease.ID, "rejected", "leverage_change_with_open_position")
	}
	if closeOnly && mode == executor.SignalQuantity && value.IsZero() {
		value = p.base.Abs()
	}
	size.Mode, size.Value, size.Side, size.ReduceOnly = mode, value, targetSide, closeOnly
	size.Position = p.base
	size.Available = decimal.Max(available, decimal.Zero)
	sized, err := executor.Size(size)
	if err != nil {
		return settle(ctx, tx, lease.ID, "rejected", "order_safety_check_failed")
	}
	if closeOnly {
		p, available = closePosition(p, available, price, sized.Base)
	} else {
		direction := sized.Base
		if targetSide == "sell" {
			direction = direction.Neg()
		}
		part := sized.Notional.DivRound(decimal.NewFromInt(leverage), 24)
		weighted := p.entry.Mul(p.base.Abs()).Add(sized.Notional)
		p.base = p.base.Add(direction)
		p.entry = weighted.DivRound(p.base.Abs(), 24)
		p.leverage = leverage
		p.margin = p.margin.Add(part)
		available = available.Sub(part)
	}
	if err := persistPerpetual(ctx, tx, lease, order.Symbol, targetSide, leg, sized, p, available, price, now); err != nil {
		return err
	}
	return settle(ctx, tx, lease.ID, "completed", "")
}

func closePosition(p perpetualPosition, available, price, quantity decimal.Decimal) (perpetualPosition, decimal.Decimal) {
	sign := decimal.NewFromInt(int64(p.base.Sign()))
	pnl := price.Sub(p.entry).Mul(quantity).Mul(sign)
	released := p.margin
	if quantity.LessThan(p.base.Abs()) {
		released = p.margin.Mul(quantity).DivRound(p.base.Abs(), 24)
	}
	p.base = p.base.Sub(quantity.Mul(sign))
	p.margin = p.margin.Sub(released)
	if p.base.IsZero() {
		p = perpetualPosition{}
	}
	return p, available.Add(released).Add(pnl)
}

func readPosition(ctx context.Context, tx *sql.Tx, account, symbol string) (perpetualPosition, error) {
	var p perpetualPosition
	var quantity, entry, margin string
	err := tx.QueryRowContext(ctx, `SELECT quantity,entry_price,margin,leverage
  FROM simulated_positions WHERE account_id=? AND symbol=?`, account, symbol).Scan(&quantity, &entry, &margin, &p.leverage)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.base, err = decimal.NewFromString(quantity)
	if err != nil {
		return p, err
	}
	p.entry, err = decimal.NewFromString(entry)
	if err != nil {
		return p, err
	}
	p.margin, err = decimal.NewFromString(margin)
	return p, err
}

func persistPerpetual(ctx context.Context, tx *sql.Tx, lease storage.Lease, symbol, side string, leg int, sized executor.Sized,
	p perpetualPosition, available, price decimal.Decimal, now time.Time) error {
	if err := writeBalance(ctx, tx, lease.AccountID, "USDT", available); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO simulated_positions (account_id,symbol,quantity,entry_price,margin,leverage)
  VALUES(?,?,?,?,?,?) ON CONFLICT(account_id,symbol) DO UPDATE SET
  quantity=excluded.quantity,entry_price=excluded.entry_price,margin=excluded.margin,leverage=excluded.leverage`,
		lease.AccountID, symbol, p.base.String(), p.entry.String(), p.margin.String(), p.leverage); err != nil {
		return err
	}
	hash := sha256.Sum256(fmt.Appendf(nil, "perp:%d:%d:%s", lease.ID, leg, lease.AccountID))
	clientID := hex.EncodeToString(hash[:16])
	_, err := tx.ExecContext(ctx, `INSERT INTO orders (task_id,leg,account_id,client_order_id,symbol,side,order_type,status,
  quantity,filled_quantity,average_price,created_at_ms,updated_at_ms)
  VALUES (?,?,?,?,?,?,'market','filled',?,?,?,?,?)`, lease.ID, leg, lease.AccountID, clientID, symbol, side,
		sized.Amount.String(), sized.Amount.String(), price.String(), now.UnixMilli(), now.UnixMilli())
	return err
}
