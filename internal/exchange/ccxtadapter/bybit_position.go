package ccxtadapter

import (
	"errors"
	"fmt"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

func (a *Adapter) bybitLinearPosition(client *ccxt.Bybit, symbol string) (exchange.Position, error) {
	market, ok := a.markets[symbol]
	if !ok || !market.Swap || market.Linear == nil || !*market.Linear || text(market.Settle) != "USDT" || market.Id == nil {
		return exchange.Position{}, errors.New("Bybit USDT linear instrument not loaded")
	}
	response := <-client.PrivateGetV5PositionList(map[string]any{"category": "linear", "symbol": *market.Id})
	if response.Err != nil {
		return exchange.Position{}, response.Err
	}
	result, _ := response.Value["result"].(map[string]any)
	rows, _ := result["list"].([]any)
	p, err := parseBybitPosition(rows, *market.Id, number(market.ContractSize))
	if err != nil || p.Hedged {
		return p, err
	}
	account := <-client.PrivateGetV5AccountInfo()
	if account.Err != nil {
		return exchange.Position{}, account.Err
	}
	info, _ := account.Value["result"].(map[string]any)
	switch info["marginMode"] {
	case "REGULAR_MARGIN":
		p.MarginMode = "cross"
	case "ISOLATED_MARGIN":
		p.MarginMode = "isolated"
	default:
		return exchange.Position{}, errors.New("unsupported Bybit margin mode")
	}
	return p, nil
}

func parseBybitPosition(rows []any, marketID string, size decimal.Decimal) (exchange.Position, error) {
	if !size.IsPositive() {
		return exchange.Position{}, errors.New("missing contract size")
	}
	var found bool
	var p exchange.Position
	for _, row := range rows {
		data, ok := row.(map[string]any)
		if !ok || data["symbol"] != marketID {
			continue
		}
		switch fmt.Sprint(data["positionIdx"]) {
		case "1", "2":
			return exchange.Position{Hedged: true}, nil
		case "0":
		default:
			return exchange.Position{}, errors.New("unknown position mode")
		}
		if found {
			return exchange.Position{}, errors.New("multiple one-way position records")
		}
		found = true
		contracts, err := decimal.NewFromString(fmt.Sprint(data["size"]))
		if err != nil || contracts.IsNegative() {
			return exchange.Position{}, errors.New("invalid Bybit position quantity")
		}
		leverage, err := decimal.NewFromString(fmt.Sprint(data["leverage"]))
		if err != nil || !leverage.IsPositive() {
			return exchange.Position{}, errors.New("invalid Bybit position leverage")
		}
		p.Leverage = leverage
		p.BaseQuantity = contracts.Mul(size)
		if contracts.IsZero() {
			continue
		}
		switch data["side"] {
		case "Buy":
		case "Sell":
			p.BaseQuantity = p.BaseQuantity.Neg()
		default:
			return exchange.Position{}, errors.New("unknown Bybit position side")
		}
	}
	if !found {
		return exchange.Position{}, errors.New("Bybit one-way position mode not confirmed")
	}
	return p, nil
}
