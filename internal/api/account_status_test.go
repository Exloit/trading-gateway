package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"trading-gateway/internal/storage"
)

func TestAccountStatusAndStrategyBinding(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "status.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO exchange_accounts (id,name,exchange,environment,enabled,encrypted_credentials)
VALUES ('venue','Venue','bybit','testnet',0,X'AB')`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, "fixture-token", nil, nil, nil, nil)
	request := func(method, path, body string, expected int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer fixture-token")
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, expected, res.Body)
		}
	}
	const bindings = `"bindings":[{"ID":"primary","Account":"venue","Market":"spot"}]`
	request("POST", "/api/v1/strategies", `{"id":"blocked","secret":"fixture-strategy-secret-32-characters",`+bindings+`}`, 409)
	request("POST", "/api/v1/strategies", `{"id":"draft","secret":"fixture-strategy-secret-32-characters","enabled":false,`+bindings+`}`, 201)
	request("PUT", "/api/v1/strategies/draft", `{"enabled":true,`+bindings+`}`, 409)
	request("PATCH", "/api/v1/accounts/venue/status", `{"enabled":true}`, 200)
	request("PUT", "/api/v1/strategies/draft", `{"enabled":true,`+bindings+`}`, 200)
	if _, err := db.Exec(`INSERT INTO webhook_alerts (strategy_id,signal_id,payload,received_at_ms,expires_at_ms)
VALUES ('draft','s','{}',1,2);
INSERT INTO execution_tasks (alert_id,binding_id,account_id,market,status)
VALUES (1,'primary','venue','spot','reconciling')`); err != nil {
		t.Fatal(err)
	}
	request("PATCH", "/api/v1/accounts/venue/status", `{"enabled":false}`, 409)
	if _, err := db.Exec("UPDATE execution_tasks SET status='completed'"); err != nil {
		t.Fatal(err)
	}
	request("PATCH", "/api/v1/accounts/venue/status", `{"enabled":false}`, 200)
	var state, strategy bool
	var encrypted string
	if err := db.QueryRow(`SELECT a.enabled,hex(a.encrypted_credentials),s.enabled
FROM exchange_accounts a CROSS JOIN strategies s WHERE a.id='venue' AND s.id='draft'`).Scan(&state, &encrypted, &strategy); err != nil {
		t.Fatal(err)
	}
	if state || encrypted != "AB" || !strategy {
		t.Fatalf("account=%t secret=%s strategy=%t", state, encrypted, strategy)
	}
	request("PATCH", "/api/v1/accounts/missing/status", `{"enabled":true}`, 404)
}
