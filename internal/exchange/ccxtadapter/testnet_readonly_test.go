package ccxtadapter

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestSpotTestnetReadOnly(t *testing.T) {
	venue := os.Getenv("TG_TEST_VENUE")
	if venue == "" {
		t.Skip("authenticated spot testnet validation is opt-in")
	}
	var environment string
	switch venue {
	case "binance":
		environment = "demo"
	case "bybit":
		environment = "testnet"
	default:
		t.Fatal("select Binance Demo or Bybit Testnet")
	}
	adapter, err := New(venue, false, environment, Credentials{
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
		raw := err.Error()
		// Report only allowlisted response metadata. Raw SDK errors may include credentials.
		code := regexp.MustCompile(`(?i)(?:retCode|code)"?\s*[:=]\s*"?-?[0-9]+`).FindString(raw)
		path := regexp.MustCompile(`/(?:api/v3|fapi/v[23]|v5/(?:account|user))/[A-Za-z-]+`).FindString(raw)
		var reason string
		for _, candidate := range []string{"recv_window", "accounttype", "signature", "timestamp", "permission", "invalid api", "authentication", "sandbox", "interface conversion", "unsupported"} {
			if strings.Contains(strings.ToLower(raw), candidate) {
				reason = candidate
				break
			}
		}
		t.Fatalf("signed sandbox balance query failed; API code=%q endpoint=%q category=%q", code, path, reason)
	}
}
