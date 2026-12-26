package ccxtadapter

import (
	"net/http"
	"sync"

	ccxt "github.com/ccxt/ccxt/go/v4"
)

// CCXT Go v4.5.95 starts owner goroutines when constructing even a client used
// only for Sign. Keep one lazy signer per supported endpoint, not one SDK
// instance per wallet read or credential. These clients never make SDK calls
// that perform I/O and are never shared with order or position workers.
var (
	binanceSpotLiveSigner  = sync.OnceValue(func() *spotWalletSigner { return newBinanceWalletSigner(false) })
	binanceSpotDemoSigner  = sync.OnceValue(func() *spotWalletSigner { return newBinanceWalletSigner(true) })
	bybitSpotLiveSigner    = sync.OnceValue(func() *spotWalletSigner { return newBybitWalletSigner(false) })
	bybitSpotTestnetSigner = sync.OnceValue(func() *spotWalletSigner { return newBybitWalletSigner(true) })
)

type spotWalletSigner struct {
	mu             sync.Mutex
	apiKey, secret *string
	sign           func(string, ...any) map[string]any
}

func newBinanceWalletSigner(demo bool) *spotWalletSigner {
	client := ccxt.NewBinance(map[string]any{"enableRateLimit": false})
	if demo {
		client.EnableDemoTrading(true)
	}
	return &spotWalletSigner{apiKey: &client.ApiKey, secret: &client.Secret, sign: client.Sign}
}

func newBybitWalletSigner(testnet bool) *spotWalletSigner {
	client := ccxt.NewBybit(map[string]any{"enableRateLimit": false})
	if testnet {
		client.SetSandboxMode(true)
	}
	return &spotWalletSigner{apiKey: &client.ApiKey, secret: &client.Secret, sign: (&bybitSignedHeaders{Bybit: client}).Sign}
}

func spotWalletEndpoint(venue, environment string) (string, func() *spotWalletSigner) {
	switch {
	case venue == "binance" && (environment == "live" || environment == "live_pm"):
		// A portfolio-margin credential still queries the actual spot wallet.
		return "api.binance.com", binanceSpotLiveSigner
	case venue == "binance" && environment == "demo":
		return "demo-api.binance.com", binanceSpotDemoSigner
	case venue == "bybit" && environment == "live":
		return "api.bybit.com", bybitSpotLiveSigner
	case venue == "bybit" && environment == "testnet":
		return "api-testnet.bybit.com", bybitSpotTestnetSigner
	}
	return "", nil
}

// signedGET binds credentials only while signing. The returned URL and headers
// are request-local; transport never holds the signer mutex or reuses a key.
func (s *spotWalletSigner) signedGET(credentials Credentials, path string, params map[string]any) map[string]any {
	s.mu.Lock()
	*s.apiKey, *s.secret = credentials.Key, credentials.Secret
	defer func() {
		*s.apiKey, *s.secret = "", ""
		s.mu.Unlock()
	}()
	if params == nil {
		return s.sign(path, []string{"private"}, http.MethodGet)
	}
	return s.sign(path, []string{"private"}, http.MethodGet, params)
}
