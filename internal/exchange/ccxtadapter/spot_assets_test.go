package ccxtadapter

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"trading-gateway/internal/exchange"
)

type spotWalletRoundTripper func(*http.Request) (*http.Response, error)

func (f spotWalletRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func spotWalletFixture(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func spotWalletHMAC(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestSpotAssetsSignedWallets(t *testing.T) {
	creds := Credentials{Key: "fixture-key", Secret: "fixture-secret"}
	const binanceBody = `{"balances":[
		{"asset":"BTC","free":"9007199254740993.000000000000000001","locked":"0.000000000000000002"},
		{"asset":"USDT","free":"0.00","locked":"3"},
		{"asset":"测试币","free":"2","locked":"0.5"},
		{"asset":"另一币","free":"0","locked":"0"},
		{"asset":"ETH","free":"0","locked":"0"}]}`
	const bybitBody = `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","totalAvailableBalance":"800","coin":[
		{"coin":"BTC","walletBalance":"0.100000000000000001","equity":"2","free":"0.1","availableToWithdraw":"1","totalPositionIM":"0.6"},
		{"coin":"USDT","walletBalance":"30","borrowAmount":"5","spotBorrow":"0","accruedInterest":"0"},
		{"coin":"USDC","walletBalance":"-0.02","spotBorrow":"1"},
		{"coin":"ETH","walletBalance":"0.2","accruedInterest":"0.0001"},
		{"coin":"XRP","walletBalance":"7","spotBorrow":"0"},
		{"coin":"SOL","walletBalance":"0.00"}]}]}}`
	for _, tc := range []struct{ venue, environment, host string }{
		{"binance", "live", "api.binance.com"},
		{"binance", "live_pm", "api.binance.com"},
		{"binance", "demo", "demo-api.binance.com"},
		{"bybit", "live", "api.bybit.com"},
		{"bybit", "testnet", "api-testnet.bybit.com"},
	} {
		t.Run(tc.venue+"/"+tc.environment, func(t *testing.T) {
			requests := 0
			httpClient := &http.Client{Transport: spotWalletRoundTripper(func(req *http.Request) (*http.Response, error) {
				requests++
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > spotWalletTimeout {
					t.Fatal("request does not have the bounded wallet deadline")
				}
				if req.Method != "GET" || req.Body != nil || req.URL.Scheme != "https" || req.URL.Host != tc.host {
					t.Fatalf("unexpected request method, body or destination: %s %s", req.Method, req.URL.Host)
				}
				if tc.venue == "binance" {
					payload, signature, ok := strings.Cut(req.URL.RawQuery, "&signature=")
					if req.URL.Path != binanceWalletPath || !ok || signature != spotWalletHMAC(creds.Secret, payload) ||
						req.URL.Query().Get("timestamp") == "" || req.Header.Get("X-MBX-APIKEY") != creds.Key {
						t.Fatal("unexpected Binance spot wallet signature or path")
					}
					return spotWalletFixture(binanceBody), nil
				}
				if req.URL.Path != bybitWalletPath || req.URL.RawQuery != "accountType=UNIFIED" {
					t.Fatal("unexpected Bybit unified wallet request")
				}
				assertBybitSpotSignature(t, req, creds)
				return spotWalletFixture(bybitBody), nil
			})}
			rows, err := readSpotAssets(context.Background(), httpClient, tc.venue, tc.environment, creds)
			want := []exchange.SpotAsset{
				{Asset: "BTC", Total: "9007199254740993.000000000000000003", Available: "9007199254740993.000000000000000001"},
				{Asset: "USDT", Total: "3", Available: "0"},
				{Asset: "测试币", Total: "2.5", Available: "2"},
			}
			if tc.venue == "bybit" {
				want = []exchange.SpotAsset{
					{Asset: "BTC", Total: "0.100000000000000001"},
					{Asset: "USDT", Total: "30", SkipEstimate: true},
					{Asset: "USDC", Total: "-0.02", SkipEstimate: true},
					{Asset: "ETH", Total: "0.2", SkipEstimate: true},
					{Asset: "XRP", Total: "7"},
				}
			}
			if err != nil || requests != 1 || !reflect.DeepEqual(rows, want) {
				t.Fatalf("wallet = %+v, err = %v, %d requests; want %+v", rows, err, requests, want)
			}
		})
	}
}

func assertBybitSpotSignature(t *testing.T, req *http.Request, creds Credentials) {
	t.Helper()
	stamp := req.Header.Get("X-BAPI-TIMESTAMP")
	window := req.Header.Get("X-BAPI-RECV-WINDOW")
	if stamp == "" || window != "5000" || req.Header.Get("X-BAPI-API-KEY") != creds.Key ||
		req.Header.Get("X-BAPI-SIGN") != spotWalletHMAC(creds.Secret, stamp+creds.Key+window+req.URL.RawQuery) {
		t.Fatal("unexpected Bybit wallet signature or headers")
	}
}

func TestSpotAssetsBybitClassicRequiresVerification(t *testing.T) {
	creds := Credentials{Key: "fixture-key", Secret: "fixture-secret"}
	const utaRequired = `{"retCode":10028}`
	const classic = `{"retCode":0,"result":{"unifiedMarginStatus":1}}`
	const classicWallet = `{"retCode":0,"result":{"list":[{"accountType":"SPOT","coin":[
		{"coin":"BTC","walletBalance":"2.5","free":"0.25"},
		{"coin":"ETH","walletBalance":"2","free":"0"},
		{"coin":"USDT","walletBalance":"1","locked":"0.25"}]}]}}`
	steps := []string{bybitWalletPath + "?accountType=UNIFIED", bybitAccountPath, bybitWalletPath + "?accountType=SPOT"}
	for _, tc := range []struct {
		name   string
		bodies []string
		want   []exchange.SpotAsset
	}{
		{"classic", []string{utaRequired, classic, classicWallet}, []exchange.SpotAsset{
			{Asset: "BTC", Total: "2.5", Available: "0.25"}, {Asset: "ETH", Total: "2", Available: "0"}, {Asset: "USDT", Total: "1"},
		}},
		{"permission", []string{`{"retCode":10005,"retMsg":"private provider detail"}`}, nil},
		{"invalid parameter", []string{`{"retCode":10001}`}, nil},
		{"invalid unified wallet", []string{classicWallet}, nil},
		{"confirmed unified", []string{utaRequired, `{"retCode":0,"result":{"unifiedMarginStatus":6}}`}, nil},
		{"unconfirmed", []string{utaRequired, `{"retCode":0,"result":{}}`}, nil},
		{"wrong type after classic", []string{utaRequired, classic, strings.Replace(classicWallet, `"SPOT"`, `"CONTRACT"`, 1)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			httpClient := &http.Client{Transport: spotWalletRoundTripper(func(req *http.Request) (*http.Response, error) {
				if n >= len(tc.bodies) || req.URL.Path+conditionalWalletQuery(req.URL.RawQuery) != steps[n] ||
					req.URL.Host != "api-testnet.bybit.com" || req.Method != http.MethodGet {
					t.Fatal("unexpected Classic verification or wallet request")
				}
				assertBybitSpotSignature(t, req, creds)
				response := spotWalletFixture(tc.bodies[n])
				n++
				return response, nil
			})}
			rows, err := readSpotAssets(context.Background(), httpClient, "bybit", "testnet", creds)
			if n != len(tc.bodies) || !reflect.DeepEqual(rows, tc.want) || (err != nil) != (tc.want == nil) ||
				(err != nil && strings.Contains(err.Error(), "private provider detail")) {
				t.Fatalf("wallet = %+v, err = %v, %d requests", rows, err, n)
			}
		})
	}
}

func conditionalWalletQuery(query string) string {
	if query == "" {
		return ""
	}
	return "?" + query
}

func TestSpotAssetsValidatesWalletResponses(t *testing.T) {
	for _, tc := range []struct {
		name, venue, body string
		empty             bool
	}{
		{"Binance empty", "binance", `{"balances":[]}`, true},
		{"Binance missing", "binance", `{}`, false},
		{"Binance null", "binance", `{"balances":null}`, false},
		{"Binance negative", "binance", `{"balances":[{"asset":"ETH","free":"1","locked":"-1"}]}`, false},
		{"Binance absent amount", "binance", `{"balances":[{"asset":"ETH","free":"0"}]}`, false},
		{"Binance exponent", "binance", `{"balances":[{"asset":"ETH","free":"1e2147483647","locked":"0"}]}`, false},
		{"Binance numeric amount", "binance", `{"balances":[{"asset":"ETH","free":1,"locked":"0"}]}`, false},
		{"Binance duplicate", "binance", `{"balances":[{"asset":"ETH","free":"0","locked":"0"},{"asset":"ETH","free":"1","locked":"0"}]}`, false},
		{"Binance invalid symbol", "binance", `{"balances":[{"asset":"ETH/USDT","free":"1","locked":"0"}]}`, false},
		{"Binance symbol with direction override", "binance", `{"balances":[{"asset":"ETH` + string(rune(0x202E)) + `","free":"1","locked":"0"}]}`, false},
		{"Binance provider error", "binance", `{"code":-2015,"msg":"private provider detail","balances":[]}`, false},
		{"Binance oversized amount", "binance", `{"balances":[{"asset":"ETH","free":"` + strings.Repeat("9", 97) + `","locked":"0"}]}`, false},
		{"Bybit empty", "bybit", `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","coin":[]}]}}`, true},
		{"Bybit malformed success", "bybit", `{"result":{"list":[{"accountType":"UNIFIED","coin":[]}]}}`, false},
		{"Bybit wallet missing", "bybit", `{"retCode":0,"result":{"list":[]}}`, false},
		{"Bybit unexpected wallet", "bybit", `{"retCode":0,"result":{"list":[{"accountType":"CONTRACT","coin":[]}]}}`, false},
		{"Bybit multiple wallets", "bybit", `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","coin":[]},{"accountType":"UNIFIED","coin":[]}]}}`, false},
		{"Bybit null coin list", "bybit", `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","coin":null}]}}`, false},
		{"Bybit no wallet amount", "bybit", `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","coin":[{"coin":"BTC","equity":"2"}]}]}}`, false},
		{"Bybit invalid debt", "bybit", `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","coin":[{"coin":"BTC","walletBalance":"2","spotBorrow":"1E99"}]}]}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpClient := &http.Client{Transport: spotWalletRoundTripper(func(*http.Request) (*http.Response, error) {
				return spotWalletFixture(tc.body), nil
			})}
			rows, err := readSpotAssets(context.Background(), httpClient, tc.venue, "live", Credentials{Key: "fixture-key", Secret: "fixture-secret"})
			if tc.empty {
				if err != nil || rows == nil || len(rows) != 0 {
					t.Fatalf("expected confirmed empty wallet; got %+v, %v", rows, err)
				}
			} else if err == nil || rows != nil || strings.Contains(err.Error(), "private provider detail") {
				t.Fatalf("expected unavailable wallet with sanitized error; got %+v, %v", rows, err)
			}
		})
	}
}

func TestSpotAssetsNoUnsupportedOrRedirectedRequests(t *testing.T) {
	if transport := spotWalletHTTP.Transport.(*http.Transport); transport.Proxy != nil {
		t.Fatal("wallet transport uses a proxy")
	}
	creds := Credentials{Key: "fixture-key", Secret: "fixture-secret"}
	requests := 0
	client := &http.Client{CheckRedirect: spotWalletHTTP.CheckRedirect, Transport: spotWalletRoundTripper(func(req *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://redirect.invalid/"}}, Body: http.NoBody}, nil
	})}
	for _, tc := range []struct{ venue, environment string }{
		{"binance", "testnet"}, {"bybit", "demo"}, {"bybit", "public"}, {"bybit", "live_pm"}, {"okx", "live"},
	} {
		if _, err := readSpotAssets(context.Background(), client, tc.venue, tc.environment, creds); err == nil || requests != 0 {
			t.Fatalf("unsupported wallet %s/%s made a request or returned success", tc.venue, tc.environment)
		}
	}
	if _, err := readSpotAssets(context.Background(), client, "binance", "live", Credentials{}); err == nil || requests != 0 {
		t.Fatal("wallet without credentials made a request or returned success")
	}
	if _, err := readSpotAssets(context.Background(), client, "binance", "live", creds); err == nil || requests != 1 {
		t.Fatal("wallet redirect was accepted or followed")
	}
}

func TestSpotAssetsRedactsTransportErrorsAndBoundsResponse(t *testing.T) {
	creds := Credentials{Key: "fixture-key", Secret: "fixture-secret"}
	client := &http.Client{Transport: spotWalletRoundTripper(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New(req.URL.String())
	})}
	if _, err := readSpotAssets(context.Background(), client, "binance", "demo", creds); err != errSpotWalletUnavailable {
		t.Fatal("signed transport error was not sanitized")
	}
	client.Transport = spotWalletRoundTripper(func(*http.Request) (*http.Response, error) {
		return spotWalletFixture(`{"balances":[]}` + strings.Repeat(" ", spotWalletMaxResponse)), nil
	})
	if _, err := readSpotAssets(context.Background(), client, "binance", "demo", creds); err != errSpotWalletResponse {
		t.Fatal("oversized successful response was not rejected")
	}
}
