package ccxtadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"time"

	ccxt "github.com/ccxt/ccxt/go/v4"
	"github.com/shopspring/decimal"
	"trading-gateway/internal/exchange"
)

const (
	spotWalletTimeout     = 10 * time.Second
	spotWalletMaxResponse = 4 << 20
	spotWalletMaxCoins    = 4096

	binanceWalletPath = "/api/v3/account"
	bybitWalletPath   = "/v5/account/wallet-balance"
	bybitAccountPath  = "/v5/account/info"
	bybitUTARequired  = 10028
)

var (
	errSpotWalletUnavailable = errors.New("spot wallet unavailable")
	errSpotWalletResponse    = errors.New("invalid spot wallet response")
	spotWalletAsset          = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._-]{0,31}$`)
	// Binance account responses include listed non-ASCII currency symbols,
	// even when those currencies have zero balances. Exclude control and
	// formatting characters, whitespace, and markup from displayed labels.
	binanceWalletAsset = regexp.MustCompile(`^[\p{L}\p{Nd}][\p{L}\p{Nd}\p{M}._-]{0,31}$`)
	spotWalletAmount   = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

	// The SDK signs the requests, but v4.5.95 owns an unexported HTTP client
	// that uses environment proxies and follows redirects. Use direct HTTPS
	// for these specific GETs so signed credentials cannot be forwarded.
	spotWalletHTTP = &http.Client{
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSHandshakeTimeout:    5 * time.Second,
			IdleConnTimeout:        90 * time.Second,
			MaxIdleConns:           8,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

// SpotAssets reads the venue's trading wallet without loading markets or
// performing any account or trading operation. A Binance Portfolio Margin
// credential still queries the actual spot wallet, never a PAPI balance.
func SpotAssets(ctx context.Context, venue, environment string, credentials Credentials) ([]exchange.SpotAsset, error) {
	return readSpotAssets(ctx, spotWalletHTTP, venue, environment, credentials)
}

func readSpotAssets(parent context.Context, httpClient *http.Client, venue, environment string, credentials Credentials) (assets []exchange.SpotAsset, err error) {
	// SDK signing can panic (e.g. on an invalid private key). Never expose
	// signed URLs, credential material, or raw provider errors to callers.
	defer func() {
		if recover() != nil {
			assets, err = nil, errSpotWalletUnavailable
		}
	}()
	host := ""
	switch venue {
	case "binance":
		switch environment {
		case "live", "live_pm":
			environment = "live" // New's spot client uses the ordinary spot endpoint.
			host = "api.binance.com"
		case "demo":
			host = "demo-api.binance.com"
		}
	case "bybit":
		switch environment {
		case "live":
			host = "api.bybit.com"
		case "testnet":
			host = "api-testnet.bybit.com"
		}
	}
	if host == "" {
		return nil, errors.New("unsupported spot wallet venue or environment")
	}
	adapter, err := New(venue, false, environment, credentials)
	if err != nil {
		return nil, errSpotWalletUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, spotWalletTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch client := adapter.client.(type) {
	case *ccxt.Binance:
		var response binanceSpotWallet
		if err := spotWalletGET(ctx, httpClient, host, binanceWalletPath, client.Sign("account", []string{"private"}, http.MethodGet), &response); err != nil {
			return nil, err
		}
		return parseBinanceSpotWallet(response)
	case *ccxt.Bybit:
		return readBybitSpotWallet(ctx, httpClient, host, client)
	default:
		return nil, errSpotWalletUnavailable
	}
}

func spotWalletGET(ctx context.Context, client *http.Client, host, path string, signed map[string]any, target any) error {
	signedURL, ok := signed["url"].(string)
	if !ok {
		return errSpotWalletUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Host != host || req.URL.User != nil ||
		req.URL.EscapedPath() != path || req.URL.Fragment != "" {
		return errSpotWalletUnavailable
	}
	headers, ok := signed["headers"].(map[string]any)
	if !ok || len(headers) == 0 {
		return errSpotWalletUnavailable
	}
	for field, value := range headers {
		text, ok := value.(string)
		if !ok {
			return errSpotWalletUnavailable
		}
		req.Header.Set(field, text)
	}
	resp, err := client.Do(req)
	if err != nil {
		return errSpotWalletUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errSpotWalletUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, spotWalletMaxResponse+1))
	if err != nil || len(body) > spotWalletMaxResponse || json.Unmarshal(body, target) != nil {
		return errSpotWalletResponse
	}
	return nil
}

type binanceSpotWallet struct {
	Code     *int64 `json:"code"`
	Balances []struct {
		Asset  string `json:"asset"`
		Free   string `json:"free"`
		Locked string `json:"locked"`
	} `json:"balances"`
}

func parseBinanceSpotWallet(response binanceSpotWallet) ([]exchange.SpotAsset, error) {
	if response.Code != nil && *response.Code != 0 || response.Balances == nil || len(response.Balances) > spotWalletMaxCoins {
		return nil, errSpotWalletResponse
	}
	assets := make([]exchange.SpotAsset, 0, len(response.Balances))
	seen := make(map[string]bool, len(response.Balances))
	for _, row := range response.Balances {
		free, freeOK := parseSpotWalletAmount(row.Free)
		locked, lockedOK := parseSpotWalletAmount(row.Locked)
		if !binanceWalletAsset.MatchString(row.Asset) || seen[row.Asset] || !freeOK || !lockedOK || free.IsNegative() || locked.IsNegative() {
			return nil, errSpotWalletResponse
		}
		seen[row.Asset] = true
		if total := free.Add(locked); !total.IsZero() {
			assets = append(assets, exchange.SpotAsset{Asset: row.Asset, Total: total.String(), Available: free.String()})
		}
	}
	return assets, nil
}

type bybitSpotWallet struct {
	RetCode *int64 `json:"retCode"`
	Result  struct {
		List []struct {
			AccountType string `json:"accountType"`
			Coin        []struct {
				Asset           string `json:"coin"`
				WalletBalance   string `json:"walletBalance"`
				Free            string `json:"free"`
				BorrowAmount    string `json:"borrowAmount"`
				SpotBorrow      string `json:"spotBorrow"`
				AccruedInterest string `json:"accruedInterest"`
			} `json:"coin"`
		} `json:"list"`
	} `json:"result"`
}

func readBybitSpotWallet(ctx context.Context, httpClient *http.Client, host string, client *ccxt.Bybit) ([]exchange.SpotAsset, error) {
	get := func(path string, params map[string]any, target any) error {
		// New configured the same signed header normalization as the trading
		// adapter. In particular the recv-window header is a string, not *string.
		signed := client.DerivedExchange.Sign(path[1:], []string{"private"}, http.MethodGet, params)
		return spotWalletGET(ctx, httpClient, host, path, signed, target)
	}
	var response bybitSpotWallet
	if err := get(bybitWalletPath, map[string]any{"accountType": "UNIFIED"}, &response); err != nil {
		return nil, err
	}
	if response.RetCode == nil || *response.RetCode != bybitUTARequired {
		return parseBybitSpotWallet(response, "UNIFIED")
	}
	// The UTA-required error is not enough to assume Classic. Confirm the
	// documented Classic status before requesting a different wallet type.
	var info struct {
		RetCode *int64 `json:"retCode"`
		Result  struct {
			UnifiedMarginStatus int `json:"unifiedMarginStatus"`
		} `json:"result"`
	}
	if err := get(bybitAccountPath, map[string]any{}, &info); err != nil {
		return nil, err
	}
	if info.RetCode == nil || *info.RetCode != 0 || info.Result.UnifiedMarginStatus != 1 {
		return nil, errSpotWalletUnavailable
	}
	response = bybitSpotWallet{}
	if err := get(bybitWalletPath, map[string]any{"accountType": "SPOT"}, &response); err != nil {
		return nil, err
	}
	return parseBybitSpotWallet(response, "SPOT")
}

func parseBybitSpotWallet(response bybitSpotWallet, accountType string) ([]exchange.SpotAsset, error) {
	if response.RetCode == nil {
		return nil, errSpotWalletResponse
	}
	if *response.RetCode != 0 {
		return nil, errSpotWalletUnavailable
	}
	wallets := response.Result.List
	if len(wallets) != 1 || wallets[0].AccountType != accountType || wallets[0].Coin == nil || len(wallets[0].Coin) > spotWalletMaxCoins {
		return nil, errSpotWalletResponse
	}
	coins := wallets[0].Coin
	assets := make([]exchange.SpotAsset, 0, len(coins))
	seen := make(map[string]bool, len(coins))
	for _, row := range coins {
		total, ok := parseSpotWalletAmount(row.WalletBalance)
		if !spotWalletAsset.MatchString(row.Asset) || seen[row.Asset] || !ok || (accountType == "SPOT" && total.IsNegative()) {
			return nil, errSpotWalletResponse
		}
		seen[row.Asset] = true
		asset := exchange.SpotAsset{Asset: row.Asset, Total: total.String(), SkipEstimate: total.IsNegative()}
		// Only Classic documents free as a per-coin spot amount. Unified
		// cross-margin availability and withdrawal limits are not free coins.
		if accountType == "SPOT" && row.Free != "" {
			free, ok := parseSpotWalletAmount(row.Free)
			if !ok || free.IsNegative() || free.GreaterThan(total) {
				return nil, errSpotWalletResponse
			}
			asset.Available = free.String()
		}
		for _, amount := range [...]string{row.BorrowAmount, row.SpotBorrow, row.AccruedInterest} {
			if amount == "" {
				continue
			}
			debt, ok := parseSpotWalletAmount(amount)
			if !ok {
				return nil, errSpotWalletResponse
			}
			asset.SkipEstimate = asset.SkipEstimate || !debt.IsZero()
		}
		if !total.IsZero() {
			assets = append(assets, asset)
		}
	}
	return assets, nil
}

func parseSpotWalletAmount(value string) (decimal.Decimal, bool) {
	// The APIs supply plain decimal strings. Reject exponent notation and
	// cap length before constructing a decimal or formatting it for display.
	if len(value) > 96 || !spotWalletAmount.MatchString(value) {
		return decimal.Zero, false
	}
	amount, err := decimal.NewFromString(value)
	return amount, err == nil
}
