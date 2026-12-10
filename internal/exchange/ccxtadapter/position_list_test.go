package ccxtadapter

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	ccxt "github.com/ccxt/ccxt/go/v4"
)

func fixturePositionMarket(id string, size float64) ccxt.MarketInterface {
	settle, linear := "USDT", true
	return ccxt.MarketInterface{Id: &id, Settle: &settle, Swap: true, Linear: &linear, ContractSize: &size}
}

func TestBybitListPositionsPaginatesUSDT(t *testing.T) {
	adapter, err := New("bybit", true, "testnet", Credentials{Key: "fixture", Secret: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	adapter.markets = map[string]ccxt.MarketInterface{"BTC/USDT:USDT": fixturePositionMarket("BTCUSDT", 0.01)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v5/position/list":
			q := r.URL.Query()
			if q.Get("settleCoin") != "USDT" || q.Get("category") != "linear" || q.Has("symbol") {
				t.Error("unexpected position request scope")
			}
			switch q.Get("cursor") {
			case "":
				_, _ = io.WriteString(w, `{"retCode":0,"result":{"nextPageCursor":"second","list":[{"symbol":"BTCUSDT","size":"2","side":"Buy","positionIdx":1,"seq":321,"avgPrice":"90","markPrice":"100","unrealisedPnl":"10","leverage":"2"}]}}`)
			case "second":
				_, _ = io.WriteString(w, `{"retCode":0,"result":{"nextPageCursor":"","list":[{"symbol":"BTCUSDT","size":"3","side":"Sell","positionIdx":2,"seq":"9223372036854775000","avgPrice":"91","markPrice":"100","unrealisedPnl":"-9","leverage":"2"}]}}`)
			default:
				t.Error("unexpected cursor")
				w.WriteHeader(http.StatusNotFound)
			}
		case "/v5/account/info":
			_, _ = io.WriteString(w, `{"retCode":0,"result":{"marginMode":"REGULAR_MARGIN"}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	adapter.client.(*ccxt.Bybit).Urls["api"].(map[string]any)["private"] = server.URL
	positions, err := adapter.ListPositions()
	if err != nil || len(positions) != 2 {
		t.Fatalf("positions %v, err %v", positions, err)
	}
	long, short := positions[0], positions[1]
	if long.Side != "long" || long.Quantity != "0.02" || long.Symbol != "BTC/USDT:USDT" || long.Mode != "hedge" ||
		long.EntryPrice != "90" || long.MarkPrice != "100" || long.UnrealizedPnL != "10" ||
		long.Leverage != "2" || long.MarginMode != "cross" || long.SymbolID != "BTCUSDT" || long.Sequence != 321 ||
		short.Side != "short" || short.Quantity != "0.03" || short.Sequence != 9223372036854775000 {
		t.Fatalf("positions %+v", positions)
	}
}

func TestBinanceListPositionsUsesAccountModeEndpoint(t *testing.T) {
	for _, tc := range []struct {
		environment, hostKey, basePath, riskPath, configPath string
	}{
		{"demo", "fapiPrivateV3", "/fapi/v3", "/fapi/v3/positionRisk", "/fapi/v1/symbolConfig"},
		{"live_pm", "papi", "/papi/v1", "/papi/v1/um/positionRisk", "/papi/v1/um/symbolConfig"},
	} {
		t.Run(tc.environment, func(t *testing.T) {
			adapter, err := New("binance", true, tc.environment, Credentials{Key: "fixture", Secret: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			adapter.markets = map[string]ccxt.MarketInterface{"BTC/USDT:USDT": fixturePositionMarket("BTCUSDT", 1)}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Has("symbol") {
					t.Error("unexpected single-symbol request")
				}
				switch r.URL.Path {
				case tc.riskPath:
					_, _ = io.WriteString(w, `[{"symbol":"BTCUSDT","positionAmt":"-0.75","positionSide":"BOTH","entryPrice":"100","markPrice":"99","unRealizedProfit":"0.75"},{"symbol":"BTCUSDT","positionAmt":"0","positionSide":"BOTH"}]`)
				case tc.configPath:
					_, _ = io.WriteString(w, `[{"symbol":"BTCUSDT","leverage":5,"marginType":"CROSSED"}]`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			urls := adapter.client.(*ccxt.Binanceusdm).Urls["api"].(map[string]any)
			urls[tc.hostKey] = server.URL + tc.basePath
			urls["fapiPrivate"] = server.URL + "/fapi/v1"
			positions, err := adapter.ListPositions()
			if err != nil || len(positions) != 1 {
				t.Fatalf("positions %v, err %v", positions, err)
			}
			p := positions[0]
			if p.Side != "short" || p.Quantity != "0.75" || p.Mode != "one_way" || p.Leverage != "5" ||
				p.MarginMode != "cross" || p.MarkPrice != "99" || p.UnrealizedPnL != "0.75" {
				t.Fatalf("position %+v", p)
			}
		})
	}
}
