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
)

type reversalVenue struct {
	venueStub
	requests    []exchange.OrderRequest
	closeStatus string
	position    decimal.Decimal
}

func (v *reversalVenue) GetInstrument(symbol string) (exchange.Instrument, error) {
	one := decimal.NewFromInt(1)
	return exchange.Instrument{Symbol: symbol, Base: "BTC", Quote: "USDT", Perpetual: true,
		ContractSize: one, AmountStep: one, PriceStep: one}, nil
}
func (v *reversalVenue) GetTicker(string) (decimal.Decimal, decimal.Decimal, error) {
	return decimal.NewFromInt(100), decimal.NewFromInt(100), nil
}
func (v *reversalVenue) GetBalance(string) (decimal.Decimal, error) {
	return decimal.NewFromInt(1000), nil
}
func (v *reversalVenue) GetPosition(string) (exchange.Position, error) {
	return exchange.Position{BaseQuantity: v.position, MarginMode: "cross", Leverage: decimal.NewFromInt(2)}, nil
}
func (v *reversalVenue) OneWay(string) (bool, error) { return true, nil }
func (v *reversalVenue) PlaceOrder(req exchange.OrderRequest) (exchange.Order, error) {
	v.requests = append(v.requests, req)
	if req.ReduceOnly {
		return exchange.Order{}, errors.New("close acknowledgement lost")
	}
	return exchange.Order{ID: "open-id", ClientID: req.ClientID, Status: "filled", Filled: req.Amount}, nil
}
func (v *reversalVenue) GetOrder(_ string, _ string, client string) (exchange.Order, error) {
	filled := decimal.NewFromInt(1)
	if v.closeStatus == "filled" {
		filled = decimal.NewFromInt(2)
	}
	return exchange.Order{ID: "close-id", ClientID: client, Status: v.closeStatus, Filled: filled}, nil
}

func TestReversalReconcilesCloseBeforeOpening(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   string
		flat     bool
		wantOpen bool
	}{
		{"confirmed_flat", "filled", true, true},
		{"filled_but_still_open", "filled", false, false},
		{"partial_cancel", "cancelled", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "reversal.db")
			db, err := storage.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { db.Close() }()
			if err := storage.Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			if _, err := db.Exec(`INSERT INTO webhook_alerts VALUES(1,'strategy','signal',
 '{"symbol":"BTC/USDT:USDT","action":"reverse_short","order_type":"market","quantity":"1"}',?,?)`,
				now.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
				t.Fatal(err)
			}
			for _, query := range []string{
				`INSERT INTO exchange_accounts(id,name,exchange,environment,enabled,encrypted_credentials)
 VALUES('perp','perp','bybit','testnet',1,x'01')`,
				`INSERT INTO execution_tasks(id,alert_id,binding_id,account_id,market,status,route)
 VALUES(1,1,'route','perp','usdt_perpetual','pending',
 '{"symbols":{"BTC/USDT:USDT":"BTC/USDT:USDT"},"max_order_notional":"500","max_position":"5","leverage":2}')`,
			} {
				if _, err := db.Exec(query); err != nil {
					t.Fatal(err)
				}
			}
			venue := &reversalVenue{position: decimal.NewFromInt(2), closeStatus: "partially_filled"}
			connect := func([]byte) (Venue, error) { return venue, nil }
			worker := NewBybitPerpetual(db, "perp", connect)
			if err := worker.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			if len(venue.requests) != 1 || !venue.requests[0].ReduceOnly || !venue.requests[0].Amount.Equal(decimal.NewFromInt(2)) {
				t.Fatalf("expected full ReduceOnly close, got %+v", venue.requests)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = storage.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			worker = NewBybitPerpetual(db, "perp", connect)
			if err := worker.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			if len(venue.requests) != 1 {
				t.Fatal("submitted while close was partially filled")
			}
			venue.closeStatus = tc.status
			if tc.flat {
				venue.position = decimal.Zero
			}
			for range 3 {
				if err := worker.Tick(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wantOpen {
				if len(venue.requests) != 2 || venue.requests[1].ReduceOnly || venue.requests[1].Side != "sell" ||
					venue.requests[1].ClientID == venue.requests[0].ClientID || !venue.requests[1].Amount.Equal(decimal.NewFromInt(1)) {
					t.Fatalf("unexpected reversal orders: %+v", venue.requests)
				}
			} else if len(venue.requests) != 1 {
				t.Fatal("reversal opened without a complete close and flat position")
			}
		})
	}
}
