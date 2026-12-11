package testnet

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/storage"
	"trading-gateway/internal/webhook"
)

func TestOKXDemoAccountSerializesSpotAndPerpetualTasks(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "okx-demo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := db.Exec(`INSERT INTO webhook_alerts VALUES(1,'s','signal','{}',?,?)`, now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO exchange_accounts(id,name,exchange,environment,enabled,encrypted_credentials)
	 VALUES('demo','demo','okx','testnet',1,x'01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO execution_tasks(id,alert_id,binding_id,account_id,market,status)
	 VALUES(1,1,'spot','demo','spot','pending'),(2,1,'swap','demo','usdt_perpetual','pending')`); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ClaimTestnetPerpetual(ctx, db, now, time.Minute, "demo", "bybit"); !errors.Is(err, storage.ErrQueueEmpty) {
		t.Fatalf("wrong venue: %v", err)
	}
	spot, err := storage.ClaimTestnetSpot(ctx, db, now, time.Minute, "demo", "okx")
	if err != nil || spot.ID != 1 {
		t.Fatalf("spot lease=%+v err=%v", spot, err)
	}
	if _, err := storage.ClaimTestnetPerpetual(ctx, db, now, time.Minute, "demo", "okx"); !errors.Is(err, storage.ErrQueueEmpty) {
		t.Fatalf("swap bypassed active spot lease: %v", err)
	}
	if err := storage.Finish(ctx, db, spot, now, ""); err != nil {
		t.Fatal(err)
	}
	perp, err := storage.ClaimTestnetPerpetual(ctx, db, now, time.Minute, "demo", "okx")
	if err != nil || perp.ID != 2 {
		t.Fatalf("swap lease=%+v err=%v", perp, err)
	}
}

type okxContractFixture struct{ reversalVenue }

func (v *okxContractFixture) GetInstrument(symbol string) (exchange.Instrument, error) {
	market, err := v.reversalVenue.GetInstrument(symbol)
	market.ContractSize = decimal.RequireFromString("0.01")
	return market, err
}

func TestOKXDemoClosesSignedPositionInContracts(t *testing.T) {
	const symbol = "BTC/USDT:USDT"
	worker := NewTestnetPerpetual(nil, "demo", "okx", nil)
	venue := &okxContractFixture{reversalVenue{position: decimal.RequireFromString("-0.03")}}
	route := webhook.Binding{Market: "usdt_perpetual", Symbols: map[string]string{symbol: symbol}, Leverage: 2,
		MaxOrderNotional: "500", MaxPosition: "5", MarginMode: "cross"}
	input := alert{Symbol: symbol, Action: "close_short", Type: "market"}
	order, err := worker.prepare(venue, input, route, false)
	if err != nil || !order.ReduceOnly || order.Side != "buy" || !order.Amount.Equal(decimal.NewFromInt(3)) {
		t.Fatalf("order=%+v err=%v", order, err)
	}
	route.MarginMode = "isolated"
	if _, err := worker.prepare(venue, input, route, false); err == nil {
		t.Fatal("OKX Demo isolated order accepted")
	}
}
