package ccxtadapter

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

func TestPortfolioOrderRoutesAndPositionSides(t *testing.T) {
	const symbol = "BTC/USDT:USDT"
	id, settle, linear := "BTCUSDT", "USDT", true
	adapter, err := New("binance", true, "live_pm", Credentials{Key: "fixture", Secret: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	adapter.markets = map[string]ccxt.MarketInterface{symbol: {Id: &id, Settle: &settle, Swap: true, Linear: &linear}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/papi/v1/um/order" {
			t.Errorf("unexpected order path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		switch r.Method {
		case http.MethodPost:
			if r.Form.Get("side") != "SELL" || r.Form.Get("positionSide") != "LONG" || r.Form.Has("reduceOnly") {
				t.Error("hedge close was not directed to the long leg")
			}
		case http.MethodGet:
			if r.Form.Get("origClientOrderId") != "fixture1" {
				t.Error("lookup lost the client order ID")
			}
		case http.MethodDelete:
			if r.Form.Get("orderId") != "123" {
				t.Error("cancel lost the exchange order ID")
			}
		default:
			t.Error("unexpected order request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"orderId":123,"symbol":"BTCUSDT","clientOrderId":"fixture1","status":"FILLED","executedQty":"0.01","avgPrice":"100"}`)
	}))
	defer s.Close()
	adapter.client.(*ccxt.Binanceusdm).Urls["api"].(map[string]any)["papi"] = s.URL + "/papi/v1"
	cl := exchange.OrderRequest{Symbol: symbol, ClientID: "fixture1", Type: "market", Side: "sell",
		Amount: decimal.RequireFromString("0.01"), PositionSide: "LONG", ReduceOnly: true, MarginMode: "cross"}
	for _, order := range []func() (exchange.Order, error){
		func() (exchange.Order, error) { return adapter.PlaceOrder(cl) },
		func() (exchange.Order, error) { return adapter.GetOrder(symbol, "", "fixture1") },
		func() (exchange.Order, error) { return adapter.CancelOrder(symbol, "123") },
	} {
		o, err := order()
		if err != nil || o.Status != "filled" || o.ID != "123" || !o.Filled.Equal(cl.Amount) {
			t.Fatalf("unexpected fixture order: %+v %v", o, err)
		}
	}
	cl.PositionSide = "SHORT"
	if _, err := portfolioOrderParams(id, cl); err == nil {
		t.Fatal("accepted hedge close on the opening leg")
	}
	cl.PositionSide = ""
	payload, err := portfolioOrderParams(id, cl)
	if err != nil || payload["positionSide"] != "BOTH" || payload["reduceOnly"] != "true" {
		t.Fatal("one-way close must be reduce-only")
	}
}

func TestPortfolioPositionRowsRejectTwoActiveLegs(t *testing.T) {
	rows := []any{
		map[string]any{"symbol": "BTCUSDT", "positionSide": "LONG", "positionAmt": "0.01"},
		map[string]any{"symbol": "BTCUSDT", "positionSide": "SHORT", "positionAmt": "-0.01"},
	}
	p, err := portfolioPositionRows("BTCUSDT", true, decimal.NewFromInt(2), rows)
	if err != nil || !p.Hedged || !p.HedgeMode {
		t.Fatal("simultaneous positions must block single-position execution")
	}
	p, err = portfolioPositionRows("BTCUSDT", true, decimal.NewFromInt(2), rows[1:])
	if err != nil || p.Hedged || !p.BaseQuantity.IsNegative() {
		t.Fatal("single short leg did not resolve")
	}
}

func TestPortfolioProductionReadOnly(t *testing.T) {
	if os.Getenv("TG_TEST_PORTFOLIO_READ_ONLY") != "1" {
		t.Skip("authenticated portfolio validation is opt-in")
	}
	adapter, err := New("binance", true, "live_pm", Credentials{Key: os.Getenv("TG_TEST_KEY"), Secret: os.Getenv("TG_TEST_SECRET")})
	if err != nil {
		t.Fatal("could not initialize production portfolio adapter")
	}
	if err := adapter.LoadMarkets(); err != nil {
		t.Fatal("could not load Binance markets")
	}
	symbol := strings.TrimSpace(os.Getenv("TG_TEST_PORTFOLIO_SYMBOL"))
	if symbol == "" {
		symbol = "BTC/USDT:USDT"
	}
	if _, _, err := adapter.GetTicker(symbol); err != nil {
		t.Fatal("public perpetual ticker failed")
	}
	position, err := adapter.GetPosition(symbol)
	if err != nil {
		t.Fatal("signed portfolio position check failed")
	}
	if !position.Leverage.IsPositive() || position.MarginMode != "cross" {
		t.Fatal("could not verify portfolio leverage and cross margin")
	}
	if _, err := adapter.GetBalance("USDT"); err != nil {
		t.Fatal("signed portfolio collateral check failed")
	}
	t.Logf("position mode verified (hedge=%t), collateral query verified", position.HedgeMode)
}
