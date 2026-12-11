package okxpositions

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"trading-gateway/internal/exchange"
)

const (
	fixturePositions   = "/api/v5/account/positions?instType=SWAP"
	fixtureInstruments = "/api/v5/public/instruments?instType=SWAP"
	fixtureBTCSwap     = `{"instType":"SWAP","instId":"BTC-USDT-SWAP","ctType":"linear","settleCcy":"USDT","ctValCcy":"BTC","ctVal":"0.000000001","baseCcy":"","quoteCcy":""}`
	fixtureBTCPosition = `{"instType":"SWAP","instId":"BTC-USDT-SWAP","pos":"-2.125","posSide":"net","mgnMode":"cross","avgPx":"1234.50","markPx":"1256.42","upl":"-0.0023","lever":"3"}`
	fixtureKey         = "fixture-api-key"
	fixtureSecret      = "fixture-secret"
	fixturePassphrase  = "fixture-passphrase"
)

func writeKeyFile(t *testing.T, contents string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test-credentials")
	if err := os.WriteFile(path, []byte(contents), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func localClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	// Keep the production URL, requests, signing, and redirect policy. Only the
	// TCP destination and TLS trust are changed to use the loopback fixture.
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	path := writeKeyFile(t, "\""+fixtureKey+"\"\r\n\""+fixtureSecret+"\"\r\n\""+fixturePassphrase+"\"\r\n", 0o600)
	client, err := NewFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	transport := client.http.Transport.(*http.Transport)
	if transport.Proxy != nil || client.http.Timeout <= 0 || transport.MaxResponseHeaderBytes <= 0 {
		t.Fatal("production client permits a proxy or lacks HTTP bounds")
	}
	t.Cleanup(transport.CloseIdleConnections)
	fixtureAddress := server.Listener.Addr().String()
	transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	transport.TLSClientConfig.ServerName, _, err = net.SplitHostPort(fixtureAddress)
	if err != nil {
		t.Fatal(err)
	}
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "www.okx.com:443" {
			return nil, errors.New("unexpected destination; fixture permits no external dials")
		}
		return (&net.Dialer{}).DialContext(ctx, network, fixtureAddress)
	}
	return client
}

func writeRows(w http.ResponseWriter, rows ...string) {
	_, _ = fmt.Fprintf(w, `{"code":"0","data":[%s]}`, strings.Join(rows, ","))
}

