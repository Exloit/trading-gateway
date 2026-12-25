package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

func TestPortfolioMarginLimitsUpdateNewSignalsOnly(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "risk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO exchange_accounts (id,name,exchange,environment,portfolio_margin,enabled,encrypted_credentials)
VALUES ('pm','Fixture','binance','live',1,1,X'AB')`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, db, "fixture-token", nil, nil, nil, nil)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	mux.Handle("POST /api/v1/webhook/{strategy_id}", webhook.NewPersistent(db, time.Minute, func() time.Time { return now }, false))
	request := func(method, path, body string, status int) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Authorization", "Bearer fixture-token")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
	}
	const secret = "fixture-strategy-secret-32-characters"
	bindings := func(order, position string) string {
		return fmt.Sprintf(`"bindings":[{"ID":"primary","Account":"pm","Market":"usdt_perpetual","symbols":{"HYPE/USDT:USDT":"HYPE/USDT:USDT"},"leverage":20,"margin_budget_only":true,"quantity_mode":"balance_percent","quantity_value":"95","max_order_notional":%q,"max_position":%q}]`, order, position)
	}
	signal := func(id string) {
		t.Helper()
		request(http.MethodPost, "/api/v1/webhook/hype-pm", fmt.Sprintf(`{"secret":%q,"signal_id":%q,"symbol":"HYPE/USDT:USDT","action":"open_long","order_type":"market","timestamp":%q}`, secret, id, now.Format(time.RFC3339)), http.StatusAccepted)
	}
	request(http.MethodPost, "/api/v1/strategies", `{"id":"hype-pm","enabled":true,"secret":"`+secret+`",`+bindings("", "")+`}`, http.StatusCreated)
	signal("before")
	request(http.MethodPut, "/api/v1/strategies/hype-pm", `{"enabled":true,`+bindings("5000", "")+`}`, http.StatusOK)
	signal("order-limit")
	request(http.MethodPut, "/api/v1/strategies/hype-pm", `{"enabled":true,`+bindings("", "100")+`}`, http.StatusOK)
	signal("position-limit")
	for _, want := range []struct{ signal, order, position string }{{"before", "", ""}, {"order-limit", "5000", ""}, {"position-limit", "", "100"}} {
		var budget bool
		var percent, order, position string
		err := db.QueryRow(`SELECT json_extract(t.route,'$.margin_budget_only'), json_extract(t.route,'$.quantity_value'),
 COALESCE(json_extract(t.route,'$.max_order_notional'),''), COALESCE(json_extract(t.route,'$.max_position'),'')
 FROM execution_tasks t JOIN webhook_alerts a ON a.id=t.alert_id WHERE a.signal_id=? AND t.status='pending'`, want.signal).
			Scan(&budget, &percent, &order, &position)
		if err != nil || !budget || percent != "95" || order != want.order || position != want.position {
			t.Fatalf("%s: budget=%t percent=%q order=%q position=%q err=%v", want.signal, budget, percent, order, position, err)
		}
	}
}
