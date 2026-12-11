package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/testnet"
)

type fixtureSnapshotSource struct{ queries int }

func (s *fixtureSnapshotSource) PositionSnapshot(context.Context) (testnet.PositionAccount, bool) {
	s.queries++
	return testnet.PositionAccount{
		AccountID: "okx-positions", Exchange: "okx", Environment: "live", ReadOnly: true, Status: "ready",
		Positions: []exchange.PositionDetail{{Symbol: "BTC/USDT:USDT", Side: "short", Quantity: "0.01"}},
	}, true
}

func TestReadOnlyPositionSourceUsesLocalAdminGate(t *testing.T) {
	mux := http.NewServeMux()
	source := &fixtureSnapshotSource{}
	Register(mux, nil, "fixture-token", nil, nil, nil, source)
	request := func(addr, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/console-api/exchange-positions", nil)
		r.RemoteAddr = addr
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if remote := request("192.0.2.1:1234", "fixture-token"); remote.Code != http.StatusForbidden {
		t.Fatalf("remote status: %d", remote.Code)
	}
	if anonymous := request("127.0.0.1:1234", ""); anonymous.Code != http.StatusUnauthorized || source.queries != 0 {
		t.Fatalf("anonymous status: %d, queries: %d", anonymous.Code, source.queries)
	}
	w := request("127.0.0.1:1234", "fixture-token")
	var body struct{ Accounts []testnet.PositionAccount }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Accounts) != 1 || source.queries != 1 ||
		body.Accounts[0].Exchange != "okx" || !body.Accounts[0].ReadOnly || len(body.Accounts[0].Positions) != 1 {
		t.Fatalf("authorized position response: %d %s", w.Code, w.Body)
	}
}
