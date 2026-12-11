package main

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
	"trading-gateway/internal/exchange/ccxtadapter"
	"trading-gateway/internal/security"
	"trading-gateway/internal/storage"
)

func TestSpotMonitorInventoryAndAliases(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "spot-assets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := storage.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	vault, err := security.NewVault(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	seal := func(id, data string) []byte {
		t.Helper()
		blob, err := vault.Seal(id, []byte(data))
		if err != nil {
			t.Fatal(err)
		}
		return blob
	}
	add := func(id, venue, env, network string, enabled bool, data string) {
		t.Helper()
		_, err := db.Exec(`INSERT INTO exchange_accounts(id,name,exchange,environment,network,enabled,encrypted_credentials) VALUES(?,?,?,?,?,?,?)`,
			id, id, venue, env, network, enabled, seal(id, data))
		if err != nil {
			t.Fatal(err)
		}
	}
	const shared = `{"api_key":"fixture-alias","api_secret":"fixture-secret"}`
	const other = `{"api_key":"fixture-distinct","api_secret":"fixture-secret"}`
	add("binance-demo-perp", "binance", "testnet", "demo", true, shared)
	add("binance-demo-spot", "binance", "testnet", "demo", true, shared)
	add("binance-retired", "binance", "testnet", "testnet", true, shared)
	add("binance-live-disabled", "binance", "live", "testnet", false, shared)
	add("bybit-live", "bybit", "live", "testnet", true, shared)
	add("bybit-test", "bybit", "testnet", "testnet", true, shared)
	add("okx-demo", "okx", "testnet", "testnet", true, `{"api_key":"fixture-okx","api_secret":"fixture-secret","passphrase":"example"}`)

	fileCalls, queryCalls := 0, map[string]int{}
	fileFails, binanceFails := false, false
	m := newSpotMonitor(db, vault, func(context.Context) ([]exchange.SpotAsset, error) {
		fileCalls++
		if fileFails {
			return nil, errors.New("fixture wallet unavailable")
		}
		return []exchange.SpotAsset{{Asset: "USDT", Total: "2"}}, nil
	})
	quoteCalls := map[string]int{}
	m.prices = func(_ context.Context, venue string) map[string]decimal.Decimal {
		quoteCalls[venue]++
		if venue == "binance" {
			return map[string]decimal.Decimal{"BTC": decimal.RequireFromString("25000.01")}
		}
		return nil
	}
	m.query = func(_ context.Context, venue, env string, _ ccxtadapter.Credentials) ([]exchange.SpotAsset, error) {
		queryCalls[venue+":"+env]++
		if binanceFails && venue == "binance" {
			return nil, errors.New("fixture private request failed")
		}
		return []exchange.SpotAsset{
			{Asset: "USDT", Total: "20", Available: "0"},
			{Asset: "BTC", Total: "0.00000001"},
		}, nil
	}
	read := func() map[string]exchange.SpotAccount {
		t.Helper()
		rows, err := m.snapshots(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := make(map[string]exchange.SpotAccount)
		for _, row := range rows {
			out[row.AccountID] = row
		}
		return out
	}
	if got := read(); got["binance-demo-perp"].Status != "syncing" || got["binance-live-disabled"].Status != "disabled" ||
		got["binance-retired"].Status != "unsupported" || got["okx-positions"].Status != "syncing" || fileCalls != 0 || len(queryCalls) != 0 {
		t.Fatal("initial state unexpectedly used venue requests or missed account statuses")
	}
	m.refresh(ctx)
	got := read()
	primary, alias, okx := got["binance-demo-perp"], got["binance-demo-spot"], got["okx-positions"]
	if len(queryCalls) != 4 || queryCalls["binance:demo"] != 1 || queryCalls["bybit:live"] != 1 || queryCalls["bybit:testnet"] != 1 ||
		queryCalls["okx:testnet"] != 1 || quoteCalls["bybit"] != 1 || fileCalls != 1 {
		t.Fatalf("unexpected fixture query counts: wallets=%v quotes=%v file=%d", queryCalls, quoteCalls, fileCalls)
	}
	if primary.Status != "ready" || primary.Environment != "demo" || primary.UpdatedAt == 0 || len(primary.Assets) != 2 ||
		primary.Assets[0].EstimatedValueUSDT != "0.0002500001" || primary.Assets[1].Available != "0" ||
		alias.SharedWithAccountID != primary.AccountID || len(alias.Assets) != 0 || alias.UpdatedAt != primary.UpdatedAt {
		t.Fatalf("unexpected exact balances or alias: %+v / %+v", primary, alias)
	}
	if okx.Status != "ready" || !okx.ReadOnly || okx.Environment != "live" || okx.Assets[0].EstimatedValueUSDT != "2" ||
		got["bybit-live"].Status != "ready" || got["bybit-live"].Assets[0].EstimatedValueUSDT != "" {
		t.Fatal("expected independent OKX live and wallet rows even without public quotes")
	}
	// A failed refresh preserves the last good snapshot, never flat/ready.
	fileFails, binanceFails = true, true
	m.refresh(ctx)
	got = read()
	if got[primary.AccountID].Status != "stale" || got[primary.AccountID].UpdatedAt != primary.UpdatedAt || len(got[primary.AccountID].Assets) != 2 ||
		got[okx.AccountID].Status != "stale" || len(got[okx.AccountID].Assets) != 1 {
		t.Fatal("refresh failure lost last known good data or did not mark it stale")
	}
	// Rotation and disable take effect on the next read, without a poll.
	if _, err := db.Exec(`UPDATE exchange_accounts SET encrypted_credentials=? WHERE id=?`, seal(primary.AccountID, other), primary.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE exchange_accounts SET enabled=0 WHERE id='bybit-live'`); err != nil {
		t.Fatal(err)
	}
	got = read()
	if got[primary.AccountID].Status != "syncing" || len(got[primary.AccountID].Assets) != 0 ||
		got[alias.AccountID].SharedWithAccountID != "" || got[alias.AccountID].Status != "stale" || len(got[alias.AccountID].Assets) != 2 ||
		got["bybit-live"].Status != "disabled" || len(got["bybit-live"].Assets) != 0 {
		t.Fatal("rotation/disable did not immediately isolate snapshots")
	}
}

func TestSpotSnapshotAgeAndCopies(t *testing.T) {
	at := time.Unix(500, 0)
	rows := []exchange.SpotAsset{{Asset: "BTC", Total: "1"}}
	result := spotResult{status: "ready", updatedAt: at.UnixMilli(), rows: rows}
	var snapshot exchange.SpotAccount
	applySpotResult(&snapshot, result, at.Add(4*spotAssetsInterval))
	if snapshot.Status != "stale" || len(snapshot.Assets) != 1 {
		t.Fatalf("old snapshot should be shown with stale status: %+v", snapshot)
	}
	snapshot.Assets[0].Total = "0"
	if rows[0].Total != "1" {
		t.Fatal("snapshot did not copy cached assets")
	}
}

func TestSpotQuoteParsing(t *testing.T) {
	for _, tc := range []struct{ venue, body string }{
		{"binance", `[{"symbol":"BTCUSDT","price":"20000.0001"},{"symbol":"BTCUSD","price":"1"}]`},
		{"bybit", `{"retCode":0,"result":{"category":"spot","list":[{"symbol":"BTCUSDT","lastPrice":"20000.0001"}]}}`},
		{"okx", `{"code":"0","data":[{"instId":"BTC-USDT-SWAP","last":"1"},{"instId":"BTC-USDT","last":"20000.0001"}]}`},
	} {
		quotes := parseSpotPrices(tc.venue, []byte(tc.body))
		rows := estimateSpotAssets([]exchange.SpotAsset{
			{Asset: "BTC", Total: "0.00000001"}, {Asset: "NONE", Total: "10"}, {Asset: "USDT", Total: "1.5", SkipEstimate: true},
		}, quotes)
		if len(quotes) != 1 || rows[0].EstimatedValueUSDT != "0.000200000001" || rows[1].EstimatedValueUSDT != "" || rows[2].EstimatedValueUSDT != "" {
			t.Fatalf("%s quote mismatch: %v %+v", tc.venue, quotes, rows)
		}
	}
	if prices := parseSpotPrices("bybit", []byte(`{"result":{"category":"spot","list":[{"symbol":"BTCUSDT","lastPrice":"1"}]}}`)); len(prices) != 0 {
		t.Fatal("a missing Bybit result code cannot be priced")
	}
}