func TestListPositionsWireAndConversion(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:8080")
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:8080")
	var privateCalls, publicCalls atomic.Int32
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Host != "www.okx.com" || r.TLS == nil || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			t.Error("unexpected OKX request method, origin, or body")
		}
		if len(r.Header.Values("x-simulated-trading")) != 0 {
			t.Error("production requests must not set the simulated header")
		}
		switch r.RequestURI {
		case fixturePositions:
			privateCalls.Add(1)
			if r.Header.Get("OK-ACCESS-KEY") != fixtureKey || r.Header.Get("OK-ACCESS-PASSPHRASE") != fixturePassphrase {
				t.Error("private request missing fixture credentials")
			}
			timestamp := r.Header.Get("OK-ACCESS-TIMESTAMP")
			parsed, err := time.Parse("2006-01-02T15:04:05.000Z", timestamp)
			if err != nil || time.Since(parsed) > time.Minute || time.Until(parsed) > time.Minute {
				t.Error("expected a fresh UTC millisecond timestamp")
			}
			mac := hmac.New(sha256.New, []byte(fixtureSecret))
			_, _ = mac.Write([]byte(timestamp + "GET" + fixturePositions))
			if signature := r.Header.Get("OK-ACCESS-SIGN"); signature != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
				t.Error("signature did not match the complete on-wire GET target")
			}
			writeRows(w,
				`{"instType":"SWAP","instId":"ETH-USDT-SWAP","pos":"1.25","posSide":"short","mgnMode":"isolated","avgPx":null,"lever":""}`,
				`{"instType":"SWAP","instId":"BTC-USD-SWAP","pos":"-3","posSide":"net","mgnMode":"cross"}`,
				fixtureBTCPosition,
				`{"instType":"SWAP","instId":"ETH-USDT-SWAP","pos":"4","posSide":"long","mgnMode":"cross"}`,
				`{"instType":"SWAP","instId":"SOL-USDC-SWAP","pos":"10","posSide":"long","mgnMode":"isolated"}`,
				`{"instType":"SWAP","instId":"OLD-USDT-SWAP","pos":"0"}`)
		case fixtureInstruments:
			publicCalls.Add(1)
			for name := range r.Header {
				if strings.HasPrefix(strings.ToLower(name), "ok-access-") || strings.EqualFold(name, "authorization") {
					t.Error("public metadata request carried an auth header")
				}
			}
			writeRows(w, fixtureBTCSwap,
				`{"instType":"SWAP","instId":"ETH-USDT-SWAP","ctType":"linear","settleCcy":"USDT","ctValCcy":"ETH","ctVal":"0.01"}`,
				`{"instType":"SWAP","instId":"BTC-USD-SWAP","ctType":"inverse","settleCcy":"BTC","ctValCcy":"USD","ctVal":"100"}`,
				`{"instType":"SWAP","instId":"SOL-USDC-SWAP","ctType":"linear","settleCcy":"USDC","ctValCcy":"SOL","ctVal":"1"}`)
		default:
			t.Error("unexpected OKX GET target")
			w.WriteHeader(http.StatusNotFound)
		}
	})
	got, err := client.ListPositions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []exchange.PositionDetail{
		{Symbol: "BTC/USDT:USDT", SymbolID: "BTC-USDT-SWAP", Side: "short", Quantity: "0.000000002125", Mode: "one_way", MarginMode: "cross", EntryPrice: "1234.50", MarkPrice: "1256.42", UnrealizedPnL: "-0.0023", Leverage: "3", Sequence: -1},
		{Symbol: "ETH/USDT:USDT", SymbolID: "ETH-USDT-SWAP", Side: "long", Quantity: "0.04", Mode: "hedge", MarginMode: "cross", Sequence: -1},
		{Symbol: "ETH/USDT:USDT", SymbolID: "ETH-USDT-SWAP", Side: "short", Quantity: "0.0125", Mode: "hedge", MarginMode: "isolated", Sequence: -1},
	}
	if !reflect.DeepEqual(got, want) || privateCalls.Load() != 1 || publicCalls.Load() != 1 {
		t.Fatalf("unexpected fixture snapshot or request counts: %+v", got)
	}
}

