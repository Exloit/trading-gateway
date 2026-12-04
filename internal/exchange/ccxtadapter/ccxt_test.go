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
	if err != nil || client.quoteCost != 0 || client.regular != 2 || client.params["reduceOnly"] != true || client.params["tdMode"] != "cross" {
		t.Fatalf("adapted close = %v %+v", err, client)
	}
}
