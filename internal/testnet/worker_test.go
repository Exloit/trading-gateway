package testnet

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

type venueStub struct {
	Venue
	clientID         string
	submits, lookups int
	cancel           context.CancelFunc
}

func (v *venueStub) GetInstrument(symbol string) (exchange.Instrument, error) {
	step := decimal.RequireFromString("0.01")
	return exchange.Instrument{Symbol: symbol, Base: "BTC", Quote: "USDT", PriceStep: step, AmountStep: step}, nil
}
func (v *venueStub) GetBalance(string) (decimal.Decimal, error) { return decimal.NewFromInt(1000), nil }
func (v *venueStub) PlaceOrder(req exchange.OrderRequest) (exchange.Order, error) {
	v.submits++
	v.clientID = req.ClientID
	v.cancel()
	return exchange.Order{}, errors.New("timeout after venue received order")
}
func (v *venueStub) GetOrder(symbol, id, client string) (exchange.Order, error) {
	v.lookups++
	if client != v.clientID || symbol != "BTC/USDT" || id != "" {
		return exchange.Order{}, errors.New("wrong lookup")
	}
	return exchange.Order{ID: "remote1", ClientID: client, Status: "filled", Filled: decimal.RequireFromString("0.1")}, nil
}

func TestWorkerReopensDatabaseAndOnlyReconcilesOriginalIntent(t *testing.T) {
	for _, venue := range []string{"okx", "binance", "bybit"} {
		t.Run(venue, func(t *testing.T) { verifyRestart(t, venue) })
	}
}

func verifyRestart(t *testing.T, venueName string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "remote.db")
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	network := "testnet"
	if venueName == "binance" {
		network = "demo"
	}
	if _, err := db.Exec(`INSERT INTO exchange_accounts(id,name,exchange,environment,network,enabled,encrypted_credentials)
 VALUES('demo','demo',?,'testnet',?,1,x'01')`, venueName, network); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO webhook_alerts(id,strategy_id,signal_id,payload,received_at_ms,expires_at_ms)
 VALUES(1,'s','one','{"symbol":"BTC/USDT","action":"buy","order_type":"limit","price":"100","quantity":"0.1"}',?,?)`, now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_tasks(id,alert_id,binding_id,account_id,market,status,route)
 VALUES(1,1,'r','demo','spot','pending','{"Symbols":{"BTC/USDT":"BTC/USDT"},"max_order_notional":"100"}')`); err != nil {
		t.Fatal(err)
	}
	old, cancel := context.WithCancel(ctx)
	defer cancel()
	venue := &venueStub{cancel: cancel}
	factory := func([]byte) (Venue, error) { return venue, nil }
	newWorker := func(db *sql.DB) *Worker {
		if network == "demo" {
			return NewBinanceDemo(db, "demo", false, factory)
		}
		return New(db, "demo", venueName, factory)
	}
	worker := newWorker(db)
	if err := worker.Tick(old); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted worker = %v", err)
	}
	assertState(t, db, "submitting")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	worker = newWorker(db)
	if err := worker.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	assertState(t, db, "filled")
	if venue.submits != 1 || venue.lookups != 1 {
		t.Fatalf("submits=%d lookups=%d", venue.submits, venue.lookups)
	}
}

func assertState(t *testing.T, db *sql.DB, want string) {
	t.Helper()
	var got string
	if err := db.QueryRow("SELECT status FROM execution_intents").Scan(&got); err != nil || got != want {
		t.Fatalf("state=%s want=%s err=%v", got, want, err)
	}
}

func TestPreparationRequiresExplicitSymbolMapping(t *testing.T) {
	_, err := (&Worker{}).prepare(&venueStub{}, alert{Symbol: "BTC/USDT"}, webhook.Binding{}, false)
	if err == nil {
		t.Fatal("unmapped symbol was accepted")
	}
}

type cancelVenue struct {
	Venue
	calls  int
	filled decimal.Decimal
}

