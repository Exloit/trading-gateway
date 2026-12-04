// market-probe reads public market metadata for the six required markets.
package main

import (
	"flag"
	"fmt"
	"os"

	ccxt "github.com/ccxt/ccxt/go/v4"
)

// Compile-check the SDK signatures needed by the planned adapter.
type exchange interface {
	LoadMarkets(...any) (map[string]ccxt.MarketInterface, error)
	FetchTicker(string, ...ccxt.FetchTickerOptions) (ccxt.Ticker, error)
	FetchBalance(...any) (ccxt.Balances, error)
	FetchPositions(...ccxt.FetchPositionsOptions) ([]ccxt.Position, error)
	CreateOrder(string, string, string, float64, ...ccxt.CreateOrderOptions) (ccxt.Order, error)
	FetchOrder(string, ...ccxt.FetchOrderOptions) (ccxt.Order, error)
	CancelOrder(string, ...ccxt.CancelOrderOptions) (ccxt.Order, error)
	SetLeverage(int64, ...ccxt.SetLeverageOptions) (map[string]any, error)
	FetchPositionMode(...ccxt.FetchPositionModeOptions) (ccxt.PositionModeInfo, error)
}

func main() {
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: market-probe")
		os.Exit(2)
	}
	config := func(types ...any) map[string]any {
		return map[string]any{
			"timeout":         10000,
			"enableRateLimit": true,
			"has":             map[string]any{"fetchCurrencies": false},
			"options": map[string]any{
				"fetchCurrencies": false,
				"fetchMarkets":    map[string]any{"types": types},
			},
		}
	}
	probes := []struct {
		venue   string
		client  exchange
		symbols []string
	}{
		{"Binance", ccxt.NewBinance(config("spot")), []string{"BTC/USDT"}},
		{"Binance USDⓈ-M", ccxt.NewBinanceusdm(config("linear")), []string{"BTC/USDT:USDT"}},
		{"Bybit", ccxt.NewBybit(config("spot", "linear")), []string{"BTC/USDT", "BTC/USDT:USDT"}},
		{"OKX", ccxt.NewOkx(config("spot", "swap")), []string{"BTC/USDT", "BTC/USDT:USDT"}},
	}
	failed := false
	for _, probe := range probes {
		markets, err := probe.client.LoadMarkets()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: load markets: %v\n", probe.venue, err)
			failed = true
			continue
		}
		for _, symbol := range probe.symbols {
			if err := checkMarket(symbol, markets); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", probe.venue, err)
				failed = true
			} else {
				fmt.Printf("%s %s: public market metadata verified\n", probe.venue, symbol)
			}
		}
	}
	if failed {
		os.Exit(1)
	}
}

func checkMarket(symbol string, markets map[string]ccxt.MarketInterface) error {
	market, ok := markets[symbol]
	if !ok || market.Active == nil || !*market.Active {
		return fmt.Errorf("%s: active market missing", symbol)
	}
	if market.Precision.Amount == nil || market.Precision.Price == nil {
		return fmt.Errorf("%s: amount or price precision missing", symbol)
	}
	if symbol == "BTC/USDT" && !market.Spot {
		return fmt.Errorf("%s: expected spot", symbol)
	}
	if symbol == "BTC/USDT:USDT" {
		if !market.Swap || market.Linear == nil || !*market.Linear || market.Settle == nil || *market.Settle != "USDT" ||
			market.ContractSize == nil || *market.ContractSize <= 0 {
			return fmt.Errorf("%s: expected linear USDT perpetual with a positive contract size", symbol)
		}
	}
	return nil
}
