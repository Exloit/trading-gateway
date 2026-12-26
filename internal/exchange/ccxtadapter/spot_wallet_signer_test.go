package ccxtadapter

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

const emptyBinanceWallet = `{"balances":[]}`
const emptyBybitWallet = `{"retCode":0,"result":{"list":[{"accountType":"UNIFIED","coin":[]}]}}`

func TestSpotWalletRepeatedReadsRetainBoundedHeap(t *testing.T) {
	endpoints := [][2]string{{"binance", "live"}, {"binance", "live_pm"}, {"binance", "demo"}, {"bybit", "live"}, {"bybit", "testnet"}}
	requests := 0
	client := &http.Client{Transport: spotWalletRoundTripper(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.Path == binanceWalletPath {
			return spotWalletFixture(emptyBinanceWallet), nil
		}
		if req.URL.Path == bybitWalletPath {
			return spotWalletFixture(emptyBybitWallet), nil
		}
		return nil, fmt.Errorf("unexpected fixture endpoint: %s", req.URL.Path)
	})}
	poll := func(round int) {
		t.Helper()
		// Credential rotation must not cause new SDK owner goroutines either.
		creds := Credentials{Key: fmt.Sprintf("fixture-key-%d", round), Secret: fmt.Sprintf("fixture-secret-%d", round)}
		for _, endpoint := range endpoints {
			if _, err := readSpotAssets(context.Background(), client, endpoint[0], endpoint[1], creds); err != nil {
				t.Fatalf("%s/%s mock poll failed: %v", endpoint[0], endpoint[1], err)
			}
		}
	}
	poll(0) // Warm the lazy signers and compare after their fixed startup cost.
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	goroutines := runtime.NumGoroutine()
	for round := 1; round <= 30; round++ {
		poll(round)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if requests != 155 {
		t.Fatalf("expected 155 wallet reads, got %d", requests)
	}
	if got := runtime.NumGoroutine(); got > goroutines+6 {
		t.Errorf("wallet polls left SDK goroutines behind: before=%d after=%d", goroutines, got)
	}
	// Before reuse, 150 new signers retained roughly 100 MiB even after GC.
	// Leave headroom for runtime/test instrumentation rather than requiring zero.
	if after.HeapAlloc > before.HeapAlloc+(8<<20) {
		t.Errorf("wallet polls retained too much heap: before=%d after=%d", before.HeapAlloc, after.HeapAlloc)
	}
	t.Logf("155 reads, retained heap before/after=%d/%d bytes, goroutines before/after=%d/%d", before.HeapAlloc, after.HeapAlloc, goroutines, runtime.NumGoroutine())
}

func TestSpotWalletSharedSignerKeepsCredentialsIsolated(t *testing.T) {
	for _, test := range []struct{ venue, environment, name string }{
		{"binance", "live", "binance-spot"}, {"binance", "live_pm", "binance-pm"},
		{"bybit", "testnet", "bybit-first"}, {"bybit", "testnet", "bybit-second"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			creds := Credentials{Key: test.name + "-key", Secret: test.name + "-secret"}
			client := &http.Client{Transport: spotWalletRoundTripper(func(req *http.Request) (*http.Response, error) {
				if test.venue == "binance" {
					payload, signature, ok := strings.Cut(req.URL.RawQuery, "&signature=")
					if req.URL.Host != "api.binance.com" || !ok || signature != spotWalletHMAC(creds.Secret, payload) || req.Header.Get("X-MBX-APIKEY") != creds.Key {
						t.Fatal("signer did not use this wallet's Binance credentials")
					}
					return spotWalletFixture(emptyBinanceWallet), nil
				}
				if req.URL.Host != "api-testnet.bybit.com" {
					t.Fatal("signer changed the Bybit Testnet host")
				}
				assertBybitSpotSignature(t, req, creds)
				return spotWalletFixture(emptyBybitWallet), nil
			})}
			for i := 0; i < 30; i++ {
				if _, err := readSpotAssets(context.Background(), client, test.venue, test.environment, creds); err != nil {
					t.Fatal(err)
				}
			}
			_, getSigner := spotWalletEndpoint(test.venue, test.environment)
			sign := getSigner()
			sign.mu.Lock()
			defer sign.mu.Unlock()
			if *sign.apiKey != "" || *sign.secret != "" {
				t.Fatal("reusable signer retained wallet credentials")
			}
		})
	}
}

func TestSpotWalletSignerClearsCredentialsOnPanic(t *testing.T) {
	var key, secret string
	signer := &spotWalletSigner{apiKey: &key, secret: &secret, sign: func(string, ...any) map[string]any {
		panic("mock SDK sign failure")
	}}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("mock SDK signing did not panic")
			}
		}()
		signer.signedGET(Credentials{Key: "fixture-key", Secret: "fixture-secret"}, "account", nil)
	}()
	if key != "" || secret != "" || !signer.mu.TryLock() {
		t.Fatal("failed signing did not clear the credentials and release the signer")
	}
	signer.mu.Unlock()
}