func (v *cancelVenue) GetOrder(_ string, id, client string) (exchange.Order, error) {
	state := "submitted"
	if v.filled.IsPositive() {
		state = "partially_filled"
	}
	if v.calls != 0 {
		state = "cancelled"
	}
	return exchange.Order{ID: id, ClientID: client, Status: state, Filled: v.filled}, nil
}
func (v *cancelVenue) CancelOrder(symbol, id string) (exchange.Order, error) {
	if symbol != "BTC/USDT:USDT" || id != "remote1" {
		return exchange.Order{}, errors.New("wrong order")
	}
	v.calls++
	return exchange.Order{}, errors.New("cancellation acknowledgment timed out")
}

func TestWorkerConfirmsCancellationAfterTimeout(t *testing.T) {
	t.Run("unfilled", func(t *testing.T) { verifyCancel(t, "submitted", decimal.Zero) })
	t.Run("partially_filled", func(t *testing.T) { verifyCancel(t, "partially_filled", decimal.RequireFromString("0.002")) })
}

func verifyCancel(t *testing.T, state string, filled decimal.Decimal) {
	t.Helper()
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO exchange_accounts(id,name,exchange,environment,enabled,encrypted_credentials)
 VALUES('demo','demo','bybit','testnet',1,x'01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO webhook_alerts(id,strategy_id,signal_id,payload,received_at_ms,expires_at_ms)
 VALUES(1,'s','one','{}',1,2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_tasks(id,alert_id,binding_id,account_id,market,status)
 VALUES(1,1,'r','demo','usdt_perpetual','reconciling')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_intents(task_id,client_order_id,request,exchange_order_id,status,filled_quantity,created_at_ms,updated_at_ms)
 VALUES(1,'client1','{"Symbol":"BTC/USDT:USDT"}','remote1',?,?,1,1)`, state, filled.String()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := RequestCancellation(ctx, db, 1, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	fake := &cancelVenue{filled: filled}
	worker := NewBybitPerpetual(db, "demo", func([]byte) (Venue, error) { return fake, nil })
	for range 2 {
		if err := worker.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	assertState(t, db, "cancelled")
	var storedFill string
	if err := db.QueryRow("SELECT filled_quantity FROM execution_intents WHERE task_id=1").Scan(&storedFill); err != nil || storedFill != filled.String() {
		t.Fatalf("preserved fill=%q, want=%s, err=%v", storedFill, filled, err)
	}
	if fake.calls != 1 {
		t.Fatalf("cancellation calls = %d", fake.calls)
	}
	if err := RequestCancellation(ctx, db, 1, time.Now()); !errors.Is(err, ErrOrderNotOpen) {
		t.Fatalf("terminal cancel = %v", err)
	}
}

func TestLiveTasksAreIsolatedFromTestnetAndSimulation(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := db.Exec(`INSERT INTO webhook_alerts VALUES(1,'strategy','signal','{}',?,?)`,
		now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO exchange_accounts(id,name,exchange,environment,enabled,encrypted_credentials)
 VALUES('production','production','bybit','live',1,x'01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_tasks(id,alert_id,binding_id,account_id,market,status)
 VALUES(1,1,'route','production','spot','pending')`); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ClaimTestnetSpot(ctx, db, now, time.Minute, "production", "bybit"); !errors.Is(err, storage.ErrQueueEmpty) {
		t.Fatalf("testnet claimed live task: %v", err)
	}
	if _, err := storage.ClaimAccount(ctx, db, now, time.Minute, "production"); !errors.Is(err, storage.ErrQueueEmpty) {
		t.Fatalf("simulation claimed live task: %v", err)
	}
	for _, wrong := range []struct{ venue, market string }{{"binance", "spot"}, {"bybit", "usdt_perpetual"}} {
		if _, err := storage.ClaimLive(ctx, db, now, time.Minute, "production", wrong.venue, wrong.market, false); !errors.Is(err, storage.ErrQueueEmpty) {
			t.Fatalf("incorrect live worker claimed task: %v", err)
		}
	}
	lease, err := storage.ClaimLive(ctx, db, now, time.Minute, "production", "bybit", "spot", false)
	if err != nil || lease.ID != 1 {
		t.Fatalf("matching live worker: lease=%+v err=%v", lease, err)
	}
}

type leveragedVenue struct {
	reversalVenue
}

func (v *leveragedVenue) GetPosition(string) (exchange.Position, error) {
	return exchange.Position{BaseQuantity: v.position, MarginMode: "cross", HedgeMode: true, Leverage: decimal.NewFromInt(20)}, nil
}

func TestRemoteLeverageCapIsOptional(t *testing.T) {
	const symbol = "BTC/USDT:USDT"
	w := NewLive(nil, "example", "binance", true, true, nil)
	venue := &leveragedVenue{}
	input := alert{Symbol: symbol, Action: "open_long", Type: "market", Quantity: "1"}
	route := webhook.Binding{Market: "usdt_perpetual", Symbols: map[string]string{symbol: symbol},
		Leverage: 20, MaxOrderNotional: "500", MaxPosition: "5"}
	req, err := w.prepare(venue, input, route, false)
	if err != nil || req.PositionSide != "LONG" {
		t.Fatalf("matching 20x with cap disabled: %+v, %v", req, err)
	}
	route.Leverage = 19
	if _, err := w.prepare(venue, input, route, false); err == nil {
		t.Fatal("disabled cap bypassed the exchange leverage match")
	}
	route.Leverage = 20
	w.EnableLeverageLimit()
	if _, err := w.prepare(venue, input, route, false); err == nil {
		t.Fatal("enabled cap accepted 20x")
	}
}

type bybitBudgetVenue struct{ reversalVenue }

func (v *bybitBudgetVenue) GetPosition(string) (exchange.Position, error) {
	return exchange.Position{BaseQuantity: v.position, MarginMode: "cross", Leverage: decimal.NewFromInt(1)}, nil
}

func TestMarginBudgetOnlyIsScopedToBybitLive(t *testing.T) {
	const symbol = "BTC/USDT:USDT"
	route := webhook.Binding{Market: "usdt_perpetual", Symbols: map[string]string{symbol: symbol}, Leverage: 1, MarginBudgetOnly: true}
	open := alert{Symbol: symbol, Action: "open_long", Type: "market", QuantityPercent: "100"}
	bybitLive := NewLive(nil, "example", "bybit", true, false, nil)
	venue := &bybitBudgetVenue{}
	req, err := bybitLive.prepare(venue, open, route, false)
	if err != nil || !req.Amount.Equal(decimal.NewFromInt(9)) {
		t.Fatalf("100%% budget: request=%+v err=%v", req, err)
	}
	for _, tc := range []struct {
		percent, orderType, price string
		want                      int64
	}{
		{"80", "market", "", 8},
		{"100", "limit", "125", 7},
	} {
		input := alert{Symbol: symbol, Action: "open_long", Type: tc.orderType, Price: tc.price, QuantityPercent: tc.percent}
		req, err := bybitLive.prepare(venue, input, route, false)
		if err != nil || !req.Amount.Equal(decimal.NewFromInt(tc.want)) {
			t.Fatalf("%s%% %s: request=%+v err=%v", tc.percent, tc.orderType, req, err)
		}
	}
	if _, err := NewBybitPerpetual(nil, "example", nil).prepare(venue, open, route, false); err == nil {
		t.Fatal("testnet accepted live-only margin budget mode")
	}
	if _, err := NewLive(nil, "example", "binance", true, false, nil).prepare(venue, open, route, false); err == nil {
		t.Fatal("another exchange accepted the Bybit opt-in")
	}
	if _, err := bybitLive.prepare(venue, alert{Symbol: symbol, Action: "open_long", Type: "market", Quantity: "11"}, route, false); err == nil {
		t.Fatal("fixed amount bypassed percentage sizing")
	}
	venue.position = decimal.NewFromInt(10)
	req, err = bybitLive.prepare(venue, alert{Symbol: symbol, Action: "close_long", Type: "market"}, route, false)
	if err != nil || !req.ReduceOnly || !req.Amount.Equal(venue.position) {
		t.Fatalf("full close: request=%+v err=%v", req, err)
	}
}

func TestBinancePortfolioMarginBudgetLimits(t *testing.T) {
	const symbol = "HYPE/USDT:USDT"
	w := NewLive(nil, "pm", "binance", true, true, nil)
	venue := &leveragedVenue{}
	open := alert{Symbol: symbol, Action: "open_long", Type: "market"}
	unlimited := webhook.Binding{Market: "usdt_perpetual", Symbols: map[string]string{symbol: symbol},
		QuantityMode: "balance_percent", QuantityValue: "95", Leverage: 20, MarginBudgetOnly: true}
	for _, tc := range []struct {
		name, order, position, wantErr string
	}{
		{name: "both off"},
		{name: "order only passes", order: "19000"},
		{name: "position only passes", position: "190"},
		{name: "both on pass", order: "19000", position: "190"},
		{name: "order only rejects", order: "18999", wantErr: "order is outside amount or notional limits"},
		{name: "position only rejects", position: "189", wantErr: "maximum position exceeded"},
		{name: "malformed enabled position rejected", position: "0", wantErr: "invalid position limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route := unlimited
			route.MaxOrderNotional, route.MaxPosition = tc.order, tc.position
			req, err := w.prepare(venue, open, route, false)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("want %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || req.ReduceOnly || req.PositionSide != "LONG" || !req.Amount.Equal(decimal.NewFromInt(190)) {
				t.Fatalf("95%% × 1000 USDT × 20 / 100: request=%+v err=%v", req, err)
			}
		})
	}
	venue.position = decimal.NewFromInt(30)
	closePosition := alert{Symbol: symbol, Action: "close_long", Type: "market"}
	req, err := w.prepare(venue, closePosition, unlimited, false)
	if err != nil || !req.ReduceOnly || req.PositionSide != "LONG" || !req.Amount.Equal(venue.position) {
		t.Fatalf("the opening budget must not change a full close: request=%+v err=%v", req, err)
	}
	for _, worker := range []*Worker{NewLive(nil, "um", "binance", true, false, nil), NewBinanceDemo(nil, "demo", true, nil)} {
		if _, err := worker.prepare(venue, open, unlimited, false); err == nil {
			t.Fatal("accepted the PM budget route outside live Portfolio Margin")
		}
	}
	unlimited.MarginBudgetOnly = false
	if _, err := w.prepare(venue, open, unlimited, false); err == nil {
		t.Fatal("a legacy route without an explicit budget mode accepted missing limits")
	}
}

