package simulation

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

func TestWebhookToSimulatedSpotFill(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "simulation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	accounts := map[string]Account{"demo": {
		Balances:         map[string]string{"USDT": "1000"},
		Prices:           map[string]string{"BTC/USDT": "50000"},
		MaxOrderNotional: "600",
	}}
	if err := Initialize(ctx, db, accounts); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	handler := webhook.New(db, map[string]webhook.Strategy{"spot": {Secret: "testing-secret", Bindings: []webhook.Binding{{ID: "route", Account: "demo", Market: "spot"}}}}, time.Minute, func() time.Time { return now })
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"secret":"testing-secret","signal_id":"one","symbol":"BTC/USDT","action":"buy","order_type":"market","quantity":"0.01","timestamp":"`+now.Format(time.RFC3339Nano)+`"}`))
	req.SetPathValue("strategy_id", "spot")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 202 {
		t.Fatalf("webhook = %d %s", res.Code, res.Body)
	}
	if err := ProcessOne(ctx, db, accounts, now); err != nil {
		t.Fatal(err)
	}
	var state, filled, cash string
	if err := db.QueryRow("SELECT status, filled_quantity FROM orders").Scan(&state, &filled); err != nil || state != "filled" || filled != "0.01" {
		t.Fatalf("order = %q %q %v", state, filled, err)
	}
	if err := db.QueryRow("SELECT amount FROM simulated_balances WHERE account_id='demo' AND asset='USDT'").Scan(&cash); err != nil || cash != "500" {
		t.Fatalf("cash = %q %v", cash, err)
	}
}

func TestLimitReservationsAndCancel(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "limit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	accounts := map[string]Account{"demo": {
		Balances:         map[string]string{"USDT": "1000"},
		Prices:           map[string]string{"BTC/USDT": "50000"},
		MaxOrderNotional: "600",
	}}
	if err := Initialize(ctx, db, accounts); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	handler := webhook.New(db, map[string]webhook.Strategy{"spot": {Secret: "testing-secret", Bindings: []webhook.Binding{{ID: "route", Account: "demo", Market: "spot"}}}}, time.Minute, func() time.Time { return now })
	submit := func(fields string) {
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"secret":"testing-secret","symbol":"BTC/USDT","timestamp":"`+now.Format(time.RFC3339Nano)+`",`+fields+`}`))
		req.SetPathValue("strategy_id", "spot")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 202 {
			t.Fatalf("webhook = %d %s", res.Code, res.Body)
		}
		if err := ProcessOne(ctx, db, accounts, now); err != nil {
			t.Fatal(err)
		}
	}
	submit(`"signal_id":"limit","action":"buy","order_type":"limit","quantity":"0.01","price":"40000"`)
	var id, status, balance string
	if err := db.QueryRow("SELECT client_order_id,status FROM orders").Scan(&id, &status); err != nil || status != "submitted" {
		t.Fatalf("resting order = %q: %v", status, err)
	}
	if err := db.QueryRow("SELECT amount FROM simulated_balances WHERE asset='USDT'").Scan(&balance); err != nil || balance != "600" {
		t.Fatalf("reserved balance = %q: %v", balance, err)
	}
	submit(`"signal_id":"cancel","action":"cancel","order_id":"` + id + `"`)
	if err := db.QueryRow("SELECT status FROM orders").Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("cancelled order = %q: %v", status, err)
	}
	if err := db.QueryRow("SELECT amount FROM simulated_balances WHERE asset='USDT'").Scan(&balance); err != nil || balance != "1000" {
		t.Fatalf("released balance = %q: %v", balance, err)
	}
	submit(`"signal_id":"cross-after-restart","action":"buy","order_type":"limit","quantity":"0.01","price":"40000"`)
	updated := accounts["demo"]
	updated.Prices = map[string]string{"BTC/USDT": "35000"}
	if err := Sync(ctx, db, "demo", updated, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT amount FROM simulated_balances WHERE asset='USDT'").Scan(&balance); err != nil || balance != "650" {
		t.Fatalf("balance with price improvement = %q: %v", balance, err)
	}

}

func TestPerpetualReverseClosesBeforeOpening(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "perp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	symbol := "BTC/USDT:USDT"
	accounts := map[string]Account{"demo": {Balances: map[string]string{"USDT": "1000"}, Prices: map[string]string{symbol: "50000"},
		MaxOrderNotional: "2500", MaxLeverage: 5, Contracts: map[string]Contract{symbol: {Size: "0.01", AmountStep: "1"}}}}
	if err := Initialize(ctx, db, accounts); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	handler := webhook.New(db, map[string]webhook.Strategy{"perp": {Secret: "testing-secret", Bindings: []webhook.Binding{{ID: "route", Account: "demo", Market: "usdt_perpetual", Leverage: 5}}}}, time.Minute, func() time.Time { return now })
	submit := func(id, action, qty string) {
		body := `{"secret":"testing-secret","symbol":"` + symbol + `","timestamp":"` + now.Format(time.RFC3339Nano) + `","signal_id":"` + id + `","action":"` + action + `","quantity":"` + qty + `","order_type":"market"}`
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.SetPathValue("strategy_id", "perp")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 202 {
			t.Fatalf("webhook = %d %s", res.Code, res.Body)
		}
		if err := ProcessOne(ctx, db, accounts, now); err != nil {
			t.Fatal(err)
		}
	}
	submit("long", "open_long", "0.02")
	submit("reverse", "reverse_short", "0.01")
	var position, margin string
	if err := db.QueryRow("SELECT quantity,margin FROM simulated_positions").Scan(&position, &margin); err != nil || position != "-0.01" || margin != "100" {
		t.Fatalf("position=%q margin=%q err=%v", position, margin, err)
	}
	var firstQty, secondQty string
	if err := db.QueryRow(`SELECT a.quantity,b.quantity FROM orders a JOIN orders b ON a.task_id=b.task_id
  WHERE a.leg=1 AND b.leg=2`).Scan(&firstQty, &secondQty); err != nil || firstQty != "2" || secondQty != "1" {
		t.Fatalf("reversal legs=%q,%q err=%v", firstQty, secondQty, err)
	}
	submit("close", "close_short", "0.1")
	var closeQty string
	if err := db.QueryRow(`SELECT o.quantity FROM orders o JOIN execution_tasks t ON t.id=o.task_id
JOIN webhook_alerts a ON a.id=t.alert_id WHERE a.signal_id='close'`).Scan(&closeQty); err != nil || closeQty != secondQty {
		t.Fatalf("closed %q, opened %q, err=%v", closeQty, secondQty, err)
	}
	var cash string
	if err := db.QueryRow("SELECT amount FROM simulated_balances WHERE asset='USDT'").Scan(&cash); err != nil || cash != "1000" {
		t.Fatalf("settled funds=%q err=%v", cash, err)
	}
}
