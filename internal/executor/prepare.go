package executor

import (
	"errors"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type MarketVenue interface {
	GetInstrument(string) (exchange.Instrument, error)
	GetTicker(string) (decimal.Decimal, decimal.Decimal, error)
	GetBalance(string) (decimal.Decimal, error)
	GetPosition(string) (exchange.Position, error)
	OneWay(string) (bool, error)
}

type Preparation struct {
	Symbol                  string
	Action                  string
	Type                    string
	Price                   decimal.Decimal
	Mode                    Mode
	Value                   decimal.Decimal
	Perpetual               bool
	Leverage                int64
	MaxLeverage             int64 // Zero disables the local leverage cap.
	VerifyPerpetualSettings bool
	RequireFlat             bool
	AllowHedgeMode          bool
	MarginMode              string
	MaxNotional             decimal.Decimal
	MarginBudgetOnly        bool
	MaxPosition             decimal.Decimal
}

// Prepare reads current market and account state before creating an order intent.
// A reversal is issued as an explicit close followed by a fresh preparation after confirmation.
func Prepare(venue MarketVenue, in Preparation) (exchange.OrderRequest, error) {
	side, reduce, err := direction(in.Action, in.Perpetual)
	if err != nil {
		return exchange.OrderRequest{}, err
	}
	instrument, err := venue.GetInstrument(in.Symbol)
	if err != nil {
		return exchange.OrderRequest{}, err
	}
	if instrument.Perpetual != in.Perpetual || instrument.Quote != "USDT" || !instrument.PriceStep.IsPositive() {
		return exchange.OrderRequest{}, errors.New("market does not match route")
	}
	var executionPrice decimal.Decimal
	switch in.Type {
	case "market":
		bid, ask, err := venue.GetTicker(in.Symbol)
		if err != nil {
			return exchange.OrderRequest{}, err
		}
		executionPrice = ask
		if side == "sell" {
			executionPrice = bid
		}
	case "limit":
		if !in.Price.IsPositive() || !in.Price.Mod(instrument.PriceStep).IsZero() {
			return exchange.OrderRequest{}, errors.New("limit price does not match tick size")
		}
		executionPrice = in.Price
	default:
		return exchange.OrderRequest{}, errors.New("unsupported order type")
	}
	var position, available decimal.Decimal
	var positionSide string
	if in.Perpetual {
		if in.Leverage < 1 || (in.MaxLeverage > 0 && in.MaxLeverage < in.Leverage) || (in.MarginMode != "cross" && in.MarginMode != "isolated") {
			return exchange.OrderRequest{}, errors.New("invalid leverage or margin mode")
		}
		if !in.AllowHedgeMode {
			oneWay, err := venue.OneWay(in.Symbol)
			if err != nil || !oneWay {
				return exchange.OrderRequest{}, errors.New("could not confirm one-way position mode")
			}
		}
		p, err := venue.GetPosition(in.Symbol)
		if err != nil {
			return exchange.OrderRequest{}, err
		}
		if in.VerifyPerpetualSettings && (p.MarginMode != in.MarginMode || !p.Leverage.Equal(decimal.NewFromInt(in.Leverage))) {
			return exchange.OrderRequest{}, errors.New("could not confirm configured margin mode and leverage")
		}
		if p.Hedged || (!p.BaseQuantity.IsZero() && p.MarginMode != in.MarginMode) {
			return exchange.OrderRequest{}, errors.New("position or margin mode does not match route")
		}
		position = p.BaseQuantity
		if p.HedgeMode && in.AllowHedgeMode {
			positionSide = "SHORT"
			if (side == "buy") != reduce {
				positionSide = "LONG"
			}
		}
		if in.RequireFlat && !position.IsZero() {
			return exchange.OrderRequest{}, errors.New("reversal requires a flat position")
		}
	} else {
		position, err = venue.GetBalance(instrument.Base)
		if err != nil {
			return exchange.OrderRequest{}, err
		}
	}
	if !in.Perpetual && side == "sell" {
		available = position
	} else if !reduce {
		available, err = venue.GetBalance(instrument.Quote)
		if err != nil {
			return exchange.OrderRequest{}, err
		}
	}
	value := in.Value
	if reduce && in.Mode == SignalQuantity && value.IsZero() {
		value = position.Abs()
	}
	sized, err := Size(Sizing{
		Mode: in.Mode, Side: side, Perpetual: in.Perpetual, ReduceOnly: reduce, Value: value, Price: executionPrice,
		Available: available, Position: position, Leverage: decimal.NewFromInt(in.Leverage), ContractSize: instrument.ContractSize,
		AmountStep: instrument.AmountStep, MinimumAmount: instrument.MinimumAmount, MaximumAmount: instrument.MaximumAmount, MarginBudgetOnly: in.MarginBudgetOnly,
		MinimumNotional: instrument.MinimumNotional, MaximumNotional: in.MaxNotional, MaximumPosition: in.MaxPosition,
	})
	if err != nil {
		return exchange.OrderRequest{}, err
	}
	request := exchange.OrderRequest{Symbol: in.Symbol, Side: side, Type: in.Type, Amount: sized.Amount,
		ReduceOnly: reduce, MarginMode: in.MarginMode, PositionSide: positionSide}
	if in.Type == "limit" {
		request.Price = in.Price
	}
	if !in.Perpetual && in.Type == "market" && side == "buy" {
		request.QuoteCost = sized.Notional
	}
	return request, nil
}

func direction(action string, perpetual bool) (string, bool, error) {
	if perpetual {
		switch action {
		case "open_long":
			return "buy", false, nil
		case "open_short":
			return "sell", false, nil
		case "close_long":
			return "sell", true, nil
		case "close_short":
			return "buy", true, nil
		}
	} else {
		switch action {
		case "buy", "sell":
			return action, false, nil
		}
	}
	return "", false, errors.New("action requires a different market or explicit order workflow")
}