func TestAutomaticLiveBybitSymbols(t *testing.T) {
	w := NewLive(nil, "example", "bybit", true, false, nil)
	route := webhook.Binding{Market: "usdt_perpetual", AutoBybitSymbol: true, MarginBudgetOnly: true, Leverage: 1}
	venue := &bybitBudgetVenue{}
	for _, symbol := range []string{"SOLUSDT", "SOLUSDT.P", "BYBIT:SOLUSDT.P", "BINANCE:SOLUSDT.P", "SOL/USDT:USDT"} {
		input := alert{Symbol: symbol, Action: "open_long", Type: "market", QuantityPercent: "100"}
		req, err := w.prepare(venue, input, route, false)
		if err != nil || req.Symbol != "SOL/USDT:USDT" {
			t.Fatalf("symbol %q: request=%+v err=%v", symbol, req, err)
		}
	}
	for _, symbol := range []string{"SSE:600629", "SOL/USDT", "SOLUSDC.P", "BYBIT:SOLUSD.P"} {
		if _, err := w.prepare(venue, alert{Symbol: symbol, Action: "open_long", Type: "market", QuantityPercent: "100"}, route, false); err == nil {
			t.Fatalf("accepted unsupported market %q", symbol)
		}
	}
	wrongVenue := NewLive(nil, "example", "binance", true, false, nil)
	if _, err := wrongVenue.prepare(venue, alert{Symbol: "SOLUSDT", Action: "open_long", Type: "market", QuantityPercent: "100"}, route, false); err == nil {
		t.Fatal("accepted automatic Bybit symbol outside Bybit live")
	}
}