func TestListPositionsFlatten(t *testing.T) {
	var privateCalls, publicCalls atomic.Int32
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.RequestURI {
		case fixturePositions:
			switch privateCalls.Add(1) {
			case 1:
				writeRows(w, fixtureBTCPosition)
			case 2:
				writeRows(w, `{"instType":"SWAP","instId":"BTC-USDT-SWAP","pos":"-0.000","posSide":"net","mgnMode":"cross"}`)
			default:
				writeRows(w)
			}
		case fixtureInstruments:
			publicCalls.Add(1)
			writeRows(w, fixtureBTCSwap)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	for _, want := range []int{1, 0, 0} {
		got, err := client.ListPositions(t.Context())
		if err != nil || got == nil || len(got) != want {
			t.Fatalf("expected %d positions, got %d and error %v", want, len(got), err)
		}
	}
	if publicCalls.Load() != 1 {
		t.Fatal("flat responses should not trigger metadata requests")
	}
}

func TestListPositionsRejectsMalformedData(t *testing.T) {
	positionRows := func(rows ...string) string { return `{"code":"0","data":[` + strings.Join(rows, ",") + `]}` }
	markets := positionRows(fixtureBTCSwap)
	cases := []struct{ name, positions, instruments string }{
		{"bad-code", `{"code":"` + fixtureSecret + `","msg":"` + fixturePassphrase + `","data":[]}`, markets},
		{"missing-data", `{"code":"0"}`, markets},
		{"null-data", `{"code":"0","data":null}`, markets},
		{"trailing-data", `{"code":"0","data":[]} {}`, markets},
		{"duplicate-api-code", `{"code":"500","code":"0","data":[]}`, markets},
		{"null-row", positionRows("null"), markets},
		{"missing-quantity", positionRows(`{"instType":"SWAP","instId":"BTC-USDT-SWAP"}`), markets},
		{"duplicate-json-key", positionRows(strings.Replace(fixtureBTCPosition, `"pos":"-2.125"`, `"pos":"-2.125","pos":"0"`, 1)), markets},
		{"wrong-position-type", positionRows(strings.Replace(fixtureBTCPosition, `"SWAP"`, `"SPOT"`, 1)), markets},
		{"bad-number", positionRows(strings.Replace(fixtureBTCPosition, "-2.125", "1e2147483647", 1)), markets},
		{"malformed-pnl", positionRows(strings.Replace(fixtureBTCPosition, "-0.0023", fixtureSecret, 1)), markets},
		{"bad-margin", positionRows(strings.Replace(fixtureBTCPosition, "cross", "unknown", 1)), markets},
		{"bad-side", positionRows(strings.Replace(fixtureBTCPosition, `"net"`, `"sell"`, 1)), markets},
		{"negative-hedge", positionRows(strings.Replace(fixtureBTCPosition, `"net"`, `"short"`, 1)), markets},
		{"duplicate-position", positionRows(fixtureBTCPosition, fixtureBTCPosition), markets},
		{"mixed-position-mode", positionRows(fixtureBTCPosition, `{"instType":"SWAP","instId":"BTC-USDT-SWAP","pos":"2","posSide":"long","mgnMode":"cross"}`), markets},
		{"missing-market", positionRows(fixtureBTCPosition), positionRows()},
		{"duplicate-market", positionRows(fixtureBTCPosition), positionRows(fixtureBTCSwap, fixtureBTCSwap)},
		{"invalid-contract-size", positionRows(fixtureBTCPosition), positionRows(strings.Replace(fixtureBTCSwap, "0.000000001", "0", 1))},
		{"not-base-valued", positionRows(fixtureBTCPosition), positionRows(strings.Replace(fixtureBTCSwap, `"BTC"`, `"USDT"`, 1))},
		{"wrong-settlement", positionRows(fixtureBTCPosition), positionRows(strings.Replace(fixtureBTCSwap, `"USDT"`, `"USDC"`, 1))},
		{"inverse-usdt", positionRows(fixtureBTCPosition), positionRows(strings.Replace(fixtureBTCSwap, `"linear"`, `"inverse"`, 1))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.RequestURI {
				case fixturePositions:
					_, _ = io.WriteString(w, tc.positions)
				case fixtureInstruments:
					_, _ = io.WriteString(w, tc.instruments)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			got, err := client.ListPositions(t.Context())
			if err == nil || got != nil {
				t.Fatal("malformed response was accepted or returned partial data")
			}
			for _, sensitive := range []string{fixtureSecret, fixturePassphrase, "-0.0023"} {
				if strings.Contains(err.Error(), sensitive) {
					t.Fatal("error leaked a response value")
				}
			}
		})
	}
}

func TestListPositionsRejectsRedirect(t *testing.T) {
	for _, path := range []string{fixturePositions, fixtureInstruments} {
		t.Run(path, func(t *testing.T) {
			var followed atomic.Bool
			client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.RequestURI {
				case path:
					http.Redirect(w, r, "/not-an-okx-endpoint?secret="+fixtureSecret, http.StatusFound)
				case fixturePositions:
					writeRows(w, fixtureBTCPosition)
				default:
					followed.Store(true)
					writeRows(w)
				}
			})
			got, err := client.ListPositions(t.Context())
			if err == nil || !strings.Contains(err.Error(), "302") || strings.Contains(err.Error(), fixtureSecret) || got != nil || followed.Load() {
				t.Fatal("redirect must fail without contacting or disclosing the target")
			}
		})
	}
}

