package executor

import (
	"errors"

	"github.com/shopspring/decimal"
)

type Mode string

const (
	FixedQuantity   Mode = "fixed_base"
	FixedNotional   Mode = "fixed_notional"
	FixedMargin     Mode = "fixed_margin"
	BalancePercent  Mode = "balance_percent"
	SignalQuantity  Mode = "signal_quantity"
	TargetPosition  Mode = "target_position"
	positionPercent Mode = "position_percent"
)

// MarginBudgetOpenLimit reserves part of the available balance on margin-budget opening orders.
const MarginBudgetOpenLimit = 95

type Sizing struct {
	Mode       Mode
	Side       string
	Perpetual  bool
	ReduceOnly bool
	Value      decimal.Decimal
	Price      decimal.Decimal
	// Position is the signed base-unit position before executing this order.
	Position decimal.Decimal
	// Available is quote balance for buys and perpetuals, base balance for spot sells.
	Available        decimal.Decimal
	Leverage         decimal.Decimal
	ContractSize     decimal.Decimal
	AmountStep       decimal.Decimal
	MinimumAmount    decimal.Decimal
	MaximumAmount    decimal.Decimal
	MinimumNotional  decimal.Decimal
	MaximumNotional  decimal.Decimal
	MarginBudgetOnly bool
	MaximumPosition  decimal.Decimal
}

type Sized struct {
	// Amount is in exchange units: contracts for perpetuals, base units for spot.
	Amount   decimal.Decimal
	Base     decimal.Decimal
	Notional decimal.Decimal
}

// ResolveQuantity selects a quantity source before applying exchange rules.
func ResolveQuantity(routeMode, routeValue, quantity, percent string, reduceOnly bool) (Mode, decimal.Decimal, error) {
	mode := Mode(routeMode)
	if mode == "" {
		mode = SignalQuantity
	}
	if percent != "" {
		if quantity != "" || (!reduceOnly && mode != SignalQuantity) {
			return "", decimal.Zero, errors.New("signal percentage conflicts with configured quantity")
		}
		value, err := decimal.NewFromString(percent)
		if err != nil || !value.IsPositive() || value.GreaterThan(decimal.NewFromInt(100)) {
			return "", decimal.Zero, errors.New("invalid signal percentage")
		}
		if reduceOnly {
			return positionPercent, value, nil
		}
		return BalancePercent, value, nil
	}
	if reduceOnly && mode == BalancePercent {
		mode = SignalQuantity
	}
	raw := routeValue
	if mode == SignalQuantity {
		raw = quantity
		if reduceOnly && raw == "" {
			return mode, decimal.Zero, nil
		}
	}
	value, err := decimal.NewFromString(raw)
	return mode, value, err
}

// Size converts a route's quantity mode into a validated exchange order amount.
func Size(in Sizing) (Sized, error) {
	if !in.Price.IsPositive() || (in.MaximumNotional.IsNegative() || (!in.MarginBudgetOnly && !in.MaximumNotional.IsPositive())) || !in.AmountStep.IsPositive() ||
		in.Available.IsNegative() || in.MaximumPosition.IsNegative() || (in.Side != "buy" && in.Side != "sell") {
		return Sized{}, errors.New("invalid market or safety limits")
	}
	if in.MarginBudgetOnly && (!in.Perpetual || (!in.ReduceOnly && in.Mode != BalancePercent)) {
		return Sized{}, errors.New("margin budget only requires percentage perpetual opening")
	}
	leverage, contract := decimal.NewFromInt(1), decimal.NewFromInt(1)
	if in.Perpetual {
		contract = in.ContractSize
		leverage = in.Leverage
		if !contract.IsPositive() || (!in.ReduceOnly && leverage.LessThan(decimal.NewFromInt(1))) {
			return Sized{}, errors.New("invalid contract size or leverage")
		}
	} else if in.ReduceOnly || in.Position.IsNegative() {
		return Sized{}, errors.New("invalid spot position settings")
	}
	direction := decimal.NewFromInt(1)
	if in.Side == "sell" {
		direction = direction.Neg()
	}
	var base decimal.Decimal
	switch in.Mode {
	case FixedQuantity, SignalQuantity:
		base = in.Value
	case FixedNotional:
		base = divideDown(in.Value, in.Price)
	case FixedMargin:
		if !in.Perpetual || in.ReduceOnly {
			return Sized{}, errors.New("fixed margin requires a perpetual opening order")
		}
		base = divideDown(in.Value.Mul(leverage), in.Price)
	case positionPercent:
		if !in.ReduceOnly || !in.Value.IsPositive() || in.Value.GreaterThan(decimal.NewFromInt(100)) {
			return Sized{}, errors.New("invalid close percentage")
		}
		base = in.Position.Abs().Mul(in.Value).Shift(-2)
	case BalancePercent:
		if !in.Value.IsPositive() || in.Value.GreaterThan(decimal.NewFromInt(100)) || in.ReduceOnly {
			return Sized{}, errors.New("invalid balance percentage mode")
		}
		percent := in.Value
		if in.MarginBudgetOnly {
			percent = decimal.Min(percent, decimal.NewFromInt(MarginBudgetOpenLimit))
		}
		budget := in.Available.Mul(percent).Shift(-2)
		if !in.Perpetual && in.Side == "sell" {
			base = budget
		} else {
			base = divideDown(budget.Mul(leverage), in.Price)
		}
	case TargetPosition:
		base = in.Value.Sub(in.Position).Mul(direction)
	default:
		return Sized{}, errors.New("unsupported sizing mode")
	}
	if !base.IsPositive() {
		return Sized{}, errors.New("order quantity must be positive in the requested direction")
	}
	increments, _ := base.QuoRem(contract.Mul(in.AmountStep), 0)
	amount := increments.Mul(in.AmountStep)
	base = amount.Mul(contract)
	notional := base.Mul(in.Price)
	if !amount.IsPositive() || amount.LessThan(in.MinimumAmount) ||
		(in.MaximumAmount.IsPositive() && amount.GreaterThan(in.MaximumAmount)) ||
		notional.LessThan(in.MinimumNotional) || (in.MaximumNotional.IsPositive() && notional.GreaterThan(in.MaximumNotional)) {
		return Sized{}, errors.New("order is outside amount or notional limits")
	}
	next := in.Position.Add(base.Mul(direction))
	if in.ReduceOnly {
		if in.Position.IsZero() || in.Position.Sign() == direction.Sign() ||
			(!next.IsZero() && next.Sign() != in.Position.Sign()) {
			return Sized{}, errors.New("reduce-only order would exceed or increase the position")
		}
	} else {
		if in.Perpetual && (in.Position.Sign() == -direction.Sign()) {
			return Sized{}, errors.New("opposite position must close before opening")
		}
		if in.MaximumPosition.IsPositive() && next.Abs().GreaterThan(in.MaximumPosition) {
			return Sized{}, errors.New("maximum position exceeded")
		}
		if (in.Perpetual && notional.GreaterThan(in.Available.Mul(leverage))) ||
			(!in.Perpetual && in.Side == "buy" && notional.GreaterThan(in.Available)) ||
			(!in.Perpetual && in.Side == "sell" && base.GreaterThan(in.Available)) {
			return Sized{}, errors.New("insufficient available balance")
		}
	}
	return Sized{Amount: amount, Base: base, Notional: notional}, nil
}

func divideDown(numerator, denominator decimal.Decimal) decimal.Decimal {
	quotient, _ := numerator.QuoRem(denominator, 36)
	return quotient
}
