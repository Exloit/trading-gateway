package testnet

import (
	"testing"

	"github.com/shopspring/decimal"
	"time"

	"trading-gateway/internal/exchange"
	"trading-gateway/internal/webhook"
)

func TestCachedPositionUsesOnlyMatchingFreshSnapshot(t *testing.T) {
	key := []byte("fixture-account")
	const symbol = "BTC/USDT:USDT"
	p := &positionCache{
		key: key, connected: true, status: "ready", updated: time.Now(), sequences: map[string]int64{"BTCUSDT": 0}, epoch: 2, confirmed: 2,
		rows: []exchange.PositionDetail{{Symbol: symbol, Side: "long", Mode: "one_way", SymbolID: "BTCUSDT", Quantity: "1.25", MarginMode: "cross", Leverage: "1"}},
	}
	position, epoch, ok := p.position(symbol, "close_long", key)
	if !ok || position.BaseQuantity.String() != "1.25" || !p.valid(epoch, key) {
		t.Fatal("fresh long position did not match")
	}
	for _, tc := range []struct{ symbol, action, key string }{
		{"ETH/USDT:USDT", "close_long", string(key)},
		{symbol, "close_short", string(key)},
		{symbol, "close_long", "another-account"},
	} {
		if _, _, ok := p.position(tc.symbol, tc.action, []byte(tc.key)); ok {
			t.Fatal("position lookup crossed the symbol, side or account")
		}
	}
	p.changed(exchange.PositionChange{Verified: true, SymbolID: "BTCUSDT", Sequence: 1})
	p.confirmed = p.epoch
	if _, _, ok := p.position(symbol, "close_long", key); ok {
		t.Fatal("a REST snapshot behind the latest stream event was used")
	}
	p.rows[0].Sequence = 1
	if _, _, ok := p.position(symbol, "close_long", key); !ok {
		t.Fatal("a matched stream and REST snapshot was skipped")
	}
	p.invalidate()
	if p.valid(epoch, key) {
		t.Fatal("an intervening event did not invalidate the prepared order")
	}
	p.confirmed = p.epoch
	p.updated = time.Now().Add(-maxExecutionPositionAge - time.Second)
	if _, _, ok := p.position(symbol, "close_long", key); ok {
		t.Fatal("stale snapshot was used to size an order")
	}
}

func TestPrepareCloseFallsBackAndHonorsSignalQuantity(t *testing.T) {
	const symbol = "BTC/USDT:USDT"
	key := []byte("fixture-account")
	venue := &reversalVenue{position: decimal.NewFromInt(3)}
	ticker := &positionProbe{reversalVenue: venue}
	worker := Worker{encrypted: key, positions: &positionCache{
		key: key, connected: true, status: "ready", updated: time.Now(), sequences: map[string]int64{"BTCUSDT": 0},
		rows: []exchange.PositionDetail{{Symbol: symbol, Side: "long", Mode: "one_way", SymbolID: "BTCUSDT", Quantity: "2", MarginMode: "cross", Leverage: "2"}},
	}}
	route := webhook.Binding{Market: "usdt_perpetual", Symbols: map[string]string{symbol: symbol},
		Leverage: 2, MaxPosition: "30", MaxOrderNotional: "300000"}
	input := alert{Symbol: symbol, Action: "close_long", Type: "market"}
	req, err := worker.prepareWithPositionCache(ticker, input, route, false, false)
	if err != nil || !req.ReduceOnly || req.Amount.String() != "2" || ticker.lookups != 0 {
		t.Fatalf("cached close was not used: amount=%s lookups=%d err=%v", req.Amount, ticker.lookups, err)
	}
	input.Quantity = "1"
	req, err = worker.prepareWithPositionCache(ticker, input, route, false, false)
	if err != nil || req.Amount.String() != "1" || ticker.lookups != 1 {
		t.Fatal("explicit close quantity used the cache")
	}
	input.Quantity = ""
	worker.positions.invalidate()
	req, err = worker.prepareWithPositionCache(ticker, input, route, false, false)
	if err != nil || req.Amount.String() != "3" || ticker.lookups != 2 {
		t.Fatal("invalidated position did not fall back to live lookup")
	}
}

type positionProbe struct {
	*reversalVenue
	lookups int
}

func (p *positionProbe) GetPosition(symbol string) (exchange.Position, error) {
	p.lookups++
	return p.reversalVenue.GetPosition(symbol)
}