func TestListPositionsRequestBounds(t *testing.T) {
	t.Run("cancelled", func(t *testing.T) {
		client := localClient(t, func(http.ResponseWriter, *http.Request) { t.Error("cancelled context made a request") })
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if got, err := client.ListPositions(ctx); !errors.Is(err, context.Canceled) || got != nil {
			t.Fatal("request did not honor context cancellation")
		}
	})
	t.Run("oversized-response", func(t *testing.T) {
		client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
			// An otherwise valid response with trailing JSON whitespace should
			// still be rejected if the wire body exceeds the byte limit.
			writeRows(w)
			_, _ = io.WriteString(w, strings.Repeat(" ", responseLimit))
		})
		if got, err := client.ListPositions(t.Context()); err == nil || got != nil {
			t.Fatal("oversized response was accepted")
		}
	})
}

type credentialFileInfo struct {
	os.FileInfo
	mode os.FileMode
	stat syscall.Stat_t
}

func (f credentialFileInfo) Mode() os.FileMode { return f.mode }
func (f credentialFileInfo) Sys() any          { return &f.stat }

func TestSystemdCredentialAccess(t *testing.T) {
	const dir = "/run/credentials/fixture.service"
	const file = dir + "/okx-positions"
	info := credentialFileInfo{mode: 0o440}
	if !privateCredentialFile(file, dir, info) {
		t.Fatal("rejected root-owned systemd credential with a read ACL")
	}
	if privateCredentialFile(file, "", info) || privateCredentialFile("/tmp/okx-positions", "/tmp", info) ||
		privateCredentialFile(dir+"/subdir/okx-positions", dir, info) {
		t.Fatal("accepted a group-readable file outside the declared runtime credential directory")
	}
	info.stat.Uid = 1000
	if privateCredentialFile(file, dir, info) {
		t.Fatal("accepted group-readable credentials not owned by root")
	}
	info.stat.Uid, info.mode = 0, 0o444
	if privateCredentialFile(file, dir, info) {
		t.Fatal("accepted a world-readable runtime credential")
	}
}

func TestNewFromFile(t *testing.T) {
	for _, contents := range []string{"key\nsecret\npassphrase", "\"key\"\r\n\"secret\"\r\n\"passphrase\"\r\n"} {
		if _, err := NewFromFile(writeKeyFile(t, contents, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name, contents string
		mode           os.FileMode
	}{
		{"group-readable", "key\nsecret\npassphrase", 0o640},
		{"other-executable", "key\nsecret\npassphrase", 0o601},
		{"empty-line", "key\n\npassphrase", 0o600},
		{"extra-line", "key\nsecret\npassphrase\n\n", 0o600},
		{"quoted-empty", "key\nsecret\n\"\"", 0o600},
		{"unmatched-quote", "key\nsecret\n\"passphrase", 0o600},
		{"embedded-control", "key\nsecret\npass\rphrase", 0o600},
		{"invalid-utf8", "key\nsecret\n\xff", 0o600},
		{"oversized", "key\n" + strings.Repeat("x", credentialLimit) + "\npassphrase", 0o600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeKeyFile(t, tc.contents, tc.mode)
			client, err := NewFromFile(path)
			if err == nil || client != nil || strings.Contains(err.Error(), path) {
				t.Fatal("invalid credential file was accepted or its path leaked")
			}
		})
	}
	dir := t.TempDir()
	if _, err := NewFromFile(dir); err == nil {
		t.Fatal("directory was accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(writeKeyFile(t, "key\nsecret\npassphrase", 0o600), link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFromFile(link); err == nil {
		t.Fatal("symlink was accepted")
	}
}
