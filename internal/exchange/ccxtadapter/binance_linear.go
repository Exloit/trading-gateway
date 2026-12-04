package ccxtadapter

import (
	"errors"
	"fmt"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

func validateBinanceDemoURLs(urls map[string]any, perpetual bool) error {
	expected := map[string]string{
		"public":  "https://demo-api.binance.com/api/v3",
		"private": "https://demo-api.binance.com/api/v3",
	}
	if perpetual {
		expected = map[string]string{
			"fapiPublic":    "https://demo-fapi.binance.com/fapi/v1",
			"fapiPrivate":   "https://demo-fapi.binance.com/fapi/v1",
			"fapiPrivateV3": "https://demo-fapi.binance.com/fapi/v3",
		}
	}
	return validateAPIURLs(urls, expected)
}

func validateAPIURLs(urls map[string]any, expected map[string]string) error {
	api, ok := urls["api"].(map[string]any)
	if !ok {
		return errors.New("exchange API URLs not set")
	}
	for endpoint, want := range expected {
		if api[endpoint] != want {
			return errors.New("unexpected exchange API endpoint")
		}
	}
	return nil
}

func (a *Adapter) binanceLinearPosition(client *ccxt.Binanceusdm, symbol string) (exchange.Position, error) {
	market, ok := a.markets[symbol]
	if !ok || !market.Swap || market.Linear == nil || !*market.Linear || text(market.Settle) != "USDT" || market.Id == nil {
		return exchange.Position{}, errors.New("Binance USDT perpetual instrument not loaded")
	}
	params := map[string]any{"symbol": *market.Id}
	cfg := <-client.FapiPrivateGetSymbolConfig(params)
	if cfg.Err != nil {
		return exchange.Position{}, cfg.Err
	}
	var pos exchange.Position
	var found bool
	for _, row := range cfg.Value {
		item, ok := row.(map[string]any)
		if !ok || item["symbol"] != *market.Id {
			continue
		}
		if found {
			return exchange.Position{}, errors.New("ambiguous Binance symbol configuration")
		}
		found = true
		switch item["marginType"] {
		case "CROSSED":
			pos.MarginMode = "cross"
		case "ISOLATED":
			pos.MarginMode = "isolated"
		default:
			return exchange.Position{}, errors.New("unverified Binance margin mode")
		}
		levy, err := decimal.NewFromString(fmt.Sprint(item["leverage"]))
		if err != nil || !levy.IsPositive() {
			return exchange.Position{}, errors.New("unverified Binance leverage")
		}
		pos.Leverage = levy
	}
	if !found {
		return exchange.Position{}, errors.New("Binance symbol configuration not found")
	}
	risk := <-client.FapiPrivateV3GetPositionRisk(params)
	if risk.Err != nil {
		return exchange.Position{}, risk.Err
	}
	for _, row := range risk.Value {
		item, ok := row.(map[string]any)
		if !ok || item["symbol"] != *market.Id {
			continue
		}
		if item["positionSide"] != "BOTH" {
			return exchange.Position{Hedged: true}, nil
		}
		amount, err := decimal.NewFromString(fmt.Sprint(item["positionAmt"]))
		if err != nil {
			return exchange.Position{}, errors.New("invalid Binance position quantity")
		}
		pos.BaseQuantity = pos.BaseQuantity.Add(amount)
	}
	return pos, nil
}
