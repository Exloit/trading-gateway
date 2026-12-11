package ccxtadapter

import (
	"testing"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

type captured struct {
	sdk
	regular, quoteCost float64
	params             map[string]any
}

func (c *captured) CreateOrder(_ string, _ string, _ string, amount float64, options ...ccxt.CreateOrderOptions) (ccxt.Order, error) {
	opts := ccxt.CreateOrderOptionsStruct{}
	for _, option := range options {
		option(&opts)
	}
	c.regular, c.params = amount, *opts.Params
	return ccxt.Order{}, nil
}

func (c *captured) CreateMarketBuyOrderWithCost(_ string, cost float64, options ...ccxt.CreateMarketBuyOrderWithCostOptions) (ccxt.Order, error) {
	opts := ccxt.CreateMarketBuyOrderWithCostOptionsStruct{}
	for _, option := range options {
		option(&opts)
	}
	c.quoteCost, c.params = cost, *opts.Params
	return ccxt.Order{}, nil
}

func TestSpotMarketBuyUsesQuoteCost(t *testing.T) {
	client := &captured{}
	adapter := Adapter{venue: "okx", client: client, authenticated: true}
	_, err := adapter.PlaceOrder(exchange.OrderRequest{ClientID: "client581", Symbol: "BTC/USDT", Side: "buy", Type: "market",
		Amount: decimal.RequireFromString("0.01"), QuoteCost: decimal.NewFromInt(500)})
	if err != nil || client.quoteCost != 500 || client.regular != 0 || client.params["clientOrderId"] != "client581" {
		t.Fatalf("adapted quote cost = %v %+v", err, client)
	}
}

func TestPerpetualReduceOnlyUsesContractAmount(t *testing.T) {
	client := &captured{}
	adapter := Adapter{venue: "okx", perpetual: true, client: client, authenticated: true}
	_, err := adapter.PlaceOrder(exchange.OrderRequest{ClientID: "client582", Symbol: "BTC/USDT:USDT", Side: "sell", Type: "market",
		Amount: decimal.NewFromInt(2), ReduceOnly: true, MarginMode: "cross"})
	if err != nil || client.quoteCost != 0 || client.regular != 2 || client.params["reduceOnly"] != true || client.params["tdMode"] != "cross" || client.params["posSide"] != "net" {
		t.Fatalf("adapted close = %v %+v", err, client)
	}
}

func TestBybitSandboxUsesStringReceiveWindow(t *testing.T) {
	adapter, err := New("bybit", false, "testnet", Credentials{Key: "fixture", Secret: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	client := adapter.client.(*ccxt.Bybit)
	request := client.DerivedExchange.Sign("v5/account/wallet-balance", []string{"private"}, "GET", map[string]any{"accountType": "UNIFIED"})
	headers, ok := request["headers"].(map[string]any)
	if !ok || headers["X-BAPI-RECV-WINDOW"] != "5000" {
		t.Fatal("receive window would not be serialized as an integer string")
	}
}

func TestBybitOneWayPositionAndHedgedRejection(t *testing.T) {
	size := decimal.RequireFromString("0.01")
	row := map[string]any{"symbol": "BTCUSDT", "positionIdx": float64(0), "size": "2", "side": "Sell", "leverage": "3"}
	p, err := parseBybitPosition([]any{row}, "BTCUSDT", size)
	if err != nil || p.Hedged || !p.BaseQuantity.Equal(decimal.RequireFromString("-0.02")) || !p.Leverage.Equal(decimal.NewFromInt(3)) {
		t.Fatalf("position: %+v, err: %v", p, err)
	}
	row["positionIdx"] = float64(2)
	p, err = parseBybitPosition([]any{row}, "BTCUSDT", size)
	if err != nil || !p.Hedged {
		t.Fatal("hedge mode was not identified")
	}
	if _, err := parseBybitPosition(nil, "BTCUSDT", size); err == nil {
		t.Fatal("missing position mode accepted")
	}
}

func TestBinanceDemoModeSelectsIsolatedHosts(t *testing.T) {
	for _, perpetual := range []bool{false, true} {
		if _, err := New("binance", perpetual, "demo", Credentials{Key: "fixture", Secret: "fixture"}); err != nil {
			t.Fatalf("perpetual=%v: %v", perpetual, err)
		}
	}
	if _, err := New("bybit", false, "demo", Credentials{Key: "fixture", Secret: "fixture"}); err == nil {
		t.Fatal("Binance demo environment accepted for another exchange")
	}
}

func TestLiveEnvironmentsSelectProductionHosts(t *testing.T) {
	creds := Credentials{Key: "fixture", Secret: "fixture"}
	for _, venue := range []string{"binance", "bybit"} {
		for _, perpetual := range []bool{false, true} {
			adapter, err := New(venue, perpetual, "live", creds)
			if err != nil || !adapter.authenticated {
				t.Fatalf("%s perpetual=%v: %v", venue, perpetual, err)
			}
		}
	}
	if _, err := New("okx", false, "live", creds); err == nil {
		t.Fatal("OKX live was accepted")
	}
}
