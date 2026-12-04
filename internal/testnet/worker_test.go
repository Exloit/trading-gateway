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
	if _, err := db.Exec(`INSERT INTO exchange_accounts(id,name,exchange,environment,enabled,encrypted_credentials)
 VALUES('demo','demo',?,'testnet',1,x'01')`, venueName); err != nil {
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
	worker := New(db, "demo", venueName, factory)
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
	worker = New(db, "demo", venueName, factory)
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
	_, err := prepare(&venueStub{}, alert{Symbol: "BTC/USDT"}, webhook.Binding{})
	if err == nil {
		t.Fatal("unmapped symbol was accepted")
	}
}
