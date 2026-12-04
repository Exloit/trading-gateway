package ccxtadapter

import (
	"os"
	"testing"
)

func TestSpotTestnetReadOnly(t *testing.T) {
	venue := os.Getenv("TG_TEST_VENUE")
	if venue == "" {
		t.Skip("authenticated spot testnet validation is opt-in")
	}
	if venue != "binance" && venue != "bybit" {
		t.Fatal("select Binance or Bybit spot testnet")
	}
	adapter, err := New(venue, false, "testnet", Credentials{
		Key: os.Getenv("TG_TEST_KEY"), Secret: os.Getenv("TG_TEST_SECRET"),
	})
	if err != nil {
		t.Fatal("could not initialize spot sandbox")
	}
	if err := adapter.LoadMarkets(); err != nil {
		t.Fatal("sandbox market loading failed")
	}
	if _, err := adapter.GetInstrument("BTC/USDT"); err != nil {
		t.Fatal("BTC/USDT spot market unavailable")
	}
	if _, err := adapter.GetBalance("USDT"); err != nil {
		t.Fatal("signed sandbox balance query failed")
	}
}
