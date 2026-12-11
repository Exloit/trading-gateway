package ccxtadapter

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
)

func TestOKXDemoSignedAccountRequests(t *testing.T) {
	const symbol, id = "BTC/USDT:USDT", "BTC-USDT-SWAP"
	credentials := Credentials{Key: "fixture-key", Secret: "fixture-secret", Passphrase: "fixture-passphrase"}
	spot, err := New("okx", false, "testnet", credentials)
	if err != nil {
		t.Fatal(err)
	}
	perp, err := New("okx", true, "testnet", credentials)
	if err != nil {
		t.Fatal(err)
	}
	perp.markets = map[string]ccxt.MarketInterface{symbol: fixturePositionMarket(id, 0.01)}
	if _, err := New("okx", true, "live", credentials); err == nil {
		t.Fatal("accepted an OKX live account")
	}
	if _, err := New("okx", false, "testnet", Credentials{Key: "fixture", Secret: "fixture"}); err == nil {
		t.Fatal("accepted an OKX Demo account without its passphrase")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timestamp := r.Header.Get("OK-ACCESS-TIMESTAMP")
		_, timestampErr := time.Parse(time.RFC3339Nano, timestamp)
		mac := hmac.New(sha256.New, []byte(credentials.Secret))
		_, _ = io.WriteString(mac, timestamp+r.Method+r.URL.RequestURI())
		if r.Method != "GET" || r.Header.Get("x-simulated-trading") != "1" || timestampErr != nil ||
			r.Header.Get("OK-ACCESS-SIGN") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) ||
			r.Header.Get("OK-ACCESS-KEY") != credentials.Key || r.Header.Get("OK-ACCESS-PASSPHRASE") != credentials.Passphrase {
			t.Error("request missing Demo authentication")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v5/account/config":
			_, _ = io.WriteString(w, `{"code":"0","data":[{"acctLv":"2","posMode":"net_mode"}]}`)
		case "/api/v5/account/balance":
			if r.URL.Query().Get("ccy") != "USDT" {
				t.Error("balance request is not scoped to USDT")
			}
			_, _ = io.WriteString(w, `{"code":"0","data":[{"details":[{"ccy":"USDT","availBal":"100.50","availEq":"150.25"}]}]}`)
		case "/api/v5/account/positions":
			if q := r.URL.Query(); q.Get("instId") != id || q.Get("instType") != "SWAP" {
				t.Error("position request is not scoped to the swap")
			}
			_, _ = io.WriteString(w, `{"code":"0","data":[]}`)
		case "/api/v5/account/leverage-info":
			if q := r.URL.Query(); q.Get("instId") != id || q.Get("mgnMode") != "cross" {
				t.Error("leverage request is not scoped to the swap and cross margin")
			}
			_, _ = io.WriteString(w, `{"code":"0","data":[{"instId":"BTC-USDT-SWAP","mgnMode":"cross","posSide":"net","lever":"2"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	for _, adapter := range []*Adapter{spot, perp} {
		adapter.client.(*ccxt.Okx).Urls["api"].(map[string]any)["rest"] = server.URL
	}

	for _, tc := range []struct {
		adapter *Adapter
		want    string
	}{{spot, "100.50"}, {perp, "150.25"}} {
		balance, err := tc.adapter.GetBalance("USDT")
		if err != nil || !balance.Equal(decimal.RequireFromString(tc.want)) {
			t.Fatalf("perpetual=%v balance=%s err=%v", tc.adapter.perpetual, balance, err)
		}
	}
	if oneWay, err := perp.OneWay(symbol); err != nil || !oneWay {
		t.Fatalf("oneWay=%v err=%v", oneWay, err)
	}
	p, err := perp.GetPosition(symbol)
	if err != nil || !p.BaseQuantity.IsZero() || p.MarginMode != "cross" || !p.Leverage.Equal(decimal.NewFromInt(2)) {
		t.Fatalf("flat position=%+v err=%v", p, err)
	}
}

func TestOKXDemoPositionConvertsSignedContracts(t *testing.T) {
	const id = "BTC-USDT-SWAP"
	size := decimal.RequireFromString("0.01")
	row := map[string]any{"instId": id, "posSide": "net", "pos": "-3", "mgnMode": "cross", "lever": "2"}
	p, err := parseOKXDemoPosition([]any{row}, id, size)
	if err != nil || !p.BaseQuantity.Equal(decimal.RequireFromString("-0.03")) || !p.Leverage.Equal(decimal.NewFromInt(2)) {
		t.Fatalf("position=%+v err=%v", p, err)
	}
	if _, err := parseOKXDemoPosition([]any{row, row}, id, size); err == nil {
		t.Fatal("accepted duplicate open positions")
	}
	row["mgnMode"] = "isolated"
	if _, err := parseOKXDemoPosition([]any{row}, id, size); err == nil {
		t.Fatal("accepted an isolated cross position mismatch")
	}
	row["posSide"] = "short"
	if p, err := parseOKXDemoPosition([]any{row}, id, size); err != nil || !p.Hedged {
		t.Fatalf("expected hedge detection, position=%+v err=%v", p, err)
	}
}
